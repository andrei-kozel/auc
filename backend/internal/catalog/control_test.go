package catalog

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/jobs"
	"auc/backend/internal/platform/db/dbtest"
)

func TestControl(t *testing.T) {
	pool, ctx := dbtest.New(t), context.Background()
	client, err := jobs.NewInsertClient(pool, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	c := &Control{Pool: pool, Jobs: client, HasContact: true}
	do := func(f func(context.Context, pgx.Tx, string) error, source string) error {
		return pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error { return f(ctx, tx, source) })
	}
	state := func() ImportStatus {
		t.Helper()
		s, err := c.Status(ctx)
		if err != nil || len(s) != 2 || s[0].Source != SourceWikidata || s[1].Source != SourceSteam {
			t.Fatalf("status = %+v, %v", s, err)
		}
		if !s[0].Ready || s[1].Ready || s[1].State != StateIdle {
			t.Fatalf("status = %+v", s)
		}
		return s[0]
	}
	if s := state(); s.State != StateIdle || s.StartedAt != nil {
		t.Errorf("at first: %+v", s)
	}
	if err := do(c.Start, SourceSteam); !errors.Is(err, ErrNoSteamKey) {
		t.Errorf("without its key: %v", err)
	}
	if err := do(c.Start, "imdb"); !errors.Is(err, ErrUnknownSource) {
		t.Errorf("an unknown source: %v", err)
	}
	for range 2 {
		if err := do(c.Start, SourceWikidata); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM river_job WHERE kind = 'catalog.refresh'`).Scan(&n); err != nil || n != 1 {
		t.Errorf("%d jobs after two starts, %v", n, err)
	}
	if s := state(); s.State != StateQueued {
		t.Errorf("started: %+v", s)
	}
	if err := do(c.Stop, SourceWikidata); err != nil {
		t.Fatal(err)
	}
	if s := state(); s.State != StateIdle {
		t.Errorf("stopped before it ran: %+v", s)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO catalog_sync (source, cursor, started_at, items, done, total) VALUES ('wikidata', '0:Q5', now(), 3, 5, 100)`); err != nil {
		t.Fatal(err)
	}
	if s := state(); s.State != StateStopped || s.Done != 5 || s.Total != 100 {
		t.Errorf("interrupted: %+v", s)
	}
	if err := do(c.Start, SourceWikidata); err != nil {
		t.Fatal("a stopped import does not start again:", err)
	}
	if s := state(); s.State != StateQueued {
		t.Errorf("continued: %+v", s)
	}
}
