package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// store holds every SQL statement of the engine (m1-design §3, §4).
type store struct {
	pool *pgxpool.Pool
	// onChecks is Options.OnChecks.
	onChecks func(ctx context.Context, tx pgx.Tx, streamerID, auctionID string, reqs []auction.CheckRequest) error
}

// auctionRow is the part of an auctions row the engine needs before loading.
type auctionRow struct {
	ID, StreamerID string
	Status         auction.Status
	FinalSeq       int64
	Blocked        bool // the streamer is blocked (users.blocked_at, m5-design §7.5)
}

// storedEvent is an event with the columns that are not part of the domain event.
type storedEvent struct {
	Event       auction.Event
	ClientCmdID string
	UserID      string // who submitted the command (client_user_id); "" when unknown
	CmdSeq      int64  // first seq of the command that produced it (cmd_seq); 0 = the event's own
	Data        []byte // the event as JSON when already encoded (the actor encodes once)
	size        int    // bytes of the stored JSON, for the tail's memory budget
}

func (s *store) auction(ctx context.Context, id string) (auctionRow, error) {
	var (
		r        auctionRow
		finalSeq *int64
	)
	err := s.pool.QueryRow(ctx, `SELECT a.id::text, a.streamer_id::text, a.status, a.final_seq, u.blocked_at IS NOT NULL
		FROM auctions a JOIN users u ON u.id = a.streamer_id WHERE a.id = $1`, id).
		Scan(&r.ID, &r.StreamerID, &r.Status, &finalSeq, &r.Blocked)
	if db.IsNoRows(err) {
		return auctionRow{}, ErrNotFound
	}
	if err != nil {
		return auctionRow{}, fmt.Errorf("engine: load auction row: %w", err)
	}
	if finalSeq != nil {
		r.FinalSeq = *finalSeq
	}
	return r, nil
}

// --- leases (ADR-0003) ------------------------------------------------------------------

// acquireLease takes the lease when it is free: expired (expires_at <= now(), which is what
// a release sets, M1 review L13) or already this instance's. Two processes must never share
// an INSTANCE_ID (the app defaults it to the hostname), or they take the lease from each
// other.
func (s *store) acquireLease(ctx context.Context, id, instance, addr string, ttl time.Duration) (int64, error) {
	var epoch int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO auction_leases (auction_id, owner_instance, owner_addr, epoch, acquired_at, expires_at)
		VALUES ($1, $2, $3, 1, now(), now() + $4::interval)
		ON CONFLICT (auction_id) DO UPDATE
		   SET owner_instance = EXCLUDED.owner_instance, owner_addr = EXCLUDED.owner_addr,
		       epoch = auction_leases.epoch + 1, acquired_at = now(), expires_at = EXCLUDED.expires_at
		 WHERE auction_leases.expires_at <= now() OR auction_leases.owner_instance = EXCLUDED.owner_instance
		RETURNING epoch`, id, instance, addr, ttl).Scan(&epoch)
	if db.IsNoRows(err) {
		return 0, errNotOwner
	}
	if err != nil {
		return 0, fmt.Errorf("engine: acquire lease: %w", err)
	}
	return epoch, nil
}

// renewLeases extends the leases this instance holds at exactly the given epochs and
// returns the ones it still holds plus any whose streamer is now blocked in the database.
// A released or expired lease is never revived: once expires_at has passed, another owner
// may already be acquiring it (review finding 11).
func (s *store) renewLeases(ctx context.Context, instance string, ids []string, epochs []int64, ttl time.Duration) (held map[string]int64, blocked map[string]bool, err error) {
	rows, err := s.pool.Query(ctx, `
		UPDATE auction_leases l
		   SET expires_at = CASE WHEN u.blocked_at IS NULL THEN now() + $4::interval ELSE now() END
		  FROM unnest($2::uuid[], $3::bigint[]) AS held (auction_id, epoch)
		  JOIN auctions a ON a.id = held.auction_id
		  JOIN users u ON u.id = a.streamer_id
		 WHERE l.auction_id = held.auction_id AND l.epoch = held.epoch
		   AND l.owner_instance = $1 AND l.expires_at > now()
		RETURNING l.auction_id::text, l.epoch, u.blocked_at IS NOT NULL`, instance, ids, epochs, ttl)
	if err != nil {
		return nil, nil, fmt.Errorf("engine: renew leases: %w", err)
	}
	held = map[string]int64{}
	blocked = map[string]bool{}
	var (
		id        string
		epoch     int64
		isBlocked bool
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &epoch, &isBlocked}, func() error {
		if isBlocked {
			blocked[id] = true
			return nil
		}
		held[id] = epoch
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("engine: renew leases: %w", err)
	}
	return held, blocked, nil
}

// isUserBlocked reports whether streamerID is blocked in users.blocked_at.
func (s *store) isUserBlocked(ctx context.Context, streamerID string) (bool, error) {
	var blocked bool
	err := s.pool.QueryRow(ctx, `SELECT blocked_at IS NOT NULL FROM users WHERE id = $1`, streamerID).Scan(&blocked)
	if db.IsNoRows(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("engine: check blocked: %w", err)
	}
	return blocked, nil
}

// fenceStreamerLeases expires and bumps the epoch of any active remote leases belonging to
// streamerID so another instance owning a live auction cannot commit further batches.
func (s *store) fenceStreamerLeases(ctx context.Context, streamerID, excludeInstance string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE auction_leases l SET expires_at = now(), epoch = l.epoch + 1
		  FROM auctions a
		 WHERE l.auction_id = a.id AND a.streamer_id = $1 AND a.status = 'live'
		   AND l.owner_instance <> $2 AND l.expires_at > now()`, streamerID, excludeInstance)
	if err != nil {
		return fmt.Errorf("engine: fence streamer leases: %w", err)
	}
	return nil
}

