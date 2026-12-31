package catalog

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/jobs"
)

// How often each source is read. The jobs start more often (checkInterval) and stop at once
// when their source is not due: that way an interrupted import continues within hours, and a
// weekly job runs although a restart begins River's intervals anew.
const (
	refreshInterval = 7 * 24 * time.Hour
	steamInterval   = 24 * time.Hour
	checkInterval   = 6 * time.Hour
	// importTimeout bounds one job; the next continues. A killed process's job is taken over
	// after this time (River does not rescue a job before its timeout).
	importTimeout = 6 * time.Hour
)

// RefreshArgs is catalog.refresh: read new and changed titles from Wikidata, weekly.
type RefreshArgs struct{}

// Kind implements river.JobArgs.
func (RefreshArgs) Kind() string { return "catalog.refresh" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (RefreshArgs) InsertOpts() river.InsertOpts { return importOpts() }

// SteamArgs is catalog.steam: read new and changed games from Steam, daily.
type SteamArgs struct{}

// Kind implements river.JobArgs.
func (SteamArgs) Kind() string { return "catalog.steam" }

// InsertOpts implements river.JobArgsWithInsertOpts.
func (SteamArgs) InsertOpts() river.InsertOpts { return importOpts() }

// importOpts: one job of a kind at a time, few attempts (the next check continues).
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
	return w.im.importWhenDue(ctx, SourceWikidata, refreshInterval, w.im.Wikidata)
}

type steamWorker struct {
	river.WorkerDefaults[SteamArgs]
	im *Importer
}

func (w *steamWorker) Timeout(*river.Job[SteamArgs]) time.Duration { return importTimeout }

func (w *steamWorker) Work(ctx context.Context, _ *river.Job[SteamArgs]) error {
	return w.im.importWhenDue(ctx, SourceSteam, steamInterval, w.im.Steam)
}

// importWhenDue runs an import unless the last one finished less than interval ago (half a
// check earlier is fine, so the time of day does not drift).
func (im *Importer) importWhenDue(ctx context.Context, source string, interval time.Duration, run func(context.Context) (int, error)) error {
	var recent bool
	err := im.opts.Pool.QueryRow(ctx, `
		SELECT coalesce(finished_at > now() - make_interval(secs => $2), false) FROM catalog_sync WHERE source = $1`,
		source, (interval - checkInterval/2).Seconds()).Scan(&recent)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("catalog: read the last %s import: %w", source, err)
	}
	if recent {
		return nil
	}
	_, err = run(ctx)
	switch {
	case errors.Is(err, ErrRunning):
		return nil // the next check finds what is left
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

// PeriodicJobs are the imports whose setting is present.
func (im *Importer) PeriodicJobs() []*river.PeriodicJob {
	var out []*river.PeriodicJob
	if im.opts.ContactURL != "" {
		out = append(out, river.NewPeriodicJob(river.PeriodicInterval(checkInterval),
			func() (river.JobArgs, *river.InsertOpts) { return RefreshArgs{}, nil },
			&river.PeriodicJobOpts{ID: "catalog.refresh", RunOnStart: true}))
	}
	if im.opts.SteamKey != "" {
		out = append(out, river.NewPeriodicJob(river.PeriodicInterval(checkInterval),
			func() (river.JobArgs, *river.InsertOpts) { return SteamArgs{}, nil },
			&river.PeriodicJobOpts{ID: "catalog.steam", RunOnStart: true}))
	}
	return out
}
