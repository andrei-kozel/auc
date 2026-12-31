// Package ingest receives payments from integrations and turns them into bids exactly once
// (docs/architecture/m3-design.md §6, ADR-0007): the Twitch EventSub webhook receiver, the
// inbox (one row per payment, unique per streamer, source and external id), its delivery
// into the live auction by River jobs, redemption status updates in both directions, and
// the HTTP handlers of the redemptions page and the end-of-auction settle dialog.
//
// Rules (m3-design §1): a payment is never lost and never counted twice (I1); every 2xx to
// Twitch follows a committed transaction (I2); redemption status lives in the inbox row (I3);
// provider text is sanitised, never rejected (I4).
package ingest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"auc/backend/internal/auction"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/integrations"
	"auc/backend/internal/twitch/eventsub"
)

// Engine is what ingest needs from the auction engine (m3-design §4.1).
type Engine interface {
	Deliver(ctx context.Context, streamerID, connectionID string, in auction.IncomingBid) (engine.DeliverResult, error)
	SubmitCommand(ctx context.Context, userID, auctionID, clientCmdID string, cmd auction.Command) (dto.CommandResult, error)
	SubmitIntegration(ctx context.Context, streamerID, connectionID string, cmd auction.Command) (dto.CommandResult, error)
	SettleAccess(ctx context.Context, userID, auctionID string) (engine.SettleAccess, error)
	RedemptionGroups(ctx context.Context, userID, auctionID string) (map[string]auction.SettleFlags, *auction.Winner, error)
}

// Options configure the Service.
type Options struct {
	Pool   *pgxpool.Pool
	Logger *slog.Logger
	// Directory resolves webhook events to connections (integrations).
	Directory integrations.Directory
	// Twitch changes and reads redemption statuses (integrations.Service.Redemptions()).
	Twitch integrations.Redemptions
	// OnRedemptions runs after unsettled rows or statuses of a streamer changed (WS
	// `redemptions`, m3-design §7.3). Must not block.
	OnRedemptions func(streamerID string)
	Metrics       *Metrics         // nil: unregistered metrics
	NewID         func() string    // nil: UUIDv7
	Now           func() time.Time // nil: time.Now
}

// Service is the inbox. It implements integrations.Ingest.
type Service struct {
	opts   Options
	log    *slog.Logger
	m      *Metrics
	engine Engine
	jobs   *river.Client[pgx.Tx]

	// notify coalesces OnRedemptions from the engine (it must not block): streamers whose
	// wanted statuses need a redemptions.apply, handled by Run.
	notifyMu sync.Mutex
	notify   map[string]struct{}
	wake     chan struct{}
}

var _ integrations.Ingest = (*Service)(nil)

