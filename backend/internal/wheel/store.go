// Package wheel stores each streamer's own wheel list and draws its spins
// (docs/architecture/m2-design.md §5). The list is independent of auctions: its spins are
// never events and never in history. Item names may be viewer nicknames, so a list is
// deleted 30 days after its last change or spin (ADR-0013 retention).
package wheel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
// CodeWheelEmpty, CodeSpinInProgress).
var (
	// ErrHandleRequired: lists belong to streamers, so a user picks a handle first.
	ErrHandleRequired = errors.New("wheel: the user has no handle yet")
	// ErrBadRequest: a malformed request (clientSpinId, negative version).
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

// lastSpin is the stored latest spin of a list (wheel_lists.last_spin).
type lastSpin struct {
	Spin         auction.Spin `json:"spin"`
	ListVersion  int          `json:"listVersion"`  // the list version it was drawn on
	ClientSpinID string       `json:"clientSpinId"` // for idempotent retries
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
		sp := dto.NewSpin(r.last.Spin, nil, r.last.ListVersion == r.version)
		out.Spin = &sp
	}
	if !r.expiresAt.IsZero() {
		t := r.expiresAt
		out.ExpiresAt = &t
	}
	return out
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
// expired list is deleted here and reads as none.
func (s *Store) Get(ctx context.Context, streamerID string) (dto.OwnWheel, error) {
	now := s.now()
	r, err := scanRow(s.pool.QueryRow(ctx, `SELECT version, items, last_spin, expires_at FROM wheel_lists WHERE streamer_id = $1`, streamerID))
	if db.IsNoRows(err) {
		return empty(), nil
	}
	if err != nil {
		return dto.OwnWheel{}, fmt.Errorf("wheel: load list: %w", err)
	}
	if !r.expiresAt.After(now) {
		if _, err := s.pool.Exec(ctx, `DELETE FROM wheel_lists WHERE streamer_id = $1 AND expires_at <= $2`, streamerID, now); err != nil {
			return dto.OwnWheel{}, fmt.Errorf("wheel: delete expired list: %w", err)
		}
		return empty(), nil
	}
	return r.dto(), nil
}

// Put replaces the streamer's list if in.Version is the stored version (0 = none yet) and
// returns it with the next version. The latest spin is kept (no longer current). Errors:
// *auction.Error (CodeInvalid), *ConflictError, ErrHandleRequired, ErrBadRequest.
func (s *Store) Put(ctx context.Context, streamerID string, in dto.OwnWheelWrite) (dto.OwnWheel, error) {
	if in.Version < 0 {
		return dto.OwnWheel{}, fmt.Errorf("%w: version must not be negative", ErrBadRequest)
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
		// A new list, or a fresh start over one that expired but was not deleted yet. The
		// version keeps counting, so other tabs see a newer version and refetch.
		q = s.pool.QueryRow(ctx, `
			INSERT INTO wheel_lists (streamer_id, version, items, item_count, last_spin, updated_at, expires_at)
			SELECT user_id, 1, $2, $3, NULL, $4, $5 FROM streamers WHERE user_id = $1
			ON CONFLICT (streamer_id) DO UPDATE
			   SET version = wheel_lists.version + 1, items = EXCLUDED.items, item_count = EXCLUDED.item_count,
			       last_spin = NULL, updated_at = EXCLUDED.updated_at, expires_at = EXCLUDED.expires_at
			 WHERE wheel_lists.expires_at <= EXCLUDED.updated_at
			RETURNING version, items, last_spin, expires_at`, streamerID, raw, len(items), now, expires)
	} else {
		q = s.pool.QueryRow(ctx, `
			UPDATE wheel_lists SET version = version + 1, items = $3, item_count = $4, updated_at = $5, expires_at = $6
			 WHERE streamer_id = $1 AND version = $2 AND expires_at > $5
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
	Version int  // the list version
	Fresh   bool // drawn by this call (false: a retry with the same clientSpinId)
}

// Spin draws a spin of the streamer's list at version req.Version in one transaction
// (m2-design §5): the same clientSpinId as the latest spin returns that spin; a stale
// version is a *ConflictError; a spin before the previous one stopped is
// CodeSpinInProgress; an empty list is CodeWheelEmpty. Duration and dividing come from
// rules and are recorded in the spin; the list's expiry moves to now + TTL.
func (s *Store) Spin(ctx context.Context, streamerID string, req dto.OwnSpinRequest, rules auction.WheelRules) (SpinResult, error) {
	if !clientSpinIDPattern.MatchString(req.ClientSpinID) {
		return SpinResult{}, fmt.Errorf("%w: clientSpinId must match [A-Za-z0-9_-]{1,64}", ErrBadRequest)
	}
	if req.Version < 0 {
		return SpinResult{}, fmt.Errorf("%w: version must not be negative", ErrBadRequest)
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
		case !r.expiresAt.After(now):
			r = row{} // expired: as if absent (Get or the daily job deletes it)
		}
		if r.last != nil && r.last.ClientSpinID == req.ClientSpinID {
			out = SpinResult{Spin: dto.NewSpin(r.last.Spin, nil, r.last.ListVersion == r.version), Version: r.version}
			return nil
		}
		if req.Version != r.version {
			return &ConflictError{Current: r.version}
		}
		if r.version == 0 {
			return &auction.Error{Code: auction.CodeWheelEmpty, Msg: "the wheel list is empty"}
		}
		var prev *auction.Spin
		if r.last != nil {
			prev = &r.last.Spin
			if now.Before(prev.EndsAt()) {
				return &auction.Error{Code: auction.CodeSpinInProgress, Msg: "the previous spin has not stopped yet"}
			}
		}
		sp, err := auction.DrawSpin(auction.ItemSlots(r.items), prev, rules, now, s.opts.Random, s.opts.NewID)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(lastSpin{Spin: sp, ListVersion: r.version, ClientSpinID: req.ClientSpinID})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE wheel_lists SET last_spin = $2, updated_at = $3, expires_at = $4 WHERE streamer_id = $1`,
			streamerID, raw, now, now.Add(TTL)); err != nil {
			return fmt.Errorf("wheel: store spin: %w", err)
		}
		out = SpinResult{Spin: dto.NewSpin(sp, nil, true), Version: r.version, Fresh: true}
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

// DeleteExpired deletes the lists whose expiry has passed (the daily wheel.expire job).
func (s *Store) DeleteExpired(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM wheel_lists WHERE expires_at <= $1`, s.now())
	if err != nil {
		return 0, fmt.Errorf("wheel: delete expired lists: %w", err)
	}
	return tag.RowsAffected(), nil
}
