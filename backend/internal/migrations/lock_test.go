package migrations_test

import (
	"context"
	"testing"
	"time"

	"auc/backend/internal/migrations"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/platform/db/dbtest"
)

// Up waits while another process holds the migration lock, then runs.
func TestUpWaitsForTheLock(t *testing.T) {
	url := dbtest.NewEmptyURL(t)
	ctx := context.Background()
	pool, err := db.Open(ctx, url, migrations.PoolOptions("auc-test-lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	unlock, err := migrations.LockForTest(ctx, pool)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- migrations.UpWithOwnPool(ctx, url, "auc-test-lock-2", quiet) }()
	select {
	case err := <-done:
		t.Fatalf("Up ran while the lock was held (err %v)", err)
	case <-time.After(300 * time.Millisecond):
	}
	var tables int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('users', 'river_job')`).Scan(&tables); err != nil || tables != 0 {
		t.Fatalf("%d tables created while the lock was held (err %v)", tables, err)
	}
	if err := unlock(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Up after the lock was released: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("Up did not run after the lock was released")
	}
}
