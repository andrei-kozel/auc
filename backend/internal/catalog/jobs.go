package catalog

import (
	"context"
	"errors"
	"time"

	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/jobs"
)

// importTimeout bounds one job; the next one continues. A killed process's job is taken over
// after this time (River does not rescue a job before its timeout).
const importTimeout = 6 * time.Hour

// Nothing inserts these jobs on a schedule: an import runs only when the operator starts one
// (owner's decision, 2026-12-31).

// RefreshArgs is catalog.refresh: read new and changed titles from Wikidata.
type RefreshArgs struct{}

// Kind implements river.JobArgs.
func (RefreshArgs) Kind() string { return "catalog.refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RefreshArgs) InsertOpts() river.InsertOpts { return importOpts() }

// SteamArgs is catalog.steam: read new and changed games from Steam.
type SteamArgs struct{}

// Kind implements river.JobArgs.
func (SteamArgs) Kind() string { return "catalog.steam" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SteamArgs) InsertOpts() river.InsertOpts { return importOpts() }

// importOpts: one job of a kind at a time, few attempts (the next import continues).
func importOpts() river.InsertOpts {
	return river.InsertOpts{Queue: jobs.QueueCatalog, MaxAttempts: 3, UniqueOpts: river.UniqueOpts{ByState: []rivertype.JobState{
		rivertype.JobStateAvailable, rivertype.JobStatePending, rivertype.JobStateRunning,
		rivertype.JobStateRetryable, rivertype.JobStateScheduled}}}
}

type refreshWorker struct {
	river.WorkerDefaults[RefreshArgs]
	im *Importer
}

func (w *refreshWorker) Timeout(*river.Job[RefreshArgs]) time.Duration { return importTimeout }

func (w *refreshWorker) Work(ctx context.Context, _ *river.Job[RefreshArgs]) error {
	return w.im.work(ctx, SourceWikidata, w.im.Wikidata)
}

type steamWorker struct {
	river.WorkerDefaults[SteamArgs]
	im *Importer
}

func (w *steamWorker) Timeout(*river.Job[SteamArgs]) time.Duration { return importTimeout }

func (w *steamWorker) Work(ctx context.Context, _ *river.Job[SteamArgs]) error {
	return w.im.work(ctx, SourceSteam, w.im.Steam)
}

// work runs one import as a job.
func (im *Importer) work(ctx context.Context, source string, run func(context.Context) (int, error)) error {
	_, err := run(ctx)
	switch {
	case errors.Is(err, ErrRunning):
		return nil // the other one does the work
	case errors.Is(err, ErrNoContact) || errors.Is(err, ErrNoSteamKey):
		return river.JobCancel(err)
	case err != nil:
		im.opts.Logger.WarnContext(ctx, "catalogue import stopped; the entries stay in use and the next run continues", "source", source, "err", err)
	}
	return err
}

// AddWorkers registers the catalog.* workers.
func (im *Importer) AddWorkers(w *river.Workers) {
	river.AddWorker(w, &refreshWorker{im: im})
	river.AddWorker(w, &steamWorker{im: im})
}
