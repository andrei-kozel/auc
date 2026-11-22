package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/auction"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/integrations"
	"auc/backend/internal/jobs"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/twitch/eventsub"
)

// Job args carry ids only, never names or messages (ADR-0013 redaction).

// uniqueWhileQueued makes a job unique by args while it waits or runs, so retries, the
// recover sweep and concurrent triggers do not pile up copies. River requires the running
// state in the set; a trigger that arrives while a job runs is covered by the job looping
// until no work is left and by the periodic sweeps.
var uniqueWhileQueued = river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
	rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRetryable,
	rivertype.JobStateRunning, rivertype.JobStateScheduled,
}}

// DeliverArgs hands one inbox row to the streamer's live auction (m3-design §6.3).
type DeliverArgs struct {
	InboxID string `json:"inboxId"`
}

// Kind implements river.JobArgs.
func (DeliverArgs) Kind() string { return "inbox.deliver" }

// InsertOpts puts the job on the inbox queue, unique while queued.
func (DeliverArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueInbox, MaxAttempts: 25, UniqueOpts: uniqueWhileQueued}
}

// RecoverArgs delivers pending rows whose job was lost: discarded, or stuck as running in a
// process that died (River rescues those only after RescueStuckJobsAfter). It runs on the
// inbox queue because it delivers itself (it needs the engine).
type RecoverArgs struct{}

// Kind implements river.JobArgs.
func (RecoverArgs) Kind() string { return "inbox.recover" }

// InsertOpts puts the periodic job on the inbox queue, unique per period.
func (RecoverArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueInbox, UniqueOpts: river.UniqueOpts{ByPeriod: recoverEvery - time.Second}}
}

// CancelArgs removes the bids of a redemption canceled on Twitch from the live auction
// (m3-design §6.5).
type CancelArgs struct {
	InboxID string `json:"inboxId"`
}

// Kind implements river.JobArgs.
func (CancelArgs) Kind() string { return "inbox.cancel" }

// InsertOpts puts the job on the inbox queue (it needs the engine).
func (CancelArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueInbox, UniqueOpts: uniqueWhileQueued}
}

// CleanupArgs nulls raw provider payloads after 14 days (ADR-0013 §3).
type CleanupArgs struct{}

// Kind implements river.JobArgs.
func (CleanupArgs) Kind() string { return "inbox.cleanup" }

// InsertOpts makes the periodic job unique per period.
func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: 20 * time.Hour}}
}

// recoverPerRow bounds one inline delivery of inbox.recover (a variable for tests).
var recoverPerRow = 5 * time.Second

// Timing of the inbox jobs (m3-design §6.3).
const (
	recoverEvery   = 15 * time.Second
	recoverAfter   = 30 * time.Second // > the deliver Timeout: a pending row this old has lost its job, or waits for the engine
	recoverBatch   = 200
	recoverBudget  = 30 * time.Second // inline deliveries per run
	cleanupEvery   = 24 * time.Hour
	rawRetention   = 14 * 24 * time.Hour
	cleanupBatch   = 5_000
	snoozeBusy     = time.Second
	lookupAttempts = 3
)

// AddWorkers registers the inbox and redemptions workers. The inbox queue runs only where
// the engine exists (jobs.Deps.Inbox); the workers are registered everywhere.
func (s *Service) AddWorkers(w *river.Workers) {
	river.AddWorker(w, &deliverWorker{s: s})
	river.AddWorker(w, &recoverWorker{s: s})
	river.AddWorker(w, &cancelWorker{s: s})
	river.AddWorker(w, &cleanupWorker{s: s})
	river.AddWorker(w, &applyWorker{s: s})
	river.AddWorker(w, &sweepWorker{s: s})
}

// PeriodicJobs are inbox.recover (15 s), inbox.cleanup (24 h) and redemptions.sweep
// (1 min).
func (s *Service) PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(recoverEvery),
			func() (river.JobArgs, *river.InsertOpts) { return RecoverArgs{}, nil },
			&river.PeriodicJobOpts{ID: "inbox.recover", RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(cleanupEvery),
			func() (river.JobArgs, *river.InsertOpts) { return CleanupArgs{}, nil },
			&river.PeriodicJobOpts{ID: "inbox.cleanup", RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(sweepEvery),
			func() (river.JobArgs, *river.InsertOpts) { return SweepArgs{}, nil },
			&river.PeriodicJobOpts{ID: "redemptions.sweep", RunOnStart: true}),
	}
}