// notifyEngine sends an out-of-band notification on the engine PostgreSQL LISTEN/NOTIFY channel.
func (s *store) notifyEngine(ctx context.Context, payload string) error {
	_, err := s.pool.Exec(ctx, `SELECT pg_notify($1, $2)`, engineNotifyChannel, payload)
	return err
}

// recentErasures loads participant IDs erased for streamerIDs at or after since from
// erasure_log, as a fallback if a LISTEN/NOTIFY message was missed during a reconnect.
func (s *store) recentErasures(ctx context.Context, streamerIDs []string, since time.Time) (map[string][]string, time.Time, error) {
	if len(streamerIDs) == 0 {
		return nil, since, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT streamer_id::text, participant_id::text, executed_at
		  FROM erasure_log
		 WHERE streamer_id = ANY($1::uuid[]) AND executed_at > $2
		 ORDER BY executed_at`, streamerIDs, since)
	if err != nil {
		return nil, since, fmt.Errorf("engine: load recent erasures: %w", err)
	}
	out := map[string][]string{}
	latest := since
	var sid, pid string
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&sid, &pid, &at}, func() error {
		out[sid] = append(out[sid], pid)
		if at.After(latest) {
			latest = at
		}
		return nil
	})
	if err != nil {
		return nil, since, fmt.Errorf("engine: load recent erasures: %w", err)
	}
	return out, latest, nil
}

// releaseLease lets the next owner acquire at once; the epoch is kept (ADR-0010).
func (s *store) releaseLease(ctx context.Context, id, instance string, epoch int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE auction_leases SET expires_at = now()
		WHERE auction_id = $1 AND owner_instance = $2 AND epoch = $3`, id, instance, epoch)
	if err != nil {
		return fmt.Errorf("engine: release lease: %w", err)
	}
	return nil
}

// --- events and snapshots ---------------------------------------------------------------

