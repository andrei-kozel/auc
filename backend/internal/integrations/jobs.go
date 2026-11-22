package integrations

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/twitch"
)

// QueueTwitch is the River queue of the twitch.* jobs (MaxWorkers 4, m3-design §6.3).
const QueueTwitch = "twitch"

// uniqueWhileQueued dedupes identical args among jobs not yet finished. (River requires
// running in the set; jobs loop until no work is left, and SetOpen changes carry their own
// sequence number, so nothing is lost.)
var uniqueWhileQueued = river.UniqueOpts{ByArgs: true, ByState: []rivertype.JobState{
	rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
	rivertype.JobStateRetryable, rivertype.JobStateScheduled,
}}

// SetupArgs (twitch.setup): ensure subscriptions, sync rewards, apply the binding, then set
// the status (m3-design §5.2). Backfill also fetches UNFULFILLED redemptions of our rewards
// after a resubscribe (§5.3).
type SetupArgs struct {
	ConnectionID string `json:"connectionId"`
	Backfill     bool   `json:"backfill,omitempty"`
}

// Kind implements river.JobArgs.
func (SetupArgs) Kind() string { return "twitch.setup" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SetupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueTwitch, MaxAttempts: 25, UniqueOpts: uniqueWhileQueued}
}

// ApplyArgs (twitch.rewards.apply): bring the rewards on Twitch to the stored set and
// binding flags (m3-design §5.4, §5.5). Seq distinguishes changes (unix ns of the change).
type ApplyArgs struct {
	ConnectionID string `json:"connectionId"`
	Seq          int64  `json:"seq"`
	// Full re-reads every reward from Twitch (reconcile) instead of applying flags only.
	Full bool `json:"full,omitempty"`
}

// Kind implements river.JobArgs.
func (ApplyArgs) Kind() string { return "twitch.rewards.apply" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ApplyArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueTwitch, MaxAttempts: 25, UniqueOpts: uniqueWhileQueued}
}

// ValidateArgs (twitch.validate, hourly): validate the app token and every user token.
type ValidateArgs struct{}

// Kind implements river.JobArgs.
func (ValidateArgs) Kind() string { return "twitch.validate" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ValidateArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueTwitch, UniqueOpts: river.UniqueOpts{ByPeriod: 50 * time.Minute}}
}

// AppSetupArgs (twitch.app_setup, on start and hourly): the app-wide
// user.authorization.revoke subscription.
type AppSetupArgs struct{}

// Kind implements river.JobArgs.
func (AppSetupArgs) Kind() string { return "twitch.app_setup" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (AppSetupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueTwitch, UniqueOpts: uniqueWhileQueued}
}

// ReconcileArgs (twitch.reconcile, 10 min): subscriptions, stuck connections, rewards.
type ReconcileArgs struct{}

// Kind implements river.JobArgs.
func (ReconcileArgs) Kind() string { return "twitch.reconcile" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReconcileArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueTwitch, UniqueOpts: river.UniqueOpts{ByPeriod: 8 * time.Minute}}
}

// CleanupArgs (twitch.cleanup): EventSub subscriptions left after a disconnect. Ids only.
type CleanupArgs struct {
	SubscriptionIDs []string `json:"subscriptionIds"`
}

// Kind implements river.JobArgs.
func (CleanupArgs) Kind() string { return "twitch.cleanup" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueTwitch, MaxAttempts: 25}
}

// AddWorkers registers the twitch.* workers.
func (s *Service) AddWorkers(w *river.Workers) {
	river.AddWorker(w, river.WorkFunc(func(ctx context.Context, j *river.Job[SetupArgs]) error {
		return s.jobResult(ctx, s.setup(ctx, j.Args.ConnectionID, j.Args.Backfill, j.CreatedAt))
	}))
	river.AddWorker(w, river.WorkFunc(func(ctx context.Context, j *river.Job[ApplyArgs]) error {
		return s.jobResult(ctx, s.ApplyRewards(ctx, j.Args.ConnectionID, j.Args.Full))
	}))
	river.AddWorker(w, river.WorkFunc(func(ctx context.Context, _ *river.Job[ValidateArgs]) error {
		return s.ValidateAll(ctx)
	}))
	river.AddWorker(w, river.WorkFunc(func(ctx context.Context, j *river.Job[AppSetupArgs]) error {
		return s.jobResult(ctx, s.appSetup(ctx, j.CreatedAt))
	}))
	river.AddWorker(w, river.WorkFunc(func(ctx context.Context, _ *river.Job[ReconcileArgs]) error {
		return s.Reconcile(ctx)
	}))
	river.AddWorker(w, river.WorkFunc(func(ctx context.Context, j *river.Job[CleanupArgs]) error {
		return s.jobResult(ctx, s.cleanup(ctx, j.Args.SubscriptionIDs))
	}))
}

