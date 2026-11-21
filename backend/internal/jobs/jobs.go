// Package jobs runs background work on River, a PostgreSQL-backed job queue, in the worker
// role (ADR-0001). Every job must be idempotent: a job cancelled during a deploy is retried
// elsewhere (ADR-0010).
package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"auc/backend/internal/auth"
	"auc/backend/internal/wheel"
)

// SessionCleanupArgs deletes expired sessions (retention, ADR-0013 §3).
type SessionCleanupArgs struct{}

// Kind implements river.JobArgs.
func (SessionCleanupArgs) Kind() string { return "auth.session_cleanup" }

// InsertOpts makes the job unique per period, so restarts and leader changes (the periodic
// job runs on start) do not queue duplicates (M0 L14, M1 review L8).
func (SessionCleanupArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: 5 * time.Hour}}
}

type sessionCleanupWorker struct {
	river.WorkerDefaults[SessionCleanupArgs]
	store  *auth.Store
	logger *slog.Logger
}

func (w *sessionCleanupWorker) Work(ctx context.Context, _ *river.Job[SessionCleanupArgs]) error {
	n, err := w.store.DeleteExpiredSessions(ctx)
	if err != nil {
		return err
	}
	w.logger.InfoContext(ctx, "expired sessions deleted", "count", n)
	return nil
}

// WheelExpireArgs wipes own wheel lists 30 days after their last change or spin
// (m2-design §5, §11 item 3; the names may be viewer nicknames): items and spin are deleted,
// the row keeps its version so versions never go backwards. Reads already treat an expired
// list as empty.
type WheelExpireArgs struct{}

// Kind implements river.JobArgs.
func (WheelExpireArgs) Kind() string { return "wheel.expire" }

// InsertOpts makes the job unique per period, like SessionCleanupArgs.
func (WheelExpireArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: 20 * time.Hour}}
}

type wheelExpireWorker struct {
	river.WorkerDefaults[WheelExpireArgs]
	store  *wheel.Store
	logger *slog.Logger
}

func (w *wheelExpireWorker) Work(ctx context.Context, _ *river.Job[WheelExpireArgs]) error {
	n, err := w.store.WipeExpired(ctx)
	if err != nil {
		return err
	}
	w.logger.InfoContext(ctx, "expired wheel lists wiped", "count", n)
	return nil
}

// Deps are what the workers need.
type Deps struct {
	Pool       *pgxpool.Pool
	Logger     *slog.Logger
	AuthStore  *auth.Store
	WheelStore *wheel.Store
}

// NewWorkerClient returns a River client that runs jobs and periodic schedules.
func NewWorkerClient(d Deps) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &sessionCleanupWorker{store: d.AuthStore, logger: d.Logger})
	river.AddWorker(workers, &wheelExpireWorker{store: d.WheelStore, logger: d.Logger})

	client, err := river.NewClient(riverpgxv5.New(d.Pool), &river.Config{
		Logger:     d.Logger,
		Queues:     map[string]river.QueueConfig{river.QueueDefault: {MaxWorkers: maxWorkers(d.Pool.Config().MaxConns)}},
		Workers:    workers,
		JobTimeout: 5 * time.Minute,
		PeriodicJobs: []*river.PeriodicJob{
			river.NewPeriodicJob(
				river.PeriodicInterval(6*time.Hour),
				func() (river.JobArgs, *river.InsertOpts) { return SessionCleanupArgs{}, nil },
				&river.PeriodicJobOpts{ID: "auth.session_cleanup", RunOnStart: true},
			),
			river.NewPeriodicJob(
				river.PeriodicInterval(24*time.Hour),
				func() (river.JobArgs, *river.InsertOpts) { return WheelExpireArgs{}, nil },
				&river.PeriodicJobOpts{ID: "wheel.expire", RunOnStart: true},
			),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("jobs: new client: %w", err)
	}
	return client, nil
}

// maxWorkers bounds River's concurrency well below the shared pool size: with all roles in
// one process, jobs must not take every connection from HTTP handlers and the auction
// engine. Half the pool, less one for River's own fetch, completion and maintenance queries,
// between 1 and 10. (River's LISTEN connection is hijacked out of the pool, so it does not
// count against DB_MAX_CONNS; a pool of 1 works.)
func maxWorkers(poolMaxConns int32) int {
	return min(10, max(1, int(poolMaxConns)/2-1))
}