// transient reports whether a job should snooze and try again soon.
func transient(err error) bool {
	return errors.Is(err, engine.ErrUnavailable) || errors.Is(err, engine.ErrBusy) ||
		errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) || db.IsTransient(err)
}

type deliverWorker struct {
	river.WorkerDefaults[DeliverArgs]
	s *Service
}

// Timeout bounds one delivery attempt.
func (w *deliverWorker) Timeout(*river.Job[DeliverArgs]) time.Duration { return 30 * time.Second }

func (w *deliverWorker) Work(ctx context.Context, job *river.Job[DeliverArgs]) error {
	err := w.s.deliver(ctx, job.Args.InboxID)
	if err != nil && transient(err) {
		return river.JobSnooze(snoozeBusy)
	}
	return err
}

// inboxRow is what delivery reads.
type inboxRow struct {
	streamerID   string
	connectionID string
	createdAt    time.Time
	state        string
	in           auction.IncomingBid
}

func (s *Service) loadRow(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, inboxID string) (inboxRow, bool, error) {
	var r inboxRow
	var source string
	err := q.QueryRow(ctx, `
		SELECT i.streamer_id::text, coalesce(i.connection_id::text, ''), i.created_at, i.state,
		       i.source, i.external_id, i.participant_id::text, i.amount, i.original_amount,
		       coalesce(i.currency, ''), i.received_at, p.nickname, coalesce(t.message, '')
		  FROM inbox i
		  JOIN participants p ON p.id = i.participant_id
		  LEFT JOIN bid_texts t ON t.bid_id = i.id
		 WHERE i.id = $1`, inboxID).Scan(
		&r.streamerID, &r.connectionID, &r.createdAt, &r.state,
		&source, &r.in.ExternalID, &r.in.ParticipantID, &r.in.Amount, &r.in.OriginalAmount,
		&r.in.Currency, &r.in.ReceivedAt, &r.in.Nickname, &r.in.Message)
	if db.IsNoRows(err) {
		return r, false, nil
	}
	if err != nil {
		return r, false, fmt.Errorf("ingest: load inbox row: %w", err)
	}
	r.in.InboxID = inboxID
	r.in.Source = auction.Source(source)
	return r, true, nil
}

// deliver runs one inbox.deliver (m3-design §6.3).
func (s *Service) deliver(ctx context.Context, inboxID string) error {
	if s.engine == nil {
		return errors.New("ingest: no engine in this process")
	}
	row, ok, err := s.loadRow(ctx, s.opts.Pool, inboxID)
	if err != nil || !ok || row.state != dto.RedemptionPending {
		return err // gone (streamer deleted) or already delivered/dropped: done
	}
	res, err := s.engine.Deliver(ctx, row.streamerID, row.connectionID, row.in)
	var de *auction.Error
	if errors.As(err, &de) && (de.Code == auction.CodeInvalid || de.Code == auction.CodeConflict) {
		// A final rejection: retrying cannot change it, and a pending row would wait forever.
		// Refund it like the other drops (logged with ids only).
		s.log.ErrorContext(ctx, "ingest: the auction rejected an inbox row; refunded", "inbox_id", inboxID, "code", de.Code, "msg", de.Msg)
		return s.drop(ctx, row, dto.DropRejected)
	}
	if err != nil {
		return err
	}
	switch res.Outcome {
	case engine.DeliverDelivered:
		s.m.delivery.Observe(s.opts.Now().Sub(row.createdAt).Seconds())
		s.m.deliveries.WithLabelValues(string(res.Outcome)).Inc()
		return nil
	case engine.DeliverDuplicate:
		s.m.deliveries.WithLabelValues(string(res.Outcome)).Inc()
		return nil
	case engine.DeliverNoAuction:
		return s.drop(ctx, row, dto.DropNoAuction)
	case engine.DeliverLimit:
		return s.drop(ctx, row, dto.DropCap)
	}
	return fmt.Errorf("ingest: unknown delivery outcome %q", res.Outcome)
}