// PeriodicJobs are twitch.app_setup (on start, hourly), twitch.validate (hourly) and
// twitch.reconcile (10 min).
func (s *Service) PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return AppSetupArgs{}, nil },
			&river.PeriodicJobOpts{ID: "twitch.app_setup", RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return ValidateArgs{}, nil },
			&river.PeriodicJobOpts{ID: "twitch.validate", RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(10*time.Minute),
			func() (river.JobArgs, *river.InsertOpts) { return ReconcileArgs{}, nil },
			&river.PeriodicJobOpts{ID: "twitch.reconcile"}),
	}
}

// errSnooze asks the worker to run the job again after the given delay without counting a
// failure.
type errSnooze struct{ after time.Duration }

func (e errSnooze) Error() string { return fmt.Sprintf("snooze %s", e.after) }

// jobResult maps errors to River outcomes: rate limits and snoozes wait, a revoked
// authorization ends the job (the connection is needs_reauth), not configured ends it.
func (s *Service) jobResult(ctx context.Context, err error) error {
	var sn errSnooze
	var rl *twitch.RateLimited
	switch {
	case err == nil, errors.Is(err, errNoConnection), errors.Is(err, twitch.ErrNeedsReauth), errors.Is(err, errNotConfigured):
		return nil
	case errors.As(err, &sn):
		return river.JobSnooze(sn.after)
	case errors.As(err, &rl):
		return river.JobSnooze(max(time.Second, rl.Reset.Sub(s.now())))
	default:
		if ctx.Err() == nil {
			s.opts.Logger.WarnContext(ctx, "twitch job failed", "err", err)
		}
		return err
	}
}

var errNotConfigured = errors.New("integrations: Twitch is not configured")

// enqueue inserts a job, in tx when given.
func (s *Service) enqueue(ctx context.Context, tx pgx.Tx, args river.JobArgs) error {
	if s.jobs == nil {
		return errors.New("integrations: no job client")
	}
	var err error
	if tx != nil {
		_, err = s.jobs.InsertTx(ctx, tx, args, nil)
	} else {
		_, err = s.jobs.Insert(ctx, args, nil)
	}
	return err
}

func (s *Service) enqueueApply(ctx context.Context, tx pgx.Tx, connID string) error {
	return s.enqueue(ctx, tx, ApplyArgs{ConnectionID: connID, Seq: s.now().UnixNano()})
}

func (s *Service) enqueueApplyFull(ctx context.Context, connID string) error {
	return s.enqueue(ctx, nil, ApplyArgs{ConnectionID: connID, Full: true})
}

func (s *Service) enqueueSetup(ctx context.Context, tx pgx.Tx, connID string, backfill bool) error {
	return s.enqueue(ctx, tx, SetupArgs{ConnectionID: connID, Backfill: backfill})
}

// enqueueSetupNow enqueues twitch.setup to run now: when an identical job already waits
// (e.g. in retry backoff after a Twitch outage), that job is made available at once instead
// of the insert being dropped as a duplicate (QA-3). A running job is left alone.
func (s *Service) enqueueSetupNow(ctx context.Context, tx pgx.Tx, connID string, backfill bool) error {
	if s.jobs == nil {
		return errors.New("integrations: no job client")
	}
	args := SetupArgs{ConnectionID: connID, Backfill: backfill}
	var res *rivertype.JobInsertResult
	var err error
	if tx != nil {
		res, err = s.jobs.InsertTx(ctx, tx, args, nil)
	} else {
		res, err = s.jobs.Insert(ctx, args, nil)
	}
	if err != nil || !res.UniqueSkippedAsDuplicate || res.Job == nil || res.Job.State == rivertype.JobStateRunning {
		return err
	}
	if tx != nil {
		_, err = s.jobs.JobRetryTx(ctx, tx, res.Job.ID)
	} else {
		_, err = s.jobs.JobRetry(ctx, res.Job.ID)
	}
	return err
}