func (s *store) latestSnapshot(ctx context.Context, id string) (auction.Auction, bool, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT state FROM auction_snapshots WHERE auction_id = $1 ORDER BY seq DESC LIMIT 1`, id).Scan(&raw)
	if db.IsNoRows(err) {
		return auction.Auction{}, false, nil
	}
	if err != nil {
		return auction.Auction{}, false, fmt.Errorf("engine: load snapshot: %w", err)
	}
	var st auction.Auction
	if err := json.Unmarshal(raw, &st); err != nil {
		return auction.Auction{}, false, fmt.Errorf("engine: decode snapshot: %w", err)
	}
	return st, true, nil
}

// events returns the events with afterSeq < seq ≤ upTo (upTo 0 = no upper bound), in order.
func (s *store) events(ctx context.Context, id string, afterSeq, upTo int64) ([]storedEvent, error) {
	var out []storedEvent
	err := s.eachEvent(ctx, id, afterSeq, upTo, func(se storedEvent) error {
		out = append(out, se)
		return nil
	})
	return out, err
}

// eachEvent streams the events with afterSeq < seq ≤ upTo (upTo 0 = no upper bound) in
// order, without holding them all in memory. Callers whose fn queries the database must use
// eachEventPaged so the row cursor does not hold a second pool connection. When ctx carries
// a deadline longer than the pool's default 5 s statement_timeout (such as rollback
// preparation or activation of a large auction), a read-only transaction sets a local
// statement_timeout matching ctx's remaining budget so PostgreSQL does not cancel the scan
// prematurely.
func (s *store) eachEvent(ctx context.Context, id string, afterSeq, upTo int64, fn func(storedEvent) error) error {
	if upTo <= 0 {
		upTo = 1<<63 - 1
	}
	const q = `
		SELECT data, COALESCE(client_cmd_id, ''), COALESCE(client_user_id::text, '') FROM auction_events
		 WHERE auction_id = $1 AND seq > $2 AND seq <= $3 ORDER BY seq`
	var rows pgx.Rows
	var err error
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem > 5*time.Second {
			tx, terr := s.pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
			if terr != nil {
				return fmt.Errorf("engine: load events: %w", terr)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			if _, serr := tx.Exec(ctx, `SELECT set_config('statement_timeout', $1, true)`, strconv.FormatInt(rem.Milliseconds(), 10)); serr != nil {
				return fmt.Errorf("engine: load events: %w", serr)
			}
			rows, err = tx.Query(ctx, q, id, afterSeq, upTo)
		}
	}
	if rows == nil && err == nil {
		rows, err = s.pool.Query(ctx, q, id, afterSeq, upTo)
	}
	if err != nil {
		return fmt.Errorf("engine: load events: %w", err)
	}
	var (
		raw           []byte
		cmdID, userID string
	)
	_, err = pgx.ForEachRow(rows, []any{&raw, &cmdID, &userID}, func() error {
		var e auction.Event
		if err := json.Unmarshal(raw, &e); err != nil {
			return fmt.Errorf("decode event: %w", err)
		}
		return fn(storedEvent{Event: e, ClientCmdID: cmdID, UserID: userID, size: len(raw)})
	})
	if err != nil {
		return fmt.Errorf("engine: load events: %w", err)
	}
	return nil
}

const verifyEventPageSize = 1000

// eachEventPaged reads events in bounded pages and closes each row cursor before calling fn,
// so callbacks that query the database (such as Verify's verifyRollback) never hold two pool
// connections at once.
func (s *store) eachEventPaged(ctx context.Context, id string, afterSeq, upTo int64, fn func(storedEvent) error) error {
	if upTo <= 0 {
		upTo = 1<<63 - 1
	}
	cursor := afterSeq
	page := make([]storedEvent, 0, verifyEventPageSize)
	for cursor < upTo {
		page = page[:0]
		rows, err := s.pool.Query(ctx, `
			SELECT data, COALESCE(client_cmd_id, ''), COALESCE(client_user_id::text, '') FROM auction_events
			 WHERE auction_id = $1 AND seq > $2 AND seq <= $3 ORDER BY seq LIMIT $4`,
			id, cursor, upTo, verifyEventPageSize)
		if err != nil {
			return fmt.Errorf("engine: load events: %w", err)
		}
		var (
			raw           []byte
			cmdID, userID string
		)
		_, err = pgx.ForEachRow(rows, []any{&raw, &cmdID, &userID}, func() error {
			var e auction.Event
			if err := json.Unmarshal(raw, &e); err != nil {
				return fmt.Errorf("decode event: %w", err)
			}
			page = append(page, storedEvent{Event: e, ClientCmdID: cmdID, UserID: userID, size: len(raw)})
			return nil
		})
		if err != nil {
			return fmt.Errorf("engine: load events: %w", err)
		}
		if len(page) == 0 {
			return nil
		}
		for _, se := range page {
			if err := fn(se); err != nil {
				return fmt.Errorf("engine: load events: %w", err)
			}
			cursor = se.Event.Seq
		}
		if len(page) < verifyEventPageSize {
			return nil
		}
	}
	return nil
}

// writeSnapshot stores a snapshot only while this instance holds the lease at epoch, then
// keeps the newest three (m1-design §4.7).
func (s *store) writeSnapshot(ctx context.Context, id, instance string, epoch int64, st auction.Auction) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return fmt.Errorf("engine: encode snapshot: %w", err)
	}
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		// Only into a live auction (M1 review M9): a background snapshot racing the commit
		// that ends the auction must not leave a stale snapshot behind the final one. FOR
		// SHARE orders it with that commit's UPDATE of the row: either the snapshot commits
		// first (and the end deletes it) or it sees the auction ended and writes nothing.
		var live bool
		err := tx.QueryRow(ctx, `SELECT status = 'live' FROM auctions WHERE id = $1 FOR SHARE`, id).Scan(&live)
		if db.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("engine: write snapshot: %w", err)
		}
		if !live {
			return errEnded
		}
		tag, err := tx.Exec(ctx, `
			INSERT INTO auction_snapshots (auction_id, seq, v, state)
			SELECT $1, $2, 1, $3 WHERE EXISTS (
			    SELECT 1 FROM auction_leases WHERE auction_id = $1 AND owner_instance = $4 AND epoch = $5)
			ON CONFLICT (auction_id, seq) DO NOTHING`, id, st.Seq, raw, instance, epoch)
		if err != nil {
			return fmt.Errorf("engine: write snapshot: %w", err)
		}
		if tag.RowsAffected() == 0 {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM auction_snapshots WHERE auction_id = $1 AND seq = $2)`, id, st.Seq).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return errFenced
			}
		}
		_, err = tx.Exec(ctx, `
			DELETE FROM auction_snapshots WHERE auction_id = $1 AND seq < (
			    SELECT seq FROM auction_snapshots WHERE auction_id = $1 ORDER BY seq DESC OFFSET 2 LIMIT 1)`, id)
		return err
	})
}

// --- names and texts --------------------------------------------------------------------

func (s *store) names(ctx context.Context, ids []string) (map[string]string, error) {
	names, _, err := s.participants(ctx, ids)
	return names, err
}

