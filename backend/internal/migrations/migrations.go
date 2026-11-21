// Package migrations holds the database schema as embedded SQL files run by goose, and
// applies River's own job-queue schema.
//
// In the MVP the api process runs Up on start (MIGRATE_ON_START), on its own short-lived pool
// (UpWithOwnPool). Up holds a PostgreSQL session advisory lock on one pinned connection for
// its whole run, application (goose) and River migrations alike, so concurrent starts apply
// them one at a time. Schema changes follow expand/contract so old and new versions can run
// side by side during a deploy (ADR-0010).
package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"

	"auc/backend/internal/platform/db"
)

//go:embed sql/*.sql
var files embed.FS

// FS returns the embedded migration files.
func FS() fs.FS {
	sub, err := fs.Sub(files, "sql")
	if err != nil {
		panic(err) // unreachable: the directory is embedded
	}
	return sub
}

// Status describes one application migration.
type Status struct {
	Version int64
	Name    string
	Applied bool
}

// advisoryLockKey serialises Up across processes: "auc_migr" as a big-endian int64. Distinct
// from goose's own lock id.
const advisoryLockKey int64 = 0x6175635f6d696772

// PoolOptions are the pool settings for running migrations: a long statement_timeout for
// DDL and index builds, and a short lock_timeout so DDL that cannot get its lock fails fast
// instead of queueing every query on that table behind it. Up needs up to three
// connections at once (its lock, goose, River).
func PoolOptions(applicationName string) db.Options {
	return db.Options{
		MaxConns:         4,
		ApplicationName:  applicationName,
		StatementTimeout: 5 * time.Minute,
		LockTimeout:      10 * time.Second,
	}
}

// UpWithOwnPool opens a short-lived pool with PoolOptions, runs Up on it and closes it. The
// runtime pool's 5 s statement_timeout is too short for DDL.
func UpWithOwnPool(ctx context.Context, databaseURL, applicationName string, logger *slog.Logger) error {
	pool, err := db.Open(ctx, databaseURL, PoolOptions(applicationName))
	if err != nil {
		return err
	}
	defer pool.Close()
	return Up(ctx, pool, logger)
}

// Up applies all pending application and River migrations. Concurrent calls, in this
// process or others, run one after another.
func Up(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) (err error) {
	unlock, err := lockMigrations(ctx, pool)
	if err != nil {
		return err
	}
	defer func() {
		if uerr := unlock(); uerr != nil && err == nil {
			err = uerr
		}
	}()

	p, closeFn, err := newProvider(pool, logger)
	if err != nil {
		return err
	}
	defer closeFn()

	results, err := p.Up(ctx)
	if err != nil {
		return fmt.Errorf("migrations: apply: %w", err)
	}
	for _, r := range results {
		logger.Info("migration applied", "version", r.Source.Version, "file", r.Source.Path, "duration", r.Duration)
	}

	migrator, err := rivermigrate.New(riverpgxv5.New(pool), &rivermigrate.Config{Logger: logger})
	if err != nil {
		return fmt.Errorf("migrations: river: %w", err)
	}
	res, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, nil)
	if err != nil {
		return fmt.Errorf("migrations: river apply: %w", err)
	}
	for _, v := range res.Versions {
		logger.Info("river migration applied", "version", v.Version)
	}
	return nil
}

// lockMigrations takes the migration advisory lock on a connection pinned for the duration
// and returns the function that releases it. The wait is bounded by ctx only: the pool's
// lock_timeout and statement_timeout are lifted on this connection, since another process
// may legitimately hold the lock for as long as its migrations take.
func lockMigrations(ctx context.Context, pool *pgxpool.Pool) (func() error, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrations: acquire lock connection: %w", err)
	}
	for _, q := range []string{`SET lock_timeout = 0`, `SET statement_timeout = 0`} {
		if _, err := conn.Exec(ctx, q); err != nil {
			closeConn(ctx, conn) // do not return it with changed settings
			conn.Release()
			return nil, fmt.Errorf("migrations: prepare lock connection: %w", err)
		}
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		// The session may hold the lock if the error came after it was granted; closing the
		// connection releases it for certain.
		closeConn(ctx, conn)
		conn.Release()
		return nil, fmt.Errorf("migrations: take lock: %w", err)
	}
	return func() error {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		_, err := conn.Exec(uctx, `SELECT pg_advisory_unlock($1)`, advisoryLockKey)
		if err == nil {
			_, err = conn.Exec(uctx, `RESET lock_timeout`)
		}
		if err == nil {
			_, err = conn.Exec(uctx, `RESET statement_timeout`)
		}
		if err != nil {
			_ = conn.Conn().Close(uctx) // ending the session releases the lock
		}
		conn.Release()
		if err != nil {
			return fmt.Errorf("migrations: release lock: %w", err)
		}
		return nil
	}, nil
}

// closeConn closes a pooled connection's session, bounded like the unlock (M1 review L11),
// even when ctx is already done.
func closeConn(ctx context.Context, conn *pgxpool.Conn) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = conn.Conn().Close(cctx)
}

// List reports which application migrations are applied.
func List(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) ([]Status, error) {
	p, closeFn, err := newProvider(pool, logger)
	if err != nil {
		return nil, err
	}
	defer closeFn()
	st, err := p.Status(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrations: status: %w", err)
	}
	out := make([]Status, len(st))
	for i, s := range st {
		out[i] = Status{Version: s.Source.Version, Name: s.Source.Path, Applied: s.State == goose.StateApplied}
	}
	return out, nil
}

// DownTo rolls application migrations back to version (0 = empty schema). River's tables are
// left alone. For development and tests; production only rolls forward.
func DownTo(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger, version int64) error {
	p, closeFn, err := newProvider(pool, logger)
	if err != nil {
		return err
	}
	defer closeFn()
	if _, err := p.DownTo(ctx, version); err != nil {
		return fmt.Errorf("migrations: roll back to %d: %w", version, err)
	}
	return nil
}

func newProvider(pool *pgxpool.Pool, logger *slog.Logger) (*goose.Provider, func(), error) {
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return nil, nil, fmt.Errorf("migrations: locker: %w", err)
	}
	sqlDB := stdlib.OpenDBFromPool(pool)
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, FS(),
		goose.WithSessionLocker(locker),
		goose.WithDisableGlobalRegistry(true),
		goose.WithSlog(logger),
		// 00004 (M0 review) reached main before 00003 (M1 auctions); a development database
		// migrated on main has 4 without 3. The two are independent, so 3 may run after 4.
		goose.WithAllowOutofOrder(true),
	)
	if err != nil {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("migrations: provider: %w", err)
	}
	return p, func() { _ = p.Close() }, nil
}
