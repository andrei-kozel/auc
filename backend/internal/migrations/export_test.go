package migrations

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

// LockForTest exposes the migration lock to the external tests.
var LockForTest = lockMigrations

// ApplyVersionForTest applies or rolls back one migration, to build out-of-order states.
func ApplyVersionForTest(ctx context.Context, pool *pgxpool.Pool, version int64, up bool) error {
	p, closeFn, err := newProvider(pool, slog.New(slog.DiscardHandler))
	if err != nil {
		return err
	}
	defer closeFn()
	_, err = p.ApplyVersion(ctx, version, up)
	return err
}