// participants loads the nicknames of ids and which of them are staff: a user's own manual
// participant (`user:<id>`, the streamer or a moderator; m5-design §2.2, Bid.Staff).
func (s *store) participants(ctx context.Context, ids []string) (names map[string]string, staff map[string]bool, err error) {
	names, staff = map[string]string{}, map[string]bool{}
	if len(ids) == 0 {
		return names, staff, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, nickname, source = 'manual' AND source_user_key LIKE 'user:%'
		FROM participants WHERE id = ANY($1::uuid[])`, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("engine: load names: %w", err)
	}
	var id, nick string
	var isStaff bool
	_, err = pgx.ForEachRow(rows, []any{&id, &nick, &isStaff}, func() error {
		names[id] = nick
		if isStaff {
			staff[id] = true
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("engine: load names: %w", err)
	}
	return names, staff, nil
}

func (s *store) texts(ctx context.Context, keys []string) (map[string]bidText, error) {
	out := map[string]bidText{}
	if len(keys) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT bid_id::text, message, guess FROM bid_texts WHERE bid_id = ANY($1::uuid[])`, keys)
	if err != nil {
		return nil, fmt.Errorf("engine: load texts: %w", err)
	}
	var key string
	var t bidText
	_, err = pgx.ForEachRow(rows, []any{&key, &t.message, &t.guess}, func() error {
		out[key], t.guess = t, nil
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engine: load texts: %w", err)
	}
	return out, nil
}

// upsertParticipant resolves a participant (m1-design §4.3). An existing participant keeps
// its nickname: a later spelling ("Viewer_One" for "viewer_one") does not overwrite it, and
// an erased participant stays "Anonymous" (review finding 9).
func (s *store) upsertParticipant(ctx context.Context, newID, streamerID string, ref auction.ParticipantRef) (id, nickname string, err error) {
	err = s.pool.QueryRow(ctx, `
		INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (streamer_id, source, source_user_key) DO UPDATE
		   SET nickname = participants.nickname -- no change; DO UPDATE only so RETURNING sees the row
		RETURNING id::text, nickname`, newID, streamerID, string(ref.Source), ref.Key, ref.Nickname).Scan(&id, &nickname)
	if err != nil {
		return "", "", fmt.Errorf("engine: upsert participant: %w", err)
	}
	return id, nickname, nil
}

// displayName is the user's latest login display name, for their own manual participant.
func (s *store) displayName(ctx context.Context, userID string) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx, `SELECT display_name FROM user_logins WHERE user_id = $1 ORDER BY last_login_at DESC LIMIT 1`, userID).Scan(&name)
	if db.IsNoRows(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("engine: load display name: %w", err)
	}
	return name, nil
}

// --- create -----------------------------------------------------------------------------

// hasHandle reports whether the user is a streamer (picked a handle).
func (s *store) hasHandle(ctx context.Context, userID string) (bool, error) {
	var ok bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)`, userID).Scan(&ok); err != nil {
		return false, fmt.Errorf("engine: check handle: %w", err)
	}
	return ok, nil
}

// create inserts the auctions row and its AuctionCreated event in one transaction.
func (s *store) create(ctx context.Context, sum auction.Summary, ev auction.Event) error {
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO auctions (id, streamer_id, name, type, type_label, status, created_at)
			VALUES ($1, $2, $3, $4, $5, 'live', $6)`,
			sum.ID, sum.StreamerID, sum.Name, sum.Type, sum.TypeLabel, sum.CreatedAt)
		if err != nil {
			return err
		}
		return insertEvents(ctx, tx, sum.ID, []storedEvent{{Event: ev}})
	})
	if db.IsUniqueViolation(err, "auctions_one_live_per_streamer") {
		id, cerr := s.liveAuctionID(ctx, sum.StreamerID)
		if cerr != nil {
			return cerr
		}
		return &LiveAuctionExistsError{AuctionID: id}
	}
	if err != nil {
		return fmt.Errorf("engine: create auction: %w", err)
	}
	return nil
}

func (s *store) liveAuctionID(ctx context.Context, streamerID string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `SELECT id::text FROM auctions WHERE streamer_id = $1 AND status = 'live'`, streamerID).Scan(&id)
	if db.IsNoRows(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("engine: find live auction: %w", err)
	}
	return id, nil
}

func insertEvents(ctx context.Context, tx pgx.Tx, auctionID string, events []storedEvent) error {
	rows := make([][]any, len(events))
	for i, se := range events {
		e := se.Event
		data := se.Data
		if data == nil {
			var err error
			if data, err = json.Marshal(e); err != nil {
				return fmt.Errorf("encode event %d: %w", e.Seq, err)
			}
		}
		touches := e.Touches()
		refs := make([]string, len(touches))
		for j, r := range touches {
			refs[j] = r.String()
		}
		var user *string
		if se.ClientCmdID != "" {
			user = nullIfEmpty(se.UserID)
		}
		cmdSeq := se.CmdSeq
		if cmdSeq == 0 {
			cmdSeq = e.Seq
		}
		rows[i] = []any{auctionID, e.Seq, string(e.Type), e.At, string(e.Actor.Kind),
			nullIfEmpty(e.Actor.ID), nullIfZero(e.Causation), nullIfEmpty(se.ClientCmdID), user, refs, cmdSeq, data}
	}
	_, err := tx.CopyFrom(ctx, pgx.Identifier{"auction_events"},
		[]string{"auction_id", "seq", "type", "at", "actor_kind", "actor_id", "causation", "client_cmd_id", "client_user_id", "touches", "cmd_seq", "data"},
		pgx.CopyFromRows(rows))
	if err != nil {
		return fmt.Errorf("insert events: %w", err)
	}
	return nil
}

func nullIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func nullIfZero(v int64) *int64 {
	if v == 0 {
		return nil
	}
	return &v
}

// --- commit (m1-design §4.6) ------------------------------------------------------------

// commitBatch is everything one batch writes, in one transaction.
type commitBatch struct {
	AuctionID, StreamerID, Instance string
	Epoch                           int64
	Events                          []storedEvent
	Texts                           []auction.BidText
	Summary                         *auction.Summary // set when the row changed
	Autosave                        *autosave        // set when a Decision asked for it
	Final                           *auction.Auction // set when the batch ended the auction
	Consumed                        []consumedRow    // inbox rows this batch delivered (I1)
	Redemptions                     []redemptionWrite
	Checks                          []auction.CheckRequest // AI checks these events start
	Tickets                         []auction.TicketUpdate // verifiable random (tickets.go)
	Result                          *commitResult          // filled by a successful commit
}

// commitResult is what a commit reports back besides success.
type commitResult struct {
	// Skipped is, per Redemptions entry, "" when it was applied as asked or the dto.Skip*
	// reason it was not.
	Skipped []string
}

// consumedRow is an inbox row a batch delivered and the seq of its BidQueued.
type consumedRow struct {
	ID  string
	Seq int64
}

// redemptionWrite is a Decision.Redemptions entry with the user who asked for it ("" for
// none, e.g. the integration).
type redemptionWrite struct {
	InboxID string
	Status  auction.RedemptionStatus
	UserID  string
	env     *envelope // the command that asked, for skipped requests
}

// errInboxConflict: an inbox row this batch would consume is no longer pending (a stale or
// repeated delivery raced it); the batch is rolled back (m3-design §4.3).
var errInboxConflict = errors.New("engine: inbox row already consumed")

type autosave struct {
	ID, Name, Type, TypeLabel string
	Lots                      []auction.SavedLot
}

// textRetention is how long a bid message is kept (ADR-0013 §3).
const textRetention = "12 months"

