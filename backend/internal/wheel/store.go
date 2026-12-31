// Package wheel stores each streamer's own wheel list and draws its spins
// (docs/architecture/m2-design.md §5). The list is independent of auctions: its spins are
// never events and never in history. Item names may be viewer nicknames, so a list's content
// is gone 30 days after its last change or spin (ADR-0013 retention): reads treat an expired
// list as empty, and the daily job wipes its items and spin. The row and its version stay, so
// versions never go backwards and other tabs always see a newer one.
package wheel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// TTL is how long a list is kept after its last change or spin.
const TTL = 30 * 24 * time.Hour

// Errors returned by the store besides domain errors (*auction.Error: CodeInvalid,
// CodeWheelEmpty, CodeSpinInProgress, CodeSpinStale, CodeGameRunning).
var (
	// ErrHandleRequired: lists belong to streamers, so a user picks a handle first.
	ErrHandleRequired = errors.New("wheel: the user has no handle yet")
	// ErrBadRequest: a malformed request (clientSpinId, version out of range).
	ErrBadRequest = errors.New("wheel: bad request")
)

// ConflictError means the client wrote or spun an old version of the list.
type ConflictError struct{ Current int }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("wheel: version conflict (current %d)", e.Current)
}

// Options configure a Store. Zero values get production defaults.
type Options struct {
	NewID  func() string                // spin ids (UUIDv7)
	Random func(n int64) (int64, error) // default auction.RandomFrom(crypto/rand.Reader)
	Now    func() time.Time             // default time.Now
	Spins  prometheus.Counter           // auc_wheel_spins_total{wheel="own"}; nil = not counted
}

// Store is the SQL behind wheel_lists and the own-list spin.
type Store struct {
	pool *pgxpool.Pool
	opts Options
}

