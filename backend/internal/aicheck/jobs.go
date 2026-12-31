package aicheck

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"auc/backend/internal/auction"
	"auc/backend/internal/jobs"
	"auc/backend/internal/platform/db"
)

const (
	// checkDeadline is how long a viewer's bid waits for a result (m6-design §3 step 7).
	checkDeadline = 20 * time.Second
	// checkTimeout leaves time to hand the result in after the deadline.
	checkTimeout = checkDeadline + 15*time.Second
	// The sweep ends checks whose job was lost.
	sweepEvery = 30 * time.Second
	sweepAfter = checkTimeout + 10*time.Second
	sweepLimit = 200

	cleanupEvery = 24 * time.Hour
	keepChecks   = "90 days"   // ai_checks: what a check cost
	keepUsage    = "14 months" // ai_usage and ai_spend
)

// CheckArgs is ai.check: run one AI check and hand its result to the auction.
type CheckArgs struct {
	InboxID string `json:"inboxId"`
	Run     int64  `json:"run"`
}

// Kind implements river.JobArgs.
func (CheckArgs) Kind() string { return "ai.check" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CheckArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueEnrich, MaxAttempts: 3}
}

// SweepArgs is ai.sweep: end checks without a result whose time is long over.
type SweepArgs struct{}

// Kind implements river.JobArgs.
func (SweepArgs) Kind() string { return "ai.sweep" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueEnrich, MaxAttempts: 1, UniqueOpts: river.UniqueOpts{ByPeriod: sweepEvery - time.Second}}
}

// CleanupArgs is ai.cleanup: delete expired cache entries and old usage.
type CleanupArgs struct{}

// Kind implements river.JobArgs.
func (CleanupArgs) Kind() string { return "ai.cleanup" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: cleanupEvery - time.Hour}}
}

// PeriodicJobs returns the schedules of the sweep and the clean-up.
func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(sweepEvery),
			func() (river.JobArgs, *river.InsertOpts) { return SweepArgs{}, nil },
			&river.PeriodicJobOpts{ID: "ai.sweep", RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(cleanupEvery),
			func() (river.JobArgs, *river.InsertOpts) { return CleanupArgs{}, nil },
			&river.PeriodicJobOpts{ID: "ai.cleanup", RunOnStart: true}),
	}
}

// AddWorkers registers the ai.* workers.
func (s *Service) AddWorkers(w *river.Workers) {
	river.AddWorker(w, &checkWorker{s: s})
	river.AddWorker(w, &sweepWorker{s: s})
	river.AddWorker(w, &cleanupWorker{s: s})
}

type checkWorker struct {
	river.WorkerDefaults[CheckArgs]
	s *Service
}

func (w *checkWorker) Timeout(*river.Job[CheckArgs]) time.Duration { return checkTimeout }

func (w *checkWorker) Work(ctx context.Context, job *river.Job[CheckArgs]) error {
	return w.s.check(ctx, job.Args)
}

type sweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	s *Service
}

func (w *sweepWorker) Work(ctx context.Context, _ *river.Job[SweepArgs]) error { return w.s.sweep(ctx) }

type cleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	s *Service
}

func (w *cleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	return w.s.cleanup(ctx)
}

var errNoEngine = errors.New("aicheck: no engine in this process")

// check runs one ai.check. It can run again after a crash or a database error: answers of the
// model are cached, and the auction takes one result per run.
func (s *Service) check(ctx context.Context, args CheckArgs) error {
	if s.engine == nil {
		return errNoEngine
	}
	c := checkRow{inboxID: args.InboxID, run: args.Run}
	err := s.opts.Pool.QueryRow(ctx, `
		SELECT c.auction_id::text, c.streamer_id::text, c.item_id, c.created_at, a.type, coalesce(t.message, ''),
		       EXISTS (SELECT 1 FROM ai_checks o WHERE o.inbox_id = c.inbox_id AND o.run < c.run)
		  FROM ai_checks c JOIN auctions a ON a.id = c.auction_id
		  LEFT JOIN bid_texts t ON t.bid_id = c.inbox_id
		 WHERE c.inbox_id = $1 AND c.run = $2 AND c.state = 'checking'`, c.inboxID, c.run).
		Scan(&c.auctionID, &c.streamerID, &c.itemID, &c.createdAt, &c.auctionType, &c.message, &c.again)
	if db.IsNoRows(err) {
		return nil // finished, or the auction or bid is gone
	}
	if err != nil {
		return fmt.Errorf("aicheck: load a check: %w", err)
	}
	res := found{BidCheck: unavailable(auction.ReasonTimeout)}
	if left := checkDeadline - s.opts.Now().Sub(c.createdAt); left > 0 {
		cctx, cancel := context.WithTimeout(ctx, left)
		res, err = s.result(cctx, c)
		cancel()
		if err != nil {
			return err
		}
	}
	return s.finish(ctx, c, res)
}

