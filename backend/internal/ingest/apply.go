package ingest

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/jobs"
	"auc/backend/internal/twitch"
)

// ApplyArgs applies the wanted redemption statuses of one connection at Twitch
// (m3-design §6.6).
type ApplyArgs struct {
	ConnectionID string `json:"connectionId"`
}

// Kind implements river.JobArgs.
func (ApplyArgs) Kind() string { return "redemptions.apply" }

// InsertOpts puts the job on the twitch queue, one per connection at a time.
func (ApplyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueTwitch, MaxAttempts: 25, UniqueOpts: uniqueWhileQueued}
}

// SweepArgs enqueues redemptions.apply for every connection with wanted statuses: it catches
// a trigger that came while the connection's job was finishing (its uniqueness skipped the
// new one).
type SweepArgs struct{}

// Kind implements river.JobArgs.
func (SweepArgs) Kind() string { return "redemptions.sweep" }

// InsertOpts makes the periodic job unique per period.
func (SweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: 30 * time.Second}}
}

const (
	sweepEvery   = time.Minute
	applyBatch   = 50  // ids per Update Redemption Status call (Twitch's limit)
	applyRead    = 500 // rows read per round
	snoozeTwitch = 5 * time.Second
)

// Status errors on inbox rows (shown on the redemptions page).
const (
	errSettledOnTwitch = "settled_on_twitch"
	errRewardDeleted   = "reward_deleted"
	errNotManageable   = "not_manageable"
	errNeedsReauth     = "needs_reauth"
	errRejected        = "rejected_by_twitch"
	errNotOnTwitch     = "not_found_on_twitch"
	errUnchanged       = "unchanged_on_twitch"
)

type applyWorker struct {
	river.WorkerDefaults[ApplyArgs]
	s *Service
}

// Timeout bounds one run: 9,999 refunds are about 200 calls.
func (w *applyWorker) Timeout(*river.Job[ApplyArgs]) time.Duration { return 10 * time.Minute }

func (w *applyWorker) Work(ctx context.Context, job *river.Job[ApplyArgs]) error {
	err := w.s.apply(ctx, job.Args.ConnectionID)
	var rl *twitch.RateLimited
	switch {
	case errors.As(err, &rl):
		return river.JobSnooze(max(time.Second, time.Until(rl.Reset)))
	case errors.Is(err, twitch.ErrUnavailable) || (err != nil && transient(err)):
		return river.JobSnooze(snoozeTwitch)
	}
	return err
}

// wantedRow is one row waiting for a status change at Twitch.
type wantedRow struct {
	id, externalID, rewardID, wanted string
}

// apply runs rounds until no wanted row of the connection is left (m3-design §6.6).
func (s *Service) apply(ctx context.Context, connectionID string) error {
	if s.opts.Twitch == nil {
		return errors.New("ingest: no Twitch client")
	}
	var streamerID string
	err := s.opts.Pool.QueryRow(ctx, `SELECT streamer_id::text FROM integration_connections WHERE id = $1`, connectionID).Scan(&streamerID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // disconnected: its rows have connection_id NULL (see markOrphans)
	}
	if err != nil {
		return fmt.Errorf("ingest: apply: load connection: %w", err)
	}
	// Ids tried in this run that Twitch left as they were: not retried in the same run.
	tried := map[string]bool{}
	for {
		rows, err := s.opts.Pool.Query(ctx, `
			SELECT id::text, external_id, coalesce(reward_id, ''), status_wanted FROM inbox
			 WHERE connection_id = $1 AND status_wanted IS NOT NULL
			 ORDER BY reward_id, status_wanted, received_at LIMIT $2`, connectionID, applyRead)
		if err != nil {
			return fmt.Errorf("ingest: apply: read: %w", err)
		}
		batch, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (wantedRow, error) {
			var w wantedRow
			err := r.Scan(&w.id, &w.externalID, &w.rewardID, &w.wanted)
			return w, err
		})
		if err != nil {
			return fmt.Errorf("ingest: apply: read: %w", err)
		}
		var todo []wantedRow
		for _, r := range batch {
			if !tried[r.id] {
				todo = append(todo, r)
			}
		}
		if len(todo) == 0 {
			return nil
		}
		for len(todo) > 0 {
			n := 1
			for n < len(todo) && n < applyBatch && todo[n].rewardID == todo[0].rewardID && todo[n].wanted == todo[0].wanted {
				n++
			}
			chunk := todo[:n]
			todo = todo[n:]
			for _, r := range chunk {
				tried[r.id] = true
			}
			stop, err := s.applyChunk(ctx, connectionID, chunk)
			s.changed(streamerID) // a round's results are visible at once
			if err != nil || stop {
				return err
			}
		}
	}
}