func (s *store) commit(ctx context.Context, b commitBatch) error {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var one int
		err := tx.QueryRow(ctx, `SELECT 1 FROM auction_leases
			WHERE auction_id = $1 AND owner_instance = $2 AND epoch = $3 FOR SHARE`, b.AuctionID, b.Instance, b.Epoch).Scan(&one)
		if db.IsNoRows(err) {
			return errFenced
		}
		if err != nil {
			return err
		}
		if len(b.Events) > 0 {
			if err := insertEvents(ctx, tx, b.AuctionID, b.Events); err != nil {
				if db.IsUniqueViolation(err, "") {
					return errFenced // the (auction_id, seq) key: someone else wrote this seq
				}
				return err
			}
		}
		if err := consumeInbox(ctx, tx, b); err != nil {
			return err
		}
		// A delivered bid's text exists from ingest (auction_id NULL): the commit links it to
		// the auction, once (m3-design §4.3). Lock each text's participant FOR KEY SHARE (same id
		// order as privacy.Eraser's FOR UPDATE) so an in-flight delivery cannot re-insert a
		// message after erasure deletes it, while never conflicting with ingest's ON CONFLICT DO
		// UPDATE (FOR NO KEY UPDATE) on the same participant row.
		if len(b.Texts) > 0 {
			pids := make([]string, 0, len(b.Texts))
			seen := make(map[string]struct{}, len(b.Texts))
			for _, t := range b.Texts {
				if _, ok := seen[t.ParticipantID]; !ok && !t.Checked {
					seen[t.ParticipantID] = struct{}{}
					pids = append(pids, t.ParticipantID)
				}
			}
			rows, err := tx.Query(ctx, `SELECT id::text, erased_at IS NOT NULL
				FROM participants WHERE id = ANY($1::uuid[]) ORDER BY id FOR KEY SHARE`, pids)
			if err != nil {
				return fmt.Errorf("lock bid text participants: %w", err)
			}
			erased := make(map[string]bool, len(pids))
			var pid string
			var isErased bool
			if _, err := pgx.ForEachRow(rows, []any{&pid, &isErased}, func() error {
				if isErased {
					erased[pid] = true
				}
				return nil
			}); err != nil {
				return fmt.Errorf("read bid text participants: %w", err)
			}
			for _, t := range b.Texts {
				if t.Checked { // finds nothing once the message was erased
					if _, err := tx.Exec(ctx, `UPDATE bid_texts SET guess = $2 WHERE bid_id = $1`, t.BidID, t.Guess); err != nil {
						return fmt.Errorf("store a title guess: %w", err)
					}
					continue
				}
				if erased[t.ParticipantID] {
					continue
				}
				if _, err := tx.Exec(ctx, `
					INSERT INTO bid_texts (bid_id, streamer_id, auction_id, participant_id, message, received_at, expires_at)
					VALUES ($1, $2, $3, $4, $5, $6::timestamptz, $6::timestamptz + $7::interval)
					ON CONFLICT (bid_id) DO UPDATE SET auction_id = EXCLUDED.auction_id WHERE bid_texts.auction_id IS NULL`,
					t.BidID, b.StreamerID, b.AuctionID, t.ParticipantID, t.Message, t.ReceivedAt, textRetention); err != nil {
					return fmt.Errorf("insert bid text: %w", err)
				}
			}
		}
		skipped, err := settleRedemptions(ctx, tx, b)
		if err != nil {
			return err
		}
		if b.Result != nil {
			b.Result.Skipped = skipped
		}
		if len(b.Checks) > 0 && s.onChecks != nil {
			if err := s.onChecks(ctx, tx, b.StreamerID, b.AuctionID, b.Checks); err != nil {
				return fmt.Errorf("start AI checks: %w", err)
			}
		}
		if err := writeTickets(ctx, tx, b); err != nil {
			return err
		}
		if b.Summary != nil {
			if err := updateSummary(ctx, tx, *b.Summary); err != nil {
				return err
			}
		}
		if a := b.Autosave; a != nil {
			var total int64
			for _, l := range a.Lots {
				total += l.Amount
			}
			lots, err := json.Marshal(a.Lots)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO saves (id, streamer_id, kind, name, auction_type, type_label, lots, lot_count, total)
				VALUES ($1, $2, 'autosave', $3, $4, $5, $6, $7, $8)
				ON CONFLICT (streamer_id, kind) WHERE kind <> 'named' DO UPDATE
				   SET name = EXCLUDED.name, auction_type = EXCLUDED.auction_type, type_label = EXCLUDED.type_label,
				       lots = EXCLUDED.lots, lot_count = EXCLUDED.lot_count, total = EXCLUDED.total, updated_at = now()`,
				a.ID, b.StreamerID, a.Name, a.Type, a.TypeLabel, lots, len(a.Lots), total); err != nil {
				return fmt.Errorf("write autosave: %w", err)
			}
		}
		if f := b.Final; f != nil {
			raw, err := json.Marshal(f)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO auction_snapshots (auction_id, seq, v, state) VALUES ($1, $2, 1, $3)
				ON CONFLICT (auction_id, seq) DO UPDATE SET state = EXCLUDED.state`, b.AuctionID, f.Seq, raw); err != nil {
				return fmt.Errorf("write final snapshot: %w", err)
			}
			if _, err := tx.Exec(ctx, `DELETE FROM auction_snapshots WHERE auction_id = $1 AND seq < $2`, b.AuctionID, f.Seq); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE auction_leases SET expires_at = now() WHERE auction_id = $1 AND epoch = $2`, b.AuctionID, b.Epoch); err != nil {
				return err
			}
		}
		return nil
	})
}

// consumeInbox marks the inbox rows the batch delivered (I1). Every row must still be
// pending for this streamer; a short count rolls the whole batch back (errInboxConflict).
func consumeInbox(ctx context.Context, tx pgx.Tx, b commitBatch) error {
	if len(b.Consumed) == 0 {
		return nil
	}
	ids := make([]string, len(b.Consumed))
	seqs := make([]int64, len(b.Consumed))
	for i, c := range b.Consumed {
		ids[i], seqs[i] = c.ID, c.Seq
	}
	tag, err := tx.Exec(ctx, `
		UPDATE inbox SET state = 'delivered', auction_id = $1, consumed_seq = c.seq, delivered_at = now()
		  FROM unnest($2::uuid[], $3::bigint[]) AS c(id, seq)
		 WHERE inbox.id = c.id AND inbox.streamer_id = $4 AND inbox.state = 'pending'`,
		b.AuctionID, ids, seqs, b.StreamerID)
	if err != nil {
		return fmt.Errorf("consume inbox: %w", err)
	}
	if tag.RowsAffected() != int64(len(ids)) {
		return errInboxConflict
	}
	return nil
}

// settleRedemptions writes the provider statuses the batch asks for (refund → canceled,
// remove without refund → fulfilled). It is not count-guarded: a bid leaves the auction even
// when its redemption cannot be settled as asked (m3-design §4.3). A row is written only when
// it was delivered to this auction and no other status is wanted for it yet: a refund never
// overrides an earlier "remove without refund" whose provider call is still pending, and never
// touches rows of another auction. A redemption already settled at the provider keeps its
// wanted status and is marked settled_on_twitch; "unknown" (not yet learned) is settled like
// an open one. It returns, per request (aligned with b.Redemptions), "" when it was applied as
// asked, or the reason the redemptions page shows (dto.SkipNotFound, dto.SkipInProgress,
// dto.SkipSettled).
//
// Requests of one batch for the same row (two tabs: "remove without refund" and a refund)
// run in batch order, as if committed one after another: the k-th request for a row goes in
// the k-th UPDATE. One UPDATE … FROM unnest with two source rows for one target row applies
// an arbitrary one of them (M3 review H1).
func settleRedemptions(ctx context.Context, tx pgx.Tx, b commitBatch) ([]string, error) {
	if len(b.Redemptions) == 0 {
		return nil, nil
	}
	reasons := make([]string, len(b.Redemptions))
	var rounds [][]int // indices into b.Redemptions; at most one per row in each round
	nth := map[string]int{}
	for i, r := range b.Redemptions {
		k := nth[r.InboxID]
		nth[r.InboxID] = k + 1
		if k == len(rounds) {
			rounds = append(rounds, nil)
		}
		rounds[k] = append(rounds[k], i)
	}
	for _, round := range rounds {
		if err := settleRound(ctx, tx, b, round, reasons); err != nil {
			return nil, fmt.Errorf("settle redemptions: %w", err)
		}
	}
	return reasons, nil
}

// settleRound writes the requests at the given indices of b.Redemptions (distinct rows) and
// records each one's outcome in reasons.
func settleRound(ctx context.Context, tx pgx.Tx, b commitBatch, round []int, reasons []string) error {
	ids := make([]string, len(round))
	statuses := make([]string, len(round))
	users := make([]*string, len(round))
	for j, i := range round {
		r := b.Redemptions[i]
		ids[j], statuses[j], users[j] = r.InboxID, string(r.Status), nullIfEmpty(r.UserID)
	}
	// A row settled as asked at the provider (e.g. canceled on Twitch while a part stayed
	// counted) loses its still_counted mark once the streamer removes what was left: nothing
	// of it counts any more (M3 review L2).
	rows, err := tx.Query(ctx, `
		UPDATE inbox SET
		       status_wanted       = CASE WHEN redemption_status IN ('unfulfilled', 'unknown') THEN r.status ELSE status_wanted END,
		       status_error        = CASE WHEN redemption_status IN ('unfulfilled', 'unknown') THEN status_error
		                                  WHEN redemption_status = r.status THEN NULLIF(status_error, 'still_counted')
		                                  ELSE 'settled_on_twitch' END,
		       status_requested_by = r.requested_by, status_requested_at = now()
		  FROM unnest($1::uuid[], $2::text[], $3::uuid[]) AS r(id, status, requested_by)
		 WHERE inbox.id = r.id AND inbox.streamer_id = $4 AND inbox.auction_id = $5 AND inbox.state = 'delivered'
		   AND (inbox.status_wanted IS NULL OR inbox.status_wanted = r.status)
		RETURNING inbox.id::text, inbox.redemption_status`,
		ids, statuses, users, b.StreamerID, b.AuctionID)
	if err != nil {
		return err
	}
	written := map[string]string{} // id → redemption_status
	var id, status string
	if _, err := pgx.ForEachRow(rows, []any{&id, &status}, func() error { written[id] = status; return nil }); err != nil {
		return err
	}
	var missing []string
	for j, i := range round {
		st, ok := written[ids[j]]
		switch {
		case !ok:
			missing = append(missing, ids[j])
			reasons[i] = dto.SkipNotFound
		case st != "unfulfilled" && st != "unknown":
			reasons[i] = dto.SkipSettled
		default:
			reasons[i] = ""
		}
	}
	if len(missing) == 0 {
		return nil
	}
	// Why the others were not written: another auction, not delivered, or unknown → not
	// found; another status already wanted → in progress.
	rows, err = tx.Query(ctx, `SELECT id::text FROM inbox
		 WHERE id = ANY($1::uuid[]) AND streamer_id = $2 AND auction_id = $3 AND state = 'delivered'`,
		missing, b.StreamerID, b.AuctionID)
	if err != nil {
		return err
	}
	inProgress := map[string]bool{}
	if _, err := pgx.ForEachRow(rows, []any{&id}, func() error { inProgress[id] = true; return nil }); err != nil {
		return err
	}
	for j, i := range round {
		if inProgress[ids[j]] {
			reasons[i] = dto.SkipInProgress
		}
	}
	return nil
}

// consumedInbox returns the inbox rows an auction consumed and the seq of each one's
// BidQueued, for the actor's duplicate check (m3-design §4.2).
func (s *store) consumedInbox(ctx context.Context, auctionID string) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT id::text, consumed_seq FROM inbox WHERE auction_id = $1 AND consumed_seq IS NOT NULL`, auctionID)
	if err != nil {
		return nil, fmt.Errorf("engine: load consumed inbox rows: %w", err)
	}
	out := map[string]int64{}
	var (
		id  string
		seq int64
	)
	_, err = pgx.ForEachRow(rows, []any{&id, &seq}, func() error { out[id] = seq; return nil })
	if err != nil {
		return nil, fmt.Errorf("engine: load consumed inbox rows: %w", err)
	}
	return out, nil
}

