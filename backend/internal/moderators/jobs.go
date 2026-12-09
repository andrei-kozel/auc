package moderators

import (
	"context"
	"log/slog"
	"time"

	"github.com/riverqueue/river"
)

// CleanupArgs (moderators.cleanup, daily): delete invites that ended long ago and pending
// Twitch imports past their expiry (m4-design §2). Idempotent; runs on the default queue.
type CleanupArgs struct{}

// Kind implements river.JobArgs.
func (CleanupArgs) Kind() string { return "moderators.cleanup" }

// InsertOpts makes the job unique per period, so restarts (the periodic job runs on start)
// do not queue duplicates.
func (CleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: 20 * time.Hour}}
}

type cleanupWorker struct {
	river.WorkerDefaults[CleanupArgs]
	store  *Store
	logger *slog.Logger
}

func (w *cleanupWorker) Work(ctx context.Context, _ *river.Job[CleanupArgs]) error {
	invites, pending, err := w.store.Cleanup(ctx)
	if err != nil {
		return err
	}
	w.logger.InfoContext(ctx, "moderator cleanup", "invites", invites, "pending", pending)
	return nil
}

// AddWorkers registers the moderators.* workers.
func AddWorkers(w *river.Workers, s *Store, logger *slog.Logger) {
	river.AddWorker(w, &cleanupWorker{store: s, logger: logger})
}

// PeriodicJobs is moderators.cleanup, every 24 hours and on start.
func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(24*time.Hour),
			func() (river.JobArgs, *river.InsertOpts) { return CleanupArgs{}, nil },
			&river.PeriodicJobOpts{ID: "moderators.cleanup", RunOnStart: true}),
	}
}
