// Package db opens the PostgreSQL connection pool (pgx v5). PostgreSQL is the only
// durable store (ADR-0002).
package db

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/puddle/v2"
)

// Options tune the pool. Zero values get safe defaults.
type Options struct {
	MaxConns         int32
	ApplicationName  string        // shows up in pg_stat_activity, e.g. "auc/api-1"
	StatementTimeout time.Duration // server-side statement_timeout for every connection
	// LockTimeout is the server-side lock_timeout; zero leaves the server default (none).
	// Migration pools set it so DDL that cannot get its lock fails fast instead of queueing
	// every other query on that table behind it.
	LockTimeout time.Duration
}

// Open creates a pool and verifies that the database answers.
func Open(ctx context.Context, url string, opts Options) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		// The error text from ParseConfig can contain the password; do not wrap it.
		return nil, errors.New("db: DATABASE_URL is not a valid PostgreSQL connection string")
	}
	if opts.MaxConns > 0 {
		cfg.MaxConns = opts.MaxConns
	}
	cfg.MinConns = 0
	cfg.MaxConnLifetime = 30 * time.Minute
	cfg.MaxConnLifetimeJitter = 2 * time.Minute
	cfg.MaxConnIdleTime = 5 * time.Minute
	cfg.HealthCheckPeriod = 30 * time.Second

	timeout := opts.StatementTimeout
	if timeout == 0 {
		timeout = 5 * time.Second
	}
	stmt, err := millis(timeout)
	if err != nil {
		return nil, fmt.Errorf("db: statement timeout: %w", err)
	}
	cfg.ConnConfig.RuntimeParams["statement_timeout"] = stmt
	cfg.ConnConfig.RuntimeParams["idle_in_transaction_session_timeout"] = "30000"
	if opts.LockTimeout != 0 {
		lock, err := millis(opts.LockTimeout)
		if err != nil {
			return nil, fmt.Errorf("db: lock timeout: %w", err)
		}
		cfg.ConnConfig.RuntimeParams["lock_timeout"] = lock
	}
	if opts.ApplicationName != "" {
		cfg.ConnConfig.RuntimeParams["application_name"] = opts.ApplicationName
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: create pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("db: ping %s:%d: %w", cfg.ConnConfig.Host, cfg.ConnConfig.Port, err)
	}
	return pool, nil
}

// millis is a positive timeout as a server parameter in whole milliseconds, rounded up: a
// sub-millisecond value must not become "0", which disables the timeout (M0 L9).
func millis(d time.Duration) (string, error) {
	if d < 0 {
		return "", fmt.Errorf("negative duration %s", d)
	}
	ms := d.Milliseconds()
	if d%time.Millisecond != 0 {
		ms++
	}
	return strconv.FormatInt(ms, 10), nil
}

// IsUniqueViolation reports whether err is a unique-constraint violation, optionally on the
// named constraint.
func IsUniqueViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return false
	}
	return constraint == "" || pgErr.ConstraintName == constraint
}

// IsTransient reports whether err is a database failure a retry may cure: the connection
// could not be made or was lost, the pool is closed (shutdown), the server is shutting down
// or out of resources, a statement or lock timed out, or a serialization failure or
// deadlock. Constraint violations, bad data and programming errors are not transient.
func IsTransient(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch c := pgErr.Code; {
		case strings.HasPrefix(c, "08"), // connection exception
			strings.HasPrefix(c, "53"),  // insufficient resources
			strings.HasPrefix(c, "57P"), // admin/crash shutdown, cannot connect now
			c == "57014",                // query_canceled: statement_timeout
			c == "40001", c == "40P01",  // serialization failure, deadlock
			c == "55P03": // lock_not_available: lock_timeout
			return true
		}
		return false
	}
	var connErr *pgconn.ConnectError
	var netErr net.Error
	return errors.As(err, &connErr) || errors.As(err, &netErr) || pgconn.Timeout(err) ||
		pgconn.SafeToRetry(err) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, puddle.ErrClosedPool)
}

// IsNoRows reports whether err means a query returned no row.
func IsNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

// InTx runs fn in a transaction and commits it if fn returns nil.
func InTx(ctx context.Context, pool *pgxpool.Pool, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, pool, fn)
}