func updateSummary(ctx context.Context, tx pgx.Tx, s auction.Summary) error {
	var (
		endedAt                       *time.Time
		method, winnerLot, winnerName *string
		winnerTotal, total, finalSeq  *int64
		winnerEff, pool, atOrBelow    *int64
		spinSeq                       *int64
		lotCount, bidCount            *int
	)
	if s.Ended() {
		endedAt = &s.EndedAt
		m := string(s.Winner.Method)
		method = &m
		winnerLot = nullIfEmpty(s.Winner.LotID)
		winnerName = nullIfEmpty(s.Winner.LotName)
		if s.Winner.LotID != "" {
			winnerTotal = &s.Winner.Total
			winnerEff = &s.Winner.Effective
		}
		pool, atOrBelow, spinSeq = nullIfZero(s.Winner.PoolTotal), nullIfZero(s.Winner.AtOrBelow), nullIfZero(s.Winner.SpinSeq)
		lotCount, bidCount = &s.Stats.LotCount, &s.Stats.BidCount
		total, finalSeq = &s.Stats.Total, &s.Stats.FinalSeq
	}
	_, err := tx.Exec(ctx, `
		UPDATE auctions SET name = $2, type = $3, type_label = $4, status = $5, ended_at = $6, end_method = $7,
		       winner_lot_id = $8, winner_name = $9, winner_total = $10, lot_count = $11, bid_count = $12,
		       total = $13, final_seq = $14, winner_effective = $15, winner_pool = $16,
		       winner_at_or_below = $17, winner_spin_seq = $18
		 WHERE id = $1`,
		s.ID, s.Name, s.Type, s.TypeLabel, string(s.Status), endedAt, method,
		winnerLot, winnerName, winnerTotal, lotCount, bidCount, total, finalSeq,
		winnerEff, pool, atOrBelow, spinSeq)
	if err != nil {
		return fmt.Errorf("update auction row: %w", err)
	}
	return nil
}

