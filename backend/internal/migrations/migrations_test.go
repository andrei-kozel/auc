package migrations_test

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/migrations"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/db/dbtest"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func TestMigrationsApplyRollBackAndReapply(t *testing.T) {
	pool := dbtest.New(t) // already migrated up
	ctx := context.Background()

	st, err := migrations.List(ctx, pool, quiet)
	if err != nil {
		t.Fatal(err)
	}
	if len(st) < 2 {
		t.Fatalf("got %d migrations, want at least 2", len(st))
	}
	for _, s := range st {
		if !s.Applied {
			t.Errorf("migration %d (%s) not applied", s.Version, s.Name)
		}
	}

	if err := migrations.DownTo(ctx, pool, quiet, 0); err != nil {
		t.Fatalf("roll back everything: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('users','sessions','participants')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d application tables left after rolling back", n)
	}
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("re-apply: %v", err)
	}
	// Idempotent: a second Up is a no-op.
	if err := migrations.Up(ctx, pool, quiet); err != nil {
		t.Fatalf("second Up: %v", err)
	}
}

func TestSchemaConstraints(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	user := uuid.Must(uuid.NewV7())
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, user); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"Upper", "ab", "has-dash", "waytoolonghandle_abcdefghijk"} {
		if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, user, bad); err == nil {
			t.Errorf("handle %q accepted", bad)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'good_handle')`, user); err != nil {
		t.Fatalf("valid handle rejected: %v", err)
	}
	other := uuid.Must(uuid.NewV7())
	_, _ = pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, other)
	_, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'good_handle')`, other)
	if !db.IsUniqueViolation(err, "streamers_handle_key") {
		t.Errorf("duplicate handle: err = %v, want unique violation on streamers_handle_key", err)
	}

	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role) VALUES ($1, 'root')`, uuid.Must(uuid.NewV7())); err == nil {
		t.Error("unknown role accepted")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ('\x00', $1, now())`, user); err == nil {
		t.Error("session hash of the wrong length accepted")
	}

	var emailColumns int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_schema = 'public' AND column_name ILIKE '%mail%'`).Scan(&emailColumns); err != nil {
		t.Fatal(err)
	}
	if emailColumns != 0 {
		t.Errorf("schema has %d email-like columns; no emails may be stored (ADR-0011)", emailColumns)
	}
}