// drop marks a pending row dropped and refunds it (no holding, m3-design §11 decisions 7–9):
// status_wanted canceled when it is still unfulfilled, and a redemptions.apply in the same
// transaction.
func (s *Service) drop(ctx context.Context, row inboxRow, reason string) error {
	dropped := false
	err := pgx.BeginFunc(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		dropped = false // BeginFunc does not retry, but keep the result of this attempt only
		var wanted bool
		err := tx.QueryRow(ctx, `
			UPDATE inbox SET state = 'dropped', reason = $2,
			       status_wanted = CASE WHEN redemption_status = 'unfulfilled' THEN 'canceled' ELSE status_wanted END,
			       status_requested_at = CASE WHEN redemption_status = 'unfulfilled' THEN now() ELSE status_requested_at END
			 WHERE id = $1 AND state = 'pending'
			RETURNING status_wanted IS NOT NULL`, row.in.InboxID, reason).Scan(&wanted)
		if db.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("drop inbox row: %w", err)
		}
		dropped = true
		// A redemption already settled on Twitch has nothing to apply (M3 review nit).
		if wanted && row.connectionID != "" {
			if _, err := s.jobs.InsertTx(ctx, tx, ApplyArgs{ConnectionID: row.connectionID}, nil); err != nil {
				return fmt.Errorf("insert apply job: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if dropped {
		s.m.dropped.WithLabelValues(reason).Inc()
		outcome := map[string]string{dto.DropNoAuction: string(engine.DeliverNoAuction), dto.DropCap: string(engine.DeliverLimit)}[reason]
		if outcome == "" {
			outcome = reason
		}
		s.m.deliveries.WithLabelValues(outcome).Inc()
		s.changed(row.streamerID)
	}
	return nil
}

// changed tells the streamer's tabs that redemptions changed.
func (s *Service) changed(streamerID string) {
	if f := s.opts.OnRedemptions; f != nil {
		f(streamerID)
	}
}

type recoverWorker struct {
	river.WorkerDefaults[RecoverArgs]
	s *Service
}

func (w *recoverWorker) Work(ctx context.Context, _ *river.Job[RecoverArgs]) error {
	return w.s.recoverPending(ctx)
}

// recoverPending handles pending rows older than recoverAfter (QA-1). A row whose job was
// discarded gets a new one. A row whose job still exists — waiting for the engine, or stuck
// as running in a process that was killed, which keeps the job's uniqueness slot — is
// delivered here directly: a duplicate delivery is harmless (the engine consumes a row once,
// guarded in the commit), so every committed row reaches its auction within about
// recoverAfter + recoverEvery of a crash. It also updates the inbox lag gauge.
func (s *Service) recoverPending(ctx context.Context) error {
	var oldest *time.Time
	if err := s.opts.Pool.QueryRow(ctx, `SELECT min(created_at) FROM inbox WHERE state = 'pending'`).Scan(&oldest); err != nil {
		return fmt.Errorf("ingest: inbox lag: %w", err)
	}
	if oldest == nil {
		s.m.lag.Set(0)
	} else {
		s.m.lag.Set(max(0, s.opts.Now().Sub(*oldest).Seconds()))
	}
	rows, err := s.opts.Pool.Query(ctx, `
		SELECT id::text FROM inbox
		 WHERE state = 'pending' AND created_at < now() - $1::interval
		 ORDER BY created_at LIMIT $2`, fmt.Sprintf("%d milliseconds", recoverAfter.Milliseconds()), recoverBatch)
	if err != nil {
		return fmt.Errorf("ingest: recover: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("ingest: recover: %w", err)
	}
	if len(ids) == 0 {
		return nil
	}
	params := make([]river.InsertManyParams, len(ids))
	for i, id := range ids {
		params[i] = river.InsertManyParams{Args: DeliverArgs{InboxID: id}}
	}
	res, err := s.jobs.InsertMany(ctx, params)
	if err != nil {
		return fmt.Errorf("ingest: recover: insert: %w", err)
	}
	var requeued, inline, delivered int
	budget, cancel := context.WithTimeout(ctx, recoverBudget)
	defer cancel()
	for i, r := range res {
		if !r.UniqueSkippedAsDuplicate {
			requeued++
			continue
		}
		if s.engine == nil || budget.Err() != nil {
			continue
		}
		inline++
		// One slow auction must not use up the run's budget for everyone else's rows (M3
		// review L9): each row gets a slice of it; the next run tries again.
		one, cancelOne := context.WithTimeout(budget, recoverPerRow)
		err := s.deliver(one, ids[i])
		cancelOne()
		if err != nil {
			s.log.WarnContext(ctx, "ingest: recover: delivery failed; tried again next run", "inbox_id", ids[i], "err", err)
			continue
		}
		delivered++
	}
	if requeued+inline > 0 {
		s.log.WarnContext(ctx, "ingest: recovered pending inbox rows", "requeued", requeued, "tried", inline, "done", delivered)
	}
	return nil
}

type cleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	s *Service
}

func (w *cleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	n, err := w.s.cleanupRaw(ctx)
	if err != nil {
		return err
	}
	w.s.log.InfoContext(ctx, "inbox raw payloads removed", "count", n)
	return nil
}

// cleanupRaw nulls inbox.raw older than 14 days, in batches (ADR-0013 §3).
func (s *Service) cleanupRaw(ctx context.Context) (int64, error) {
	var total int64
	for {
		tag, err := s.opts.Pool.Exec(ctx, `
			UPDATE inbox SET raw = NULL
			 WHERE id IN (SELECT id FROM inbox WHERE raw IS NOT NULL AND created_at < $1 LIMIT $2)`,
			s.opts.Now().Add(-rawRetention), cleanupBatch)
		if err != nil {
			return total, fmt.Errorf("ingest: cleanup raw: %w", err)
		}
		total += tag.RowsAffected()
		if tag.RowsAffected() < cleanupBatch {
			return total, nil
		}
	}
}

// UpdateFromTwitch handles a redemption.update (m3-design §6.5). A known row gets the new
// status (StatusFromTwitch). An unknown one — the update overtook the add (Twitch does not
// order across subscription types; an add can fail once and be retried after a moderator
// acted) — is stored from the update's own fields, with its status, if the reward is ours:
// canceled → dropped (never counted), fulfilled → delivered as a bid and recorded as
// accepted (the points are spent). The later add is then a harmless duplicate.
func (s *Service) UpdateFromTwitch(ctx context.Context, conn integrations.Connection, ev eventsub.RedemptionEvent, raw []byte) (bool, error) {
	for range 2 {
		found, err := s.StatusFromTwitch(ctx, conn, ev)
		if err != nil || found {
			return found, err
		}
		owns, err := s.opts.Directory.OwnsReward(ctx, conn.ID, ev.Reward.ID)
		if err != nil || !owns {
			return false, err
		}
		inserted, err := s.insert(ctx, conn, ev, raw)
		if errors.Is(err, errIgnored) {
			return false, nil
		}
		if err != nil || inserted {
			if inserted {
				s.changed(conn.StreamerID)
			}
			return inserted, err
		}
		// The add won the race between our lookup and insert: update that row.
	}
	return false, nil
}

// StatusFromTwitch records a redemption.update (m3-design §6.5): the status at Twitch, a
// matching status_wanted cleared (a different one cannot be applied any more:
// settled_on_twitch). A cancel of a pending row drops it; of a row delivered to the live
// auction it schedules inbox.cancel, which takes the bid out. Ended auctions are not changed.
// changed is false for an unknown redemption.
func (s *Service) StatusFromTwitch(ctx context.Context, conn integrations.Connection, ev eventsub.RedemptionEvent) (bool, error) {
	var status string
	switch ev.Status {
	case eventsub.RedemptionFulfilled:
		status = dto.StatusFulfilled
	case eventsub.RedemptionCanceled:
		status = dto.StatusCanceled
	default:
		// unfulfilled or unknown: nothing to change, but report whether the row exists.
		var exists bool
		err := s.opts.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inbox WHERE streamer_id = $1 AND source = $2 AND external_id = $3)`,
			conn.StreamerID, string(auction.SourceTwitch), stripNUL(ev.ID)).Scan(&exists)
		if err != nil {
			return false, fmt.Errorf("ingest: status from twitch: %w", err)
		}
		return exists, nil
	}
	found, updated, dropped := false, false, false // counted once committed (M3 review nit)
	err := pgx.BeginFunc(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		var id, state, current, wanted string
		var live bool
		err := tx.QueryRow(ctx, `
			SELECT i.id::text, i.state, i.redemption_status, coalesce(i.status_wanted, ''),
			       EXISTS (SELECT 1 FROM auctions a WHERE a.id = i.auction_id AND a.status = 'live')
			  FROM inbox i
			 WHERE i.streamer_id = $1 AND i.source = $2 AND i.external_id = $3
			   FOR UPDATE OF i`,
			conn.StreamerID, string(auction.SourceTwitch), stripNUL(ev.ID)).Scan(&id, &state, &current, &wanted, &live)
		if db.IsNoRows(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load redemption: %w", err)
		}
		found = true
		if current == status && wanted == "" {
			return nil // our own change coming back, or a resend
		}
		// A different wanted status can no longer be applied (only UNFULFILLED changes).
		statusError := ""
		if wanted != "" && wanted != status {
			statusError = "settled_on_twitch"
		}
		drop := state == dto.RedemptionPending && status == dto.StatusCanceled
		if _, err := tx.Exec(ctx, `
			UPDATE inbox SET redemption_status = $2, status_wanted = NULL, status_updated_at = now(),
			       status_error = CASE WHEN $3 <> '' THEN $3 WHEN status_wanted IS NOT NULL THEN NULL ELSE status_error END,
			       state = CASE WHEN $4 THEN 'dropped' ELSE state END,
			       reason = CASE WHEN $4 THEN 'canceled' ELSE reason END
			 WHERE id = $1`, id, status, statusError, drop); err != nil {
			return fmt.Errorf("update redemption status: %w", err)
		}
		updated, dropped = true, drop
		// Canceled on Twitch (not by our own refund, which already took the bid out): the
		// refunded payment must not count in the live auction.
		if status == dto.StatusCanceled && wanted != dto.StatusCanceled && state == dto.RedemptionDelivered && live {
			if _, err := s.jobs.InsertTx(ctx, tx, CancelArgs{InboxID: id}, nil); err != nil {
				return fmt.Errorf("insert cancel job: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("ingest: status from twitch: %w", err)
	}
	if updated {
		s.m.updates.WithLabelValues(status, "twitch").Inc()
	}
	if dropped {
		s.m.dropped.WithLabelValues(dto.DropCanceled).Inc()
	}
	if found {
		s.changed(conn.StreamerID)
	}
	return found, nil
}

type cancelWorker struct {
	river.WorkerDefaults[CancelArgs]
	s *Service
}

func (w *cancelWorker) Work(ctx context.Context, job *river.Job[CancelArgs]) error {
	err := w.s.cancelBid(ctx, job.Args.InboxID)
	if err != nil && transient(err) {
		return river.JobSnooze(snoozeBusy)
	}
	return err
}

// cancelBid takes the bids of a redemption canceled on Twitch out of the live auction; parts
// that would make a lot negative stay and the row gets status_error still_counted.
func (s *Service) cancelBid(ctx context.Context, inboxID string) error {
	if s.engine == nil {
		return errors.New("ingest: no engine in this process")
	}
	var streamerID, connectionID string
	var live bool
	err := s.opts.Pool.QueryRow(ctx, `
		SELECT i.streamer_id::text, coalesce(i.connection_id::text, ''), coalesce(a.status = 'live', false)
		  FROM inbox i LEFT JOIN auctions a ON a.id = i.auction_id
		 WHERE i.id = $1 AND i.state = 'delivered'`, inboxID).Scan(&streamerID, &connectionID, &live)
	if db.IsNoRows(err) || (err == nil && !live) {
		return nil // not delivered, or the auction has ended: ended auctions are not changed
	}
	if err != nil {
		return fmt.Errorf("ingest: cancel: load: %w", err)
	}
	_, err = s.engine.SubmitIntegration(ctx, streamerID, connectionID, auction.CanceledOnTwitchCommand(inboxID))
	var de *auction.Error
	switch {
	case errors.Is(err, engine.ErrStillCounted):
		// The removable parts are out; the rest stays (a negative manual correction).
		if _, err := s.opts.Pool.Exec(ctx, `UPDATE inbox SET status_error = 'still_counted' WHERE id = $1`, inboxID); err != nil {
			return fmt.Errorf("ingest: cancel: mark still counted: %w", err)
		}
		s.changed(streamerID)
	case errors.As(err, &de) && de.Code == auction.CodeEnded:
		// Ended meanwhile: ended auctions are not changed.
	case err != nil:
		return err
	}
	return nil
}