// finish hands a result to the auction and closes the check.
func (s *Service) finish(ctx context.Context, c checkRow, res found) error {
	applied, err := s.engine.ApplyCheck(ctx, c.auctionID, c.inboxID, c.run, res.BidCheck, res.guess)
	if auction.CodeOf(err) == auction.CodeInvalid {
		// Ours to fix, and trying again would not help: the bid must not wait for it.
		s.log.ErrorContext(ctx, "aicheck: the auction refused a result", "inbox_id", c.inboxID, "err", err)
		res = found{BidCheck: unavailable(auction.ReasonProvider)}
		applied, err = s.engine.ApplyCheck(ctx, c.auctionID, c.inboxID, c.run, res.BidCheck, res.guess)
	}
	if err != nil {
		return fmt.Errorf("aicheck: hand in a result: %w", err)
	}
	state, result := string(res.State), string(res.Route)
	switch {
	case !applied:
		state, result = "dropped", "dropped"
	case res.State == auction.CheckUnavailable:
		result = string(res.Reason)
	}
	if _, err := s.opts.Pool.Exec(ctx, `UPDATE ai_checks SET state = $3, reason = $4, finished_at = now()
		WHERE inbox_id = $1 AND run = $2 AND state = 'checking'`, c.inboxID, c.run, state, string(res.Reason)); err != nil {
		return fmt.Errorf("aicheck: close a check: %w", err)
	}
	s.checks.WithLabelValues(result).Inc()
	s.took.Observe(s.opts.Now().Sub(c.createdAt).Seconds())
	return nil
}

// sweep ends checks that got no result: their job was lost or failed for good. A blocked
// streamer's auction takes nothing; its checks end after the unblock.
func (s *Service) sweep(ctx context.Context) error {
	if s.engine == nil {
		return errNoEngine
	}
	rows, err := s.opts.Pool.Query(ctx, `
		SELECT c.inbox_id::text, c.run, c.auction_id::text, c.streamer_id::text, c.created_at
		  FROM ai_checks c JOIN users u ON u.id = c.streamer_id AND u.blocked_at IS NULL
		 WHERE c.state = 'checking' AND c.created_at < $1 ORDER BY c.created_at LIMIT $2`, s.opts.Now().Add(-sweepAfter), sweepLimit)
	if err != nil {
		return fmt.Errorf("aicheck: sweep: %w", err)
	}
	lost, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (c checkRow, err error) {
		err = row.Scan(&c.inboxID, &c.run, &c.auctionID, &c.streamerID, &c.createdAt)
		return c, err
	})
	if err != nil {
		return fmt.Errorf("aicheck: sweep: %w", err)
	}
	var errs []error
	for _, c := range lost {
		if err := s.finish(ctx, c, found{BidCheck: unavailable(auction.ReasonTimeout)}); err != nil {
			errs = append(errs, err)
		}
	}
	if len(lost) > 0 {
		s.log.WarnContext(ctx, "aicheck: checks without a result ended", "count", len(lost)-len(errs), "failed", len(errs))
	}
	return errors.Join(errs...)
}

func (s *Service) cleanup(ctx context.Context) error {
	for _, q := range []string{
		`DELETE FROM ai_identify_cache WHERE expires_at < now()`,
		`DELETE FROM ai_score_cache WHERE expires_at < now()`,
		`DELETE FROM ai_checks WHERE state <> 'checking' AND created_at < now() - interval '` + keepChecks + `'`,
		`DELETE FROM ai_usage WHERE period_start < now() - interval '` + keepUsage + `'`,
		`DELETE FROM ai_spend WHERE day < now() - interval '` + keepUsage + `'`,
	} {
		if _, err := s.opts.Pool.Exec(ctx, q); err != nil {
			return fmt.Errorf("aicheck: clean up: %w", err)
		}
	}
	return nil
}