// --- reads for the HTTP API ------------------------------------------------------------

const summaryColumns = `id::text, name, type, type_label, status, created_at, ended_at, end_method,
	COALESCE(winner_lot_id::text, ''), COALESCE(winner_name, ''), winner_total, lot_count, bid_count, total,
	COALESCE(winner_effective, 0), COALESCE(winner_pool, 0), COALESCE(winner_at_or_below, 0), COALESCE(winner_spin_seq, 0),
	public_hidden`

type summaryRow struct {
	ID, Name, Type, TypeLabel, Status string
	CreatedAt                         time.Time
	EndedAt                           *time.Time
	EndMethod                         *string
	WinnerLotID, WinnerName           string
	WinnerTotal                       *int64
	LotCount, BidCount                *int
	Total                             *int64
	// M2 chance columns; 0 when unknown (ended before M2, or no winner).
	WinnerEffective, WinnerPool, WinnerAtOrBelow, WinnerSpinSeq int64
	Hidden                                                      bool
}

func (r *summaryRow) scanArgs() []any {
	return []any{&r.ID, &r.Name, &r.Type, &r.TypeLabel, &r.Status, &r.CreatedAt, &r.EndedAt, &r.EndMethod,
		&r.WinnerLotID, &r.WinnerName, &r.WinnerTotal, &r.LotCount, &r.BidCount, &r.Total,
		&r.WinnerEffective, &r.WinnerPool, &r.WinnerAtOrBelow, &r.WinnerSpinSeq, &r.Hidden}
}

func (s *store) liveSummary(ctx context.Context, streamerID string) (*summaryRow, error) {
	var r summaryRow
	err := s.pool.QueryRow(ctx, `SELECT `+summaryColumns+` FROM auctions WHERE streamer_id = $1 AND status = 'live'`, streamerID).Scan(r.scanArgs()...)
	if db.IsNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("engine: load live auction: %w", err)
	}
	return &r, nil
}

// endedPage lists ended auctions newest first, after the (endedAt, id) cursor if set.
func (s *store) endedPage(ctx context.Context, streamerID string, after *cursor, limit int) ([]summaryRow, error) {
	var (
		rows pgx.Rows
		err  error
	)
	if after == nil {
		rows, err = s.pool.Query(ctx, `SELECT `+summaryColumns+` FROM auctions
			WHERE streamer_id = $1 AND status = 'ended' ORDER BY ended_at DESC, id DESC LIMIT $2`, streamerID, limit)
	} else {
		rows, err = s.pool.Query(ctx, `SELECT `+summaryColumns+` FROM auctions
			WHERE streamer_id = $1 AND status = 'ended' AND (ended_at, id) < ($2, $3::uuid)
			ORDER BY ended_at DESC, id DESC LIMIT $4`, streamerID, after.EndedAt, after.ID, limit)
	}
	if err != nil {
		return nil, fmt.Errorf("engine: list ended auctions: %w", err)
	}
	defer rows.Close()
	var out []summaryRow
	for rows.Next() {
		var r summaryRow
		if err := rows.Scan(r.scanArgs()...); err != nil {
			return nil, fmt.Errorf("engine: list ended auctions: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("engine: list ended auctions: %w", err)
	}
	return out, nil
}

var errNoSnapshot = errors.New("engine: ended auction has no final snapshot")
