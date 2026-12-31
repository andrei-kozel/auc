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

// Queues besides River's default (docs/architecture/m3-design.md §6.3).
const (
	// QueueInbox delivers inbox rows to live auctions. Its workers need the auction engine,
	// so it runs only in a process with both the api and worker roles (Stage 1 runs all
	// roles in one process).
	QueueInbox = "inbox"
	// QueueTwitch calls the Twitch API (setup, reward sync, redemption updates).
	QueueTwitch = "twitch"
	// QueueCatalog fills the title catalogue (docs/architecture/m6-design.md §4), one job at a
	// time. An import can take hours, so it must not hold a worker of the default queue.
	QueueCatalog = "catalog"
	// QueueEnrich runs the AI checks (m6-design §3). It hands results to the auction engine,
	// so it runs where QueueInbox does.
	QueueEnrich = "enrich"
)

// Fetch timing (M3 QA: delivery within 2 s, p50 ~100 ms, ~40 % at ~1 s). An inserting
// client sends at most one LISTEN/NOTIFY wake-up per queue per FetchCooldown; an insert
// that commits inside that window after the woken fetch already ran waits for the next poll.
// River's defaults (100 ms, 1 s) made a steady trickle of redemptions wait about a second
// every other time. A short cooldown makes the skipped window small and the poll bounds the
// rest; a poll is one cheap indexed query per queue.
const (
	fetchCooldown     = 5 * time.Millisecond
	fetchPollInterval = 200 * time.Millisecond
)

// Upper bounds of the M3 queues' workers (m3-design §6.3); the pool size lowers them.
const (
	inboxMaxWorkers  = 20
	twitchMaxWorkers = 4
	// enrichWorkers mostly wait for an AI provider, without a database connection.
	enrichWorkers = 16
)

// Deps are what the workers need.
type Deps struct {
	Pool       *pgxpool.Pool
	Logger     *slog.Logger
	AuthStore  *auth.Store
	WheelStore *wheel.Store
	// Inbox runs QueueInbox in this process (api and worker roles together).
	Inbox bool
	// Register adds the workers of other packages (ingest, integrations). Every kind that
	// can be inserted must have a worker in every worker process, even one that does not run
	// its queue, so registrations do not depend on the roles.
	Register []func(*river.Workers)
	// Periodic adds the periodic jobs of other packages.
	Periodic []*river.PeriodicJob
}

// NewInsertClient returns a River client that only inserts jobs (no queues, never started):
// a process without the worker role uses it to insert jobs in its own transactions, e.g. the
// webhook's inbox insert (m3-design §6.3).
func NewInsertClient(pool *pgxpool.Pool, logger *slog.Logger) (*river.Client[pgx.Tx], error) {
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{Logger: logger, FetchCooldown: fetchCooldown})
	if err != nil {
		return nil, fmt.Errorf("jobs: new insert client: %w", err)
	}
	return client, nil
}

// NewWorkerClient returns a River client that runs jobs and periodic schedules.
func NewWorkerClient(d Deps) (*river.Client[pgx.Tx], error) {
	workers := river.NewWorkers()
	river.AddWorker(workers, &sessionCleanupWorker{store: d.AuthStore, logger: d.Logger})
	river.AddWorker(workers, &wheelExpireWorker{store: d.WheelStore, logger: d.Logger})
	for _, register := range d.Register {
		register(workers)
	}

	conns := d.Pool.Config().MaxConns
	queues := map[string]river.QueueConfig{
		river.QueueDefault: {MaxWorkers: maxWorkers(conns)},
		QueueTwitch:        {MaxWorkers: twitchWorkers(conns)},
		QueueCatalog:       {MaxWorkers: 1},
	}
	if d.Inbox {
		queues[QueueInbox] = river.QueueConfig{MaxWorkers: inboxWorkers(conns)}
		queues[QueueEnrich] = river.QueueConfig{MaxWorkers: enrichWorkers}
	}
	client, err := river.NewClient(riverpgxv5.New(d.Pool), &river.Config{
		Logger:     d.Logger,
		Queues:     queues,
		Workers:    workers,
		JobTimeout: 5 * time.Minute,
		// A job left running by a killed process is retried after this (River's default is
		// 1 h). It must exceed every job's timeout: JobTimeout and redemptions.apply's 10 min.
		RescueStuckJobsAfter: 15 * time.Minute,
		FetchCooldown:        fetchCooldown,
		FetchPollInterval:    fetchPollInterval,
		PeriodicJobs: append([]*river.PeriodicJob{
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
		}, d.Periodic...),
	})
	if err != nil {
		return nil, fmt.Errorf("jobs: new client: %w", err)
	}
	return client, nil
}

// inboxWorkers sizes the inbox queue from the pool: half of it, between 2 and 20. A
// delivery holds a connection only for its reads and the drop; it waits for the engine's
// commit without one.
func inboxWorkers(poolMaxConns int32) int {
	return min(inboxMaxWorkers, max(2, int(poolMaxConns)/2))
}

// twitchWorkers sizes the twitch queue: a fifth of the pool, between 1 and 4. Its jobs
// mostly wait for Twitch.
func twitchWorkers(poolMaxConns int32) int {
	return min(twitchMaxWorkers, max(1, int(poolMaxConns)/5))
}

// maxWorkers bounds River's concurrency well below the shared pool size: with all roles in
// one process, jobs must not take every connection from HTTP handlers and the auction
// engine. Half the pool, less one for River's own fetch, completion and maintenance queries,
// between 1 and 10. (River's LISTEN connection is hijacked out of the pool, so it does not
// count against DB_MAX_CONNS. config enforces a pool of at least 4: a twitch.* job holds two
// connections at once.)
func maxWorkers(poolMaxConns int32) int {
	return min(10, max(1, int(poolMaxConns)/2-1))
}