// New returns a Service. SetEngine and SetJobs complete it before it is used.
func New(opts Options) (*Service, error) {
	if opts.Pool == nil {
		return nil, errors.New("ingest: Pool is required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.NewID == nil {
		opts.NewID = func() string { return uuid.Must(uuid.NewV7()).String() }
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	m := opts.Metrics
	if m == nil {
		m = NewMetrics()
	}
	return &Service{opts: opts, log: opts.Logger, m: m, notify: map[string]struct{}{}, wake: make(chan struct{}, 1)}, nil
}

// SetEngine sets the auction engine (built by the api role; nil in other processes, where
// the inbox queue does not run).
func (s *Service) SetEngine(e Engine) { s.engine = e }

// SetJobs sets the River client used to insert jobs (insert-only is enough).
func (s *Service) SetJobs(c *river.Client[pgx.Tx]) { s.jobs = c }

// SetDirectory and SetTwitch set the integration collaborators when they are built after
// the Service.
func (s *Service) SetDirectory(d integrations.Directory) { s.opts.Directory = d }

// SetTwitch sets the client that changes redemption statuses at Twitch.
func (s *Service) SetTwitch(r integrations.Redemptions) { s.opts.Twitch = r }

// SetOnRedemptions sets the redemptions-changed callback.
func (s *Service) SetOnRedemptions(f func(streamerID string)) { s.opts.OnRedemptions = f }

// textRetention is how long a bid message is kept (ADR-0013 §3), as in the engine.
const textRetention = "12 months"

// Errors of Insert that mean "ignore the event" (logged, answered 2xx: Twitch would resend
// the same bad event forever otherwise).
var errIgnored = errors.New("ingest: event ignored")

// Insert stores one redemption idempotently and schedules its delivery (m3-design §6.2),
// in one transaction: participant upsert, inbox row (ON CONFLICT DO NOTHING), its message in
// bid_texts and the inbox.deliver job. A duplicate inserts nothing and returns false. Used by
// the webhook and by the backfill after a resubscribe.
func (s *Service) Insert(ctx context.Context, conn integrations.Connection, ev eventsub.RedemptionEvent, raw []byte) (bool, error) {
	inserted, err := s.insert(ctx, conn, ev, raw)
	if errors.Is(err, errIgnored) {
		return false, nil
	}
	return inserted, err
}

func (s *Service) insert(ctx context.Context, conn integrations.Connection, ev eventsub.RedemptionEvent, raw []byte) (bool, error) {
	if s.jobs == nil {
		return false, errors.New("ingest: no job client")
	}
	// NUL cannot be stored in text or jsonb (22P05/22021): strip it from the keys and the
	// raw payload; the texts are cleaned below anyway (I4).
	ev.ID, ev.UserID, ev.Reward.ID = stripNUL(ev.ID), stripNUL(ev.UserID), stripNUL(ev.Reward.ID)
	raw = cleanRaw(raw)
	inserted, err := s.insertTx(ctx, conn, ev, raw)
	if isOwnerGone(err) {
		// The connection (or the streamer) was deleted after it was looked up: a disconnect
		// racing the event. Like an event for a channel nobody connected, it is not ours to
		// store; not an unstorable payment (M3 review L11). It stays UNFULFILLED on Twitch.
		s.log.WarnContext(ctx, "ingest: redemption for a connection deleted meanwhile; ignored",
			"connection_id", conn.ID, "redemption_id", ev.ID)
		return false, errIgnored
	}
	if isDataError(err) && raw != nil {
		// Something in the payload the database refuses: store the payment without it.
		s.log.ErrorContext(ctx, "ingest: storing a redemption without its raw payload", "connection_id", conn.ID, "err", err)
		inserted, err = s.insertTx(ctx, conn, ev, nil)
	}
	if isDataError(err) {
		// Retrying cannot help, and a 500 would make Twitch resend it forever (and revoke the
		// subscription): log it with ids only and acknowledge.
		// The redemption stays UNFULFILLED on Twitch, where the streamer can still act on it.
		s.log.ErrorContext(ctx, "ingest: redemption refused by the database; not stored",
			"connection_id", conn.ID, "broadcaster_id", conn.BroadcasterID, "reward_id", ev.Reward.ID,
			"redemption_id", ev.ID, "err", err)
		s.m.unstorable.WithLabelValues(string(auction.SourceTwitch)).Inc()
		return false, errIgnored
	}
	return inserted, err
}

// isOwnerGone reports a foreign key violation: in Insert only the connection or the streamer
// a row refers to can be missing (the participant is upserted in the same transaction).
func isOwnerGone(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503"
}

// isDataError reports a database error that a retry of the same data cannot cure: data
// exceptions (class 22) and integrity violations (class 23).
func isDataError(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && (strings.HasPrefix(pgErr.Code, "22") || strings.HasPrefix(pgErr.Code, "23"))
}

func stripNUL(s string) string { return strings.ReplaceAll(s, "\x00", "") }

// cleanRaw returns raw without NUL characters in its strings (jsonb refuses \u0000), or nil
// when it is not valid JSON.
func cleanRaw(raw []byte) []byte {
	if len(raw) == 0 {
		return nil
	}
	if !bytes.Contains(raw, []byte(`\u0000`)) {
		return raw
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil
	}
	out, err := json.Marshal(stripNULs(v))
	if err != nil {
		return nil
	}
	return out
}

func stripNULs(v any) any {
	switch x := v.(type) {
	case string:
		return stripNUL(x)
	case []any:
		for i := range x {
			x[i] = stripNULs(x[i])
		}
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[stripNUL(k)] = stripNULs(e)
		}
		return out
	}
	return v
}

func (s *Service) insertTx(ctx context.Context, conn integrations.Connection, ev eventsub.RedemptionEvent, raw []byte) (bool, error) {
	amount := ev.Reward.Cost
	if amount < 1 || amount > auction.MaxBidAmount {
		s.log.ErrorContext(ctx, "ingest: redemption cost out of range; ignored", "connection_id", conn.ID, "cost", amount)
		return false, errIgnored
	}
	if n := len(ev.ID); n < 1 || n > 128 || ev.UserID == "" {
		s.log.ErrorContext(ctx, "ingest: redemption without a valid id or user; ignored", "connection_id", conn.ID)
		return false, errIgnored
	}
	nickname := auction.CleanIncomingNickname(ev.UserName, ev.UserLogin)
	message := auction.CleanIncomingMessage(ev.UserInput)
	receivedAt := ev.RedeemedAt
	if receivedAt.IsZero() {
		receivedAt = s.opts.Now()
	}
	receivedAt = receivedAt.UTC()
	// The status at Twitch when it arrived: a reward that skips the request queue is
	// fulfilled at once; a redemption canceled before we saw it never reaches an auction.
	status, state, reason := dto.StatusUnfulfilled, dto.RedemptionPending, ""
	switch ev.Status {
	case eventsub.RedemptionFulfilled:
		status = dto.StatusFulfilled
	case eventsub.RedemptionCanceled:
		status, state, reason = dto.StatusCanceled, dto.RedemptionDropped, dto.DropCanceled
	}
	var rawArg any
	if len(raw) > 0 {
		rawArg = string(raw) // as text, so pgx sends it to jsonb as is
	}

	inserted := false
	err := pgx.BeginFunc(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		var participantID string
		var erased bool
		if err := tx.QueryRow(ctx, `
			INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
			VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (streamer_id, source, source_user_key) DO UPDATE
			   SET nickname = participants.nickname -- no change; DO UPDATE only so RETURNING sees the row
			RETURNING id::text, erased_at IS NOT NULL`, s.opts.NewID(), conn.StreamerID, string(auction.SourceTwitch), ev.UserID, nickname).
			Scan(&participantID, &erased); err != nil {
			return fmt.Errorf("upsert participant: %w", err)
		}
		if erased {
			// The bid counts, as Anonymous; the message and the payload (with the name) are not
			// kept (PD5-16). The upsert holds the row, so a running erasure is before or after.
			rawArg, message = nil, ""
		}
		var id string
		err := tx.QueryRow(ctx, `
			INSERT INTO inbox (id, streamer_id, connection_id, source, external_id, participant_id, amount,
			                   reward_id, received_at, raw, state, reason, redemption_status)
			VALUES ($1, $2, $3, $4, $5, $6, $7, NULLIF($8, ''), $9, $10, $11, NULLIF($12, ''), $13)
			ON CONFLICT (streamer_id, source, external_id) DO NOTHING
			RETURNING id::text`,
			s.opts.NewID(), conn.StreamerID, conn.ID, string(auction.SourceTwitch), ev.ID, participantID, amount,
			ev.Reward.ID, receivedAt, rawArg, state, reason, status).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // a duplicate (resend, backfill, another instance)
		}
		if err != nil {
			return fmt.Errorf("insert inbox row: %w", err)
		}
		inserted = true
		if message != "" {
			if _, err := tx.Exec(ctx, `
				INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
				VALUES ($1, $2, $3, $4, $5::timestamptz, $5::timestamptz + $6::interval)
				ON CONFLICT (bid_id) DO NOTHING`,
				id, conn.StreamerID, participantID, message, receivedAt, textRetention); err != nil {
				return fmt.Errorf("insert bid text: %w", err)
			}
		}
		if state != dto.RedemptionPending {
			return nil
		}
		if _, err := s.jobs.InsertTx(ctx, tx, DeliverArgs{InboxID: id}, nil); err != nil {
			return fmt.Errorf("insert deliver job: %w", err)
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("ingest: insert: %w", err)
	}
	if inserted {
		s.m.ingested.WithLabelValues(string(auction.SourceTwitch)).Inc()
	}
	return inserted, nil
}

// OpenCount counts the connection's inbox rows still UNFULFILLED at Twitch, for one reward
// or, with rewardID "", for all of them (implements integrations.Ingest).
func (s *Service) OpenCount(ctx context.Context, connectionID, rewardID string) (int, error) {
	var n int
	err := s.opts.Pool.QueryRow(ctx, `
		SELECT count(*) FROM inbox
		 WHERE connection_id = $1 AND redemption_status = 'unfulfilled' AND ($2 = '' OR reward_id = $2)`,
		connectionID, rewardID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("ingest: open count: %w", err)
	}
	return n, nil
}