// NewStore returns a Store on pool.
func NewStore(pool *pgxpool.Pool, opts Options) *Store {
	if opts.Random == nil {
		opts.Random = defaultRandom
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Spins == nil {
		opts.Spins = prometheus.NewCounter(prometheus.CounterOpts{Name: "auc_wheel_spins_unregistered"})
	}
	return &Store{pool: pool, opts: opts}
}

// now is the store clock in UTC with microsecond precision, as PostgreSQL stores it.
func (s *Store) now() time.Time { return s.opts.Now().UTC().Truncate(time.Microsecond) }

// recentSpinIDs is how many earlier clientSpinIds a list remembers, so a late retry of an
// older spin is refused (spin_stale) instead of drawing a new one.
const recentSpinIDs = 32

// lastSpin is the stored latest spin of a list (wheel_lists.last_spin).
type lastSpin struct {
	Spin         auction.Spin `json:"spin"`
	ListVersion  int          `json:"listVersion"`  // the list version it was drawn on
	ClientSpinID string       `json:"clientSpinId"` // for idempotent retries
	// Game is the list's game: this spin is its latest round. It ends with a normal spin, a new
	// list version or CancelGame.
	Game *auction.Game `json:"game,omitempty"`
	// Earlier clientSpinIds of this list, oldest first (at most recentSpinIDs).
	Earlier []string `json:"earlier,omitempty"`
}

// checkVersion refuses versions the integer column cannot hold; a save also needs room for
// its +1 (maxVersion - 1), so it answers 400 instead of failing in the database.
func checkVersion(v int, saves bool) error {
	limit := math.MaxInt32
	if saves {
		limit--
	}
	if v < 0 || v > limit {
		return fmt.Errorf("%w: version must be between 0 and %d", ErrBadRequest, limit)
	}
	return nil
}

type row struct {
	version   int
	items     []auction.WheelItem
	last      *lastSpin
	expiresAt time.Time
}

func (r row) dto() dto.OwnWheel {
	out := dto.OwnWheel{Version: r.version, Items: r.items}
	if out.Items == nil {
		out.Items = []auction.WheelItem{}
	}
	if r.last != nil {
		sp := r.spin()
		out.Spin = &sp
		out.Game = r.game()
	}
	if !r.expiresAt.IsZero() {
		t := r.expiresAt
		out.ExpiresAt = &t
	}
	return out
}

// spin is the row's latest spin. A round of a game that was given up is not a result.
func (r row) spin() dto.Spin {
	return dto.NewSpin(r.last.Spin, r.last.ListVersion == r.version && (r.last.Spin.Game == "" || r.last.Game != nil))
}

// game is the row's game as clients see it, or nil.
func (r row) game() *dto.WheelGame {
	if r.last == nil {
		return nil
	}
	return dto.NewWheelGame(r.last.Game, r.last.ListVersion == r.version)
}

// expire drops the content of a list whose expiry has passed: it reads as empty (with its
// version) whether or not the job has wiped it yet.
func (r *row) expire(now time.Time) {
	if !r.expiresAt.After(now) {
		r.items, r.last, r.expiresAt = nil, nil, time.Time{}
	}
}

func empty() dto.OwnWheel { return dto.OwnWheel{Items: []auction.WheelItem{}} }

func scanRow(r pgx.Row) (row, error) {
	var (
		out        row
		items, raw []byte
	)
	if err := r.Scan(&out.version, &items, &raw, &out.expiresAt); err != nil {
		return row{}, err
	}
	if err := json.Unmarshal(items, &out.items); err != nil {
		return row{}, fmt.Errorf("decode items: %w", err)
	}
	if raw != nil {
		out.last = &lastSpin{}
		if err := json.Unmarshal(raw, out.last); err != nil {
			return row{}, fmt.Errorf("decode last spin: %w", err)
		}
	}
	out.expiresAt = out.expiresAt.UTC()
	return out, nil
}

// Get returns the streamer's list; an empty list with version 0 when there is none. An
// expired list reads as empty with its version (no expiresAt, no spin).
func (s *Store) Get(ctx context.Context, streamerID string) (dto.OwnWheel, error) {
	r, err := scanRow(s.pool.QueryRow(ctx, `SELECT version, items, last_spin, expires_at FROM wheel_lists WHERE streamer_id = $1`, streamerID))
	if db.IsNoRows(err) {
		return empty(), nil
	}
	if err != nil {
		return dto.OwnWheel{}, fmt.Errorf("wheel: load list: %w", err)
	}
	r.expire(s.now())
	return r.dto(), nil
}

// Put replaces the streamer's list if in.Version is the stored version (0 = none yet) and
// returns it with the next version. The latest spin is kept (no longer current), unless the
// list had expired. Errors: *auction.Error (CodeInvalid), *ConflictError, ErrHandleRequired,
// ErrBadRequest.
func (s *Store) Put(ctx context.Context, streamerID string, in dto.OwnWheelWrite) (dto.OwnWheel, error) {
	if err := checkVersion(in.Version, true); err != nil {
		return dto.OwnWheel{}, err
	}
	items, err := auction.ValidateWheelItems(in.Items)
	if err != nil {
		return dto.OwnWheel{}, err
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return dto.OwnWheel{}, err
	}
	now := s.now()
	expires := now.Add(TTL)
	var q pgx.Row
	if in.Version == 0 {
		q = s.pool.QueryRow(ctx, `
			INSERT INTO wheel_lists (streamer_id, version, items, item_count, last_spin, updated_at, expires_at)
			SELECT user_id, 1, $2, $3, NULL, $4, $5 FROM streamers WHERE user_id = $1
			ON CONFLICT (streamer_id) DO NOTHING
			RETURNING version, items, last_spin, expires_at`, streamerID, raw, len(items), now, expires)
	} else {
		// An expired list's spin goes with its content.
		q = s.pool.QueryRow(ctx, `
			UPDATE wheel_lists SET version = version + 1, items = $3, item_count = $4, updated_at = $5, expires_at = $6,
			       last_spin = CASE WHEN expires_at <= $5 THEN NULL ELSE last_spin - 'game' END
			 WHERE streamer_id = $1 AND version = $2
			RETURNING version, items, last_spin, expires_at`, streamerID, in.Version, raw, len(items), now, expires)
	}
	r, err := scanRow(q)
	if db.IsNoRows(err) {
		cur, gerr := s.Get(ctx, streamerID)
		if gerr != nil {
			return dto.OwnWheel{}, gerr
		}
		if in.Version == 0 && cur.Version == 0 {
			return dto.OwnWheel{}, ErrHandleRequired
		}
		return dto.OwnWheel{}, &ConflictError{Current: cur.Version}
	}
	if err != nil {
		return dto.OwnWheel{}, fmt.Errorf("wheel: store list: %w", err)
	}
	return r.dto(), nil
}

// SpinResult is a drawn (or, for a retry, the earlier) own-list spin.
type SpinResult struct {
	Spin    dto.Spin
	Game    *dto.WheelGame
	Version int  // the list version
	Fresh   bool // drawn by this call (false: a retry with the same clientSpinId)
}

// Spin draws a spin of the streamer's list at version req.Version in one transaction
// (m2-design §5): the same clientSpinId as the latest spin returns that spin, and one of the
// earlier spins' ids is CodeSpinStale (a late retry never draws again); a stale version is a
// *ConflictError; a spin before the previous one stopped is
// CodeSpinInProgress; an empty list is CodeWheelEmpty. Duration and dividing come from
// rules and are recorded in the spin; the list's expiry moves to now + TTL.
func (s *Store) Spin(ctx context.Context, streamerID string, req dto.OwnSpinRequest, rules auction.WheelRules) (SpinResult, error) {
	if !clientSpinIDPattern.MatchString(req.ClientSpinID) {
		return SpinResult{}, fmt.Errorf("%w: clientSpinId must match [A-Za-z0-9_-]{1,64}", ErrBadRequest)
	}
	if err := checkVersion(req.Version, false); err != nil {
		return SpinResult{}, err
	}
	var out SpinResult
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		now := s.now()
		r, err := scanRow(tx.QueryRow(ctx, `SELECT version, items, last_spin, expires_at FROM wheel_lists WHERE streamer_id = $1 FOR UPDATE`, streamerID))
		switch {
		case db.IsNoRows(err):
			r = row{}
		case err != nil:
			return fmt.Errorf("wheel: load list: %w", err)
		}
		r.expire(now)
		if r.last != nil && r.last.ClientSpinID == req.ClientSpinID {
			out = SpinResult{Spin: r.spin(), Game: r.game(), Version: r.version}
			return nil
		}
		if r.last != nil && slices.Contains(r.last.Earlier, req.ClientSpinID) {
			return &auction.Error{Code: auction.CodeSpinStale, Msg: "this spin was replaced by a newer one"}
		}
		if req.Version != r.version {
			return &ConflictError{Current: r.version}
		}
		if len(r.items) == 0 {
			return &auction.Error{Code: auction.CodeWheelEmpty, Msg: "the wheel list is empty"}
		}
		var prev *auction.Spin
		if r.last != nil {
			prev = &r.last.Spin
			if now.Before(prev.EndsAt()) {
				return &auction.Error{Code: auction.CodeSpinInProgress, Msg: "the previous spin has not stopped yet"}
			}
		}
		sp, game, err := s.draw(r, req, prev, rules, now)
		if err != nil {
			return err
		}
		next := lastSpin{Spin: sp, ListVersion: r.version, ClientSpinID: req.ClientSpinID, Game: game}
		if r.last != nil {
			next.Earlier = append(r.last.Earlier, r.last.ClientSpinID)
			next.Earlier = next.Earlier[max(0, len(next.Earlier)-recentSpinIDs):]
		}
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE wheel_lists SET last_spin = $2, updated_at = $3, expires_at = $4 WHERE streamer_id = $1`,
			streamerID, raw, now, now.Add(TTL)); err != nil {
			return fmt.Errorf("wheel: store spin: %w", err)
		}
		out = SpinResult{Spin: dto.NewSpin(sp, true), Game: dto.NewWheelGame(game, true), Version: r.version, Fresh: true}
		return nil
	})
	if err != nil {
		return SpinResult{}, err
	}
	if out.Fresh {
		s.opts.Spins.Inc()
	}
	return out, nil
}

// draw draws the next spin of r: the first round of a new game, the next round of a running
// one, or a normal spin.
func (s *Store) draw(r row, req dto.OwnSpinRequest, prev *auction.Spin, rules auction.WheelRules, now time.Time) (auction.Spin, *auction.Game, error) {
	slots := auction.ItemSlots(r.items)
	var game auction.Game
	running := r.last != nil && r.last.Game != nil && !r.last.Game.Over()
	start := req.Start
	switch {
	case req.Game != "" && (!running || r.last.Game.ID != req.Game):
		return auction.Spin{}, nil, &auction.Error{Code: auction.CodeSpinStale, Msg: "the game is over"}
	case start != nil && running:
		return auction.Spin{}, nil, &auction.Error{Code: auction.CodeGameRunning, Msg: "the wheel game is not over"}
	case start != nil:
		for i := range slots {
			slots[i].Key = strconv.Itoa(i + 1) // names may repeat, keys may not
		}
		g, err := auction.StartGame(slots, auction.GameOptions{Format: auction.Format(start.Format), Group: start.Group, Show: start.Show},
			nil, s.opts.Random, s.opts.NewID)
		if err != nil {
			return auction.Spin{}, nil, err
		}
		game = g
	case running:
		game = *r.last.Game
	default:
		sp, err := auction.DrawSpin(slots, prev, rules, now, s.opts.Random, s.opts.NewID)
		return sp, nil, err
	}
	sp, err := game.DrawRound(prev, rules, now, s.opts.Random, s.opts.NewID)
	if err != nil {
		return auction.Spin{}, nil, err
	}
	next, err := game.Play(sp)
	return sp, &next, err
}

// CancelGame gives up the list's game, if there is one, and returns the list.
func (s *Store) CancelGame(ctx context.Context, streamerID string) (dto.OwnWheel, error) {
	if _, err := s.pool.Exec(ctx, `UPDATE wheel_lists SET last_spin = last_spin - 'game' WHERE streamer_id = $1 AND last_spin ? 'game'`, streamerID); err != nil {
		return dto.OwnWheel{}, fmt.Errorf("wheel: cancel game: %w", err)
	}
	return s.Get(ctx, streamerID)
}

// WipeExpired removes the items and the spin of every list whose expiry has passed (the
// daily wheel.expire job) and returns how many it wiped. The rows keep their versions. A
// list revived by a concurrent PUT is re-checked after its lock and left alone.
// It works in batches of wipeBatch rows, so one run never holds many row locks or writes a
// huge transaction (M3 review nit).
func (s *Store) WipeExpired(ctx context.Context) (int64, error) {
	now := s.now()
	var total int64
	for {
		tag, err := s.pool.Exec(ctx, `
			UPDATE wheel_lists SET items = '[]', item_count = 0, last_spin = NULL
			 WHERE streamer_id IN (
			       SELECT streamer_id FROM wheel_lists
			        WHERE expires_at <= $1 AND (item_count > 0 OR last_spin IS NOT NULL)
			        LIMIT $2 FOR UPDATE SKIP LOCKED)
			   AND expires_at <= $1 AND (item_count > 0 OR last_spin IS NOT NULL)`, now, wipeBatch)
		if err != nil {
			return total, fmt.Errorf("wheel: wipe expired lists: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < wipeBatch {
			return total, nil
		}
	}
}

// wipeBatch is the number of lists WipeExpired wipes per statement (a variable for tests).
var wipeBatch int64 = 1_000