// applyChunk changes one reward's ≤ 50 redemptions to one status. stop ends the run
// (needs_reauth: rows keep status_wanted until the streamer reconnects).
func (s *Service) applyChunk(ctx context.Context, connectionID string, chunk []wantedRow) (stop bool, err error) {
	wanted, rewardID := chunk[0].wanted, chunk[0].rewardID
	ext := make([]string, len(chunk))
	byExt := make(map[string]wantedRow, len(chunk))
	for i, r := range chunk {
		ext[i] = r.externalID
		byExt[r.externalID] = r
	}
	if rewardID == "" {
		return false, s.settle(ctx, chunk, func(wantedRow) (string, string) { return "", errNotOnTwitch })
	}
	changed, err := s.opts.Twitch.UpdateRedemptionStatus(ctx, connectionID, rewardID, ext, wanted)
	var rejected *twitch.Rejected
	switch {
	case errors.Is(err, twitch.ErrNotFound):
		// Ambiguous: the reward is gone, or none of the ids exist (D: Twitch answers 404 to
		// both). Re-read the ids; only a reward we no longer know on Twitch counts as deleted.
		return s.applyNotFound(ctx, connectionID, chunk)
	case errors.Is(err, twitch.ErrNotManageable):
		return false, s.settle(ctx, chunk, func(wantedRow) (string, string) { return "", errNotManageable })
	case errors.Is(err, twitch.ErrNeedsReauth):
		if _, err := s.opts.Pool.Exec(ctx, `UPDATE inbox SET status_error = $2 WHERE connection_id = $1 AND status_wanted IS NOT NULL`,
			connectionID, errNeedsReauth); err != nil {
			return true, fmt.Errorf("ingest: apply: mark needs_reauth: %w", err)
		}
		s.m.updates.WithLabelValues(wanted, "needs_reauth").Inc()
		return true, nil
	case errors.As(err, &rejected):
		s.log.WarnContext(ctx, "ingest: Twitch rejected a redemption update", "connection_id", connectionID, "status", rejected.Status, "message", rejected.Message)
		return false, s.settle(ctx, chunk, func(wantedRow) (string, string) { return "", errRejected })
	case err != nil:
		return true, err // unavailable, rate limited, context: the worker snoozes
	}
	var omitted []string
	for _, e := range ext {
		if _, ok := changed[e]; !ok {
			omitted = append(omitted, e)
		}
	}
	// Ids Twitch did not change were settled elsewhere (or are unknown): learn their status.
	actual := map[string]string{}
	if len(omitted) > 0 {
		actual, err = s.opts.Twitch.GetRedemptions(ctx, connectionID, rewardID, omitted)
		if err != nil && !errors.Is(err, twitch.ErrNotFound) {
			return true, err
		}
	}
	return false, s.settle(ctx, chunk, func(r wantedRow) (string, string) {
		if st, ok := changed[r.externalID]; ok {
			return st, ""
		}
		st, ok := actual[r.externalID]
		switch {
		case !ok:
			return "", errNotOnTwitch
		case st == dto.StatusUnfulfilled:
			return "", errUnchanged // still open: the streamer may try again
		case st != r.wanted:
			return st, errSettledOnTwitch
		}
		return st, ""
	})
}

