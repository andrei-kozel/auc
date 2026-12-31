package catalog

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"
)

// States of a source's import.
const (
	StateIdle    = "idle"
	StateQueued  = "queued"
	StateRunning = "running"
	StateStopped = "stopped" // unfinished: a start continues it
)

// ErrUnknownSource: there is no such source.
var ErrUnknownSource = errors.New("catalog: unknown source")

// JobClient inserts and cancels jobs (*river.Client).
type JobClient interface {
	InsertTx(ctx context.Context, tx pgx.Tx, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
	JobCancelTx(ctx context.Context, tx pgx.Tx, jobID int64) (*rivertype.JobRow, error)
}

// Control starts and stops imports for the operator.
type Control struct {
	Pool *pgxpool.Pool
	Jobs JobClient
	// HasContact and HasSteamKey: the setting a source needs is present.
	HasContact, HasSteamKey bool
}

// ImportStatus is the state of one source.
type ImportStatus struct {
	Source                string
	Ready                 bool // its setting is present
	State                 string
	Done, Total           int // of the current or last run; Total 0 = unknown
	Titles                int
	StartedAt, FinishedAt *time.Time
}

func (c *Control) source(name string) (args river.JobArgs, ready bool, err error) {
	switch name {
	case SourceWikidata:
		return RefreshArgs{}, c.HasContact, nil
	case SourceSteam:
		return SteamArgs{}, c.HasSteamKey, nil
	}
	return nil, false, ErrUnknownSource
}

// Start queues an import of source in tx. One that is queued or running already stays.
func (c *Control) Start(ctx context.Context, tx pgx.Tx, source string) error {
	args, ready, err := c.source(source)
	switch {
	case err != nil:
		return err
	case !ready && source == SourceWikidata:
		return ErrNoContact
	case !ready:
		return ErrNoSteamKey
	}
	if _, err := c.Jobs.InsertTx(ctx, tx, args, nil); err != nil {
		return fmt.Errorf("catalog: start an import: %w", err)
	}
	return nil
}

const openJobs = `state IN ('available', 'pending', 'retryable', 'running', 'scheduled')`

// Stop cancels the queued or running import of source in tx. What is stored stays, and a start
// continues from there.
func (c *Control) Stop(ctx context.Context, tx pgx.Tx, source string) error {
	args, _, err := c.source(source)
	if err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM river_job WHERE kind = $1 AND `+openJobs, args.Kind())
	if err != nil {
		return fmt.Errorf("catalog: stop an import: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return fmt.Errorf("catalog: stop an import: %w", err)
	}
	for _, id := range ids {
		if _, err := c.Jobs.JobCancelTx(ctx, tx, id); err != nil && !errors.Is(err, river.ErrNotFound) {
			return fmt.Errorf("catalog: stop an import: %w", err)
		}
	}
	return nil
}

// Status returns the state of every source.
func (c *Control) Status(ctx context.Context) ([]ImportStatus, error) {
	var out []ImportStatus
	for _, name := range []string{SourceWikidata, SourceSteam} {
		args, ready, err := c.source(name)
		if err != nil {
			return nil, err
		}
		s := ImportStatus{Source: name, Ready: ready, State: StateIdle}
		var queued, running bool
		// A cancelled job keeps the state running until its worker has stopped.
		err = c.Pool.QueryRow(ctx, `
			SELECT j.queued, j.running, (SELECT count(*) FROM catalog_items WHERE source = $1),
			       coalesce(s.done, 0), coalesce(s.total, 0), s.started_at, s.finished_at
			  FROM (SELECT coalesce(bool_or(state <> 'running'), false) AS queued, coalesce(bool_or(state = 'running'), false) AS running
			          FROM river_job WHERE kind = $2 AND `+openJobs+`) j
			  LEFT JOIN catalog_sync s ON s.source = $1`, name, args.Kind()).
			Scan(&queued, &running, &s.Titles, &s.Done, &s.Total, &s.StartedAt, &s.FinishedAt)
		if err != nil {
			return nil, fmt.Errorf("catalog: import status: %w", err)
		}
		switch {
		case running:
			s.State = StateRunning
		case queued:
			s.State = StateQueued
		case s.StartedAt != nil && s.FinishedAt == nil:
			s.State = StateStopped
		}
		out = append(out, s)
	}
	return out, nil
}
