// Package dbtest gives integration tests their own freshly migrated database.
//
// Tests that need PostgreSQL call New(t). Without AUC_TEST_DATABASE_URL they are skipped, so
// `go test ./...` works on a machine with no database; CI and `make test-integration` set it.
// The URL must point at a role that may CREATE DATABASE (the local compose user can).
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/migrations"
	"auc/backend/internal/platform/db"
)

// EnvVar names the admin connection string for integration tests.
const EnvVar = "AUC_TEST_DATABASE_URL"

// New creates database auc_test_<random>, applies all migrations and drops it when the test
// ends.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	url := NewURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, url, db.Options{MaxConns: 8, ApplicationName: "auc-test"})
	if err != nil {
		t.Fatalf("dbtest: open: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// NewURL is like New but returns the connection string, for code that opens its own pool
// (the whole app in end-to-end tests).
func NewURL(t testing.TB) string {
	t.Helper()
	dbURL := NewEmptyURL(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := migrations.UpWithOwnPool(ctx, dbURL, "auc-test-migrate", slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("dbtest: migrate: %v", err)
	}
	return dbURL
}

// NewEmptyURL creates database auc_test_<random> without applying any migrations and drops
// it when the test ends. For tests of the migrations themselves.
func NewEmptyURL(t testing.TB) string {
	t.Helper()
	adminURL := os.Getenv(EnvVar)
	if adminURL == "" {
		t.Skipf("%s not set; skipping integration test", EnvVar)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	name := "auc_test_" + hex.EncodeToString(suffix)

	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("dbtest: connect admin: %v", err)
	}
	defer admin.Close(ctx)
	// security: name is generated above from hex digits only.
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("dbtest: create database: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, adminURL)
		if err != nil {
			t.Logf("dbtest: cleanup connect: %v", err)
			return
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name)); err != nil {
			t.Logf("dbtest: drop %s: %v", name, err)
		}
	})

	u, err := url.Parse(adminURL)
	if err != nil {
		t.Fatalf("dbtest: parse %s: %v", EnvVar, err)
	}
	u.Path = "/" + name
	return u.String()
}