// applyNotFound resolves a 404 from Update Redemption Status. If the ids can be read, the
// reward exists: each id gets its real status (absent ones are unknown to Twitch). If they
// cannot (404 again), the reward is deleted when our twitch_rewards row says so (deleted on
// Twitch, or no longer ours) — Twitch fulfils a deleted reward's open redemptions; otherwise
// the ids are unknown to Twitch.
func (s *Service) applyNotFound(ctx context.Context, connectionID string, chunk []wantedRow) (bool, error) {
	rewardID := chunk[0].rewardID
	ext := make([]string, len(chunk))
	for i, r := range chunk {
		ext[i] = r.externalID
	}
	actual, err := s.opts.Twitch.GetRedemptions(ctx, connectionID, rewardID, ext)
	switch {
	case err == nil:
		return false, s.settle(ctx, chunk, func(r wantedRow) (string, string) {
			st, ok := actual[r.externalID]
			switch {
			case !ok:
				return "", errNotOnTwitch
			case st == dto.StatusUnfulfilled:
				return "", errUnchanged
			case st != r.wanted:
				return st, errSettledOnTwitch
			}
			return st, ""
		})
	case !errors.Is(err, twitch.ErrNotFound):
		return true, err
	}
	var present bool
	if err := s.opts.Pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM twitch_rewards
		                WHERE connection_id = $1 AND twitch_reward_id = $2 AND state <> 'missing')`,
		connectionID, rewardID).Scan(&present); err != nil {
		return true, fmt.Errorf("ingest: apply: check reward: %w", err)
	}
	if present {
		return false, s.settle(ctx, chunk, func(wantedRow) (string, string) { return "", errNotOnTwitch })
	}
	return false, s.settle(ctx, chunk, func(wantedRow) (string, string) { return dto.StatusFulfilled, errRewardDeleted })
}

// settle writes the outcome of a chunk: status (empty = unchanged) and status_error (empty =
// none) per row; status_wanted is cleared. A row whose wanted status changed meanwhile is
// left for the next round.
func (s *Service) settle(ctx context.Context, chunk []wantedRow, outcome func(wantedRow) (status, statusError string)) error {
	ids := make([]string, len(chunk))
	wanted := make([]string, len(chunk))
	statuses := make([]string, len(chunk))
	errs := make([]string, len(chunk))
	for i, r := range chunk {
		ids[i], wanted[i] = r.id, r.wanted
		statuses[i], errs[i] = outcome(r)
		result := "ok"
		if errs[i] != "" {
			result = errs[i]
		}
		s.m.updates.WithLabelValues(r.wanted, result).Inc()
	}
	_, err := s.opts.Pool.Exec(ctx, `
		UPDATE inbox SET
		       redemption_status = CASE WHEN c.status <> '' THEN c.status ELSE inbox.redemption_status END,
		       status_error = NULLIF(c.err, ''),
		       status_wanted = NULL,
		       status_updated_at = now()
		  FROM unnest($1::uuid[], $2::text[], $3::text[], $4::text[]) AS c(id, wanted, status, err)
		 WHERE inbox.id = c.id AND inbox.status_wanted = c.wanted`, ids, wanted, statuses, errs)
	if err != nil {
		return fmt.Errorf("ingest: apply: write: %w", err)
	}
	return nil
}

type sweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	s *Service
}

func (w *sweepWorker) Work(ctx context.Context, _ *river.Job[SweepArgs]) error {
	return w.s.sweep(ctx, "")
}

// sweep enqueues redemptions.apply for every connection (of one streamer, or of all with
// streamerID "") that has wanted statuses, and ends the wanted statuses of rows whose
// connection is gone (they can no longer be applied: needs_reauth, m3-design §5.7).
func (s *Service) sweep(ctx context.Context, streamerID string) error {
	rows, err := s.opts.Pool.Query(ctx, `
		SELECT DISTINCT connection_id::text FROM inbox
		 WHERE status_wanted IS NOT NULL AND connection_id IS NOT NULL AND ($1 = '' OR streamer_id::text = $1)`, streamerID)
	if err != nil {
		return fmt.Errorf("ingest: sweep: %w", err)
	}
	conns, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("ingest: sweep: %w", err)
	}
	if len(conns) > 0 {
		params := make([]river.InsertManyParams, len(conns))
		for i, c := range conns {
			params[i] = river.InsertManyParams{Args: ApplyArgs{ConnectionID: c}}
		}
		if _, err := s.jobs.InsertMany(ctx, params); err != nil {
			return fmt.Errorf("ingest: sweep: insert: %w", err)
		}
	}
	tag, err := s.opts.Pool.Exec(ctx, `
		UPDATE inbox SET status_wanted = NULL, status_error = $2, status_updated_at = now()
		 WHERE status_wanted IS NOT NULL AND connection_id IS NULL AND ($1 = '' OR streamer_id::text = $1)`, streamerID, errNeedsReauth)
	if err != nil {
		return fmt.Errorf("ingest: sweep: orphans: %w", err)
	}
	if tag.RowsAffected() > 0 && streamerID != "" {
		s.changed(streamerID)
	}
	return nil
}

// RedemptionsWanted is engine.Options.OnRedemptions: a commit asked for redemption
// statuses. It never blocks; Run enqueues the apply jobs and tells the streamer's tabs.
func (s *Service) RedemptionsWanted(streamerID string) {
	s.notifyMu.Lock()
	s.notify[streamerID] = struct{}{}
	s.notifyMu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run handles RedemptionsWanted until ctx is done.
func (s *Service) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		}
		s.notifyMu.Lock()
		streamers := s.notify
		s.notify = map[string]struct{}{}
		s.notifyMu.Unlock()
		for id := range streamers {
			c, cancel := context.WithTimeout(ctx, 10*time.Second)
			if err := s.sweep(c, id); err != nil {
				// The periodic sweep catches up within a minute.
				s.log.WarnContext(c, "ingest: enqueue redemption updates failed", "err", err)
			}
			cancel()
			s.changed(id)
		}
	}
}
