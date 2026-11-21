// Package migrations holds the database schema as embedded SQL files run by goose, and
// applies River's own job-queue schema.
//
// In the MVP the api process runs Up on start (MIGRATE_ON_START); concurrent starts are
// serialised by a PostgreSQL advisory lock. Schema changes follow expand/contract so old and
// new versions can run side by side during a deploy (ADR-0010).
package migrations

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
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

// Up applies all pending application and River migrations.
func Up(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error {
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
	)
	if err != nil {
		_ = sqlDB.Close()
		return nil, nil, fmt.Errorf("migrations: provider: %w", err)
	}
	return p, func() { _ = p.Close() }, nil
}
