package history

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// Job timings (m5-design §2.2).
const (
	SweepInterval     = 5 * time.Minute
	SweepLimit        = 500
	ReconcileInterval = 24 * time.Hour
	// reconcileWindow: auctions ended this recently are all checked; ReconcileSample older
	// ones are checked at random.
	reconcileWindow = 26 * time.Hour
	ReconcileSample = 20
	// projectTimeout bounds one projection (a 10,000-bid snapshot decodes and copies in well
	// under a second).
	projectTimeout = time.Minute
)

// ProjectArgs is history.project: project one ended auction. Unique by auction for an hour,
// so the end hook and the sweep do not queue it twice.
type ProjectArgs struct {
	AuctionID string `json:"auctionId"`
}

// Kind implements river.JobArgs.
func (ProjectArgs) Kind() string { return "history.project" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ProjectArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{MaxAttempts: 10, UniqueOpts: river.UniqueOpts{ByArgs: true, ByPeriod: time.Hour}}
}

// SweepArgs is history.sweep: queue history.project for ended auctions without a current
// projection (backfill, re-projection after a Version bump, lost end hooks).
type SweepArgs struct{}

// Kind implements river.JobArgs.
func (SweepArgs) Kind() string { return "history.sweep" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: SweepInterval}}
}

// ReconcileArgs is history.reconcile: compare read models with final snapshots (nightly).
type ReconcileArgs struct{}

// Kind implements river.JobArgs.
func (ReconcileArgs) Kind() string { return "history.reconcile" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (ReconcileArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByPeriod: 20 * time.Hour}}
}

type projectWorker struct {
	river.WorkerDefaults[ProjectArgs]
	p *Projector
}

func (w *projectWorker) Timeout(*river.Job[ProjectArgs]) time.Duration { return projectTimeout }

func (w *projectWorker) Work(ctx context.Context, job *river.Job[ProjectArgs]) error {
	_, err := w.p.Project(ctx, job.Args.AuctionID)
	if isPermanent(err) {
		// A retry cannot cure a broken snapshot; the sweep tries again in 5 minutes and the
		// projections metric counts the failures.
		if w.p.Logger != nil {
			w.p.Logger.ErrorContext(ctx, "history: auction cannot be projected", "auction", job.Args.AuctionID, "err", err)
		}
		return river.JobCancel(err)
	}
	return err
}

// isPermanent: a retry cannot cure the error (a broken or missing final snapshot).
func isPermanent(err error) bool {
	return errors.Is(err, ErrNotProjectable) || errors.Is(err, ErrSnapshotMissing)
}

type sweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	p *Projector
}

func (w *sweepWorker) Work(ctx context.Context, _ *river.Job[SweepArgs]) error {
	client, err := river.ClientFromContextSafely[pgx.Tx](ctx)
	if err != nil {
		return err
	}
	_, err = w.p.Sweep(ctx, client)
	return err
}

// Inserter inserts jobs (a River client).
type Inserter interface {
	InsertMany(ctx context.Context, params []river.InsertManyParams) ([]*rivertype.JobInsertResult, error)
}

// Sweep queues history.project for up to SweepLimit ended auctions without a projection of
// the current Version and returns how many it asked for (jobs already queued within the
// hour are not queued again).
func (p *Projector) Sweep(ctx context.Context, ins Inserter) (int, error) {
	ids, err := Pending(ctx, p.Pool, SweepLimit)
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	params := make([]river.InsertManyParams, len(ids))
	for i, id := range ids {
		params[i] = river.InsertManyParams{Args: ProjectArgs{AuctionID: id}}
	}
	if _, err := ins.InsertMany(ctx, params); err != nil {
		return 0, fmt.Errorf("history: sweep insert: %w", err)
	}
	if p.Logger != nil {
		p.Logger.InfoContext(ctx, "history sweep", "queued", len(ids))
	}
	return len(ids), nil
}

type reconcileWorker struct {
	river.WorkerDefaults[ReconcileArgs]
	p   *Projector
	now func() time.Time
}

func (w *reconcileWorker) Timeout(*river.Job[ReconcileArgs]) time.Duration { return 30 * time.Minute }

func (w *reconcileWorker) Work(ctx context.Context, _ *river.Job[ReconcileArgs]) error {
	m, err := w.p.Reconcile(ctx, w.now().Add(-reconcileWindow), ReconcileSample)
	if w.p.Logger != nil {
		w.p.Logger.InfoContext(ctx, "history reconcile", "mismatches", len(m))
	}
	return err
}

// AddWorkers registers the history.* workers.
func (p *Projector) AddWorkers(w *river.Workers) {
	river.AddWorker(w, &projectWorker{p: p})
	river.AddWorker(w, &sweepWorker{p: p})
	river.AddWorker(w, &reconcileWorker{p: p, now: time.Now})
}

// PeriodicJobs are history.sweep every 5 minutes and history.reconcile daily, both on start.
func PeriodicJobs() []*river.PeriodicJob {
	return []*river.PeriodicJob{
		river.NewPeriodicJob(river.PeriodicInterval(SweepInterval),
			func() (river.JobArgs, *river.InsertOpts) { return SweepArgs{}, nil },
			&river.PeriodicJobOpts{ID: "history.sweep", RunOnStart: true}),
		river.NewPeriodicJob(river.PeriodicInterval(ReconcileInterval),
			func() (river.JobArgs, *river.InsertOpts) { return ReconcileArgs{}, nil },
			&river.PeriodicJobOpts{ID: "history.reconcile", RunOnStart: true}),
	}
}
