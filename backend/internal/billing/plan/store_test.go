package plan

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/platform/db/dbtest"
)

func newUser(t *testing.T, ctx context.Context, q DB) string {
	t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := q.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestStoreAndService(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	base := time.Now().UTC().Truncate(time.Microsecond)
	var offset atomic.Int64
	now := func() time.Time { return base.Add(time.Duration(offset.Load())) }
	svc := NewService(pool, Options{Default: Free, MaxModerators: 3, Now: now})

	user, admin := newUser(t, ctx, pool), newUser(t, ctx, pool)

	e, err := svc.For(ctx, user)
	if err != nil || e.Plan != Free || e.Source != SourceDefault || e.Dashboard || e.MaxModerators != 3 {
		t.Fatalf("default: %+v %v", e, err)
	}

	// A trial of a day: the cached "no overrides" answer is stale until Invalidate.
	until := now().Add(24 * time.Hour)
	trial, err := CreateOverride(ctx, pool, NewOverride{UserID: user, Kind: KindTrial, Plan: Pro, ExpiresAt: &until, Reason: "QA", CreatedBy: admin}, now())
	if err != nil {
		t.Fatal(err)
	}
	if trial.CreatedBy != admin || trial.Kind != KindTrial || !trial.StartsAt.Equal(now()) || trial.ExpiresAt == nil {
		t.Fatalf("created %+v", trial)
	}
	if e, _ := svc.For(ctx, user); e.Plan != Free {
		t.Fatalf("cache should still answer free, got %+v", e)
	}
	svc.Invalidate(user)
	e, err = svc.For(ctx, user)
	if err != nil || e.Plan != Pro || e.Source != SourceTrial || !e.Dashboard || e.Until == nil || !e.Until.Equal(until) {
		t.Fatalf("trial: %+v %v", e, err)
	}

	// The trial ends on time even though its row is cached.
	offset.Store(int64(25 * time.Hour))
	if e, _ := svc.For(ctx, user); e.Plan != Free || e.Source != SourceDefault {
		t.Fatalf("after the trial: %+v", e)
	}

	// A newer open grant of pro wins over the default; revoking it falls back.
	grant, err := CreateOverride(ctx, pool, NewOverride{UserID: user, Kind: KindGrant, Plan: Pro, Reason: "partner", CreatedBy: admin}, now())
	if err != nil {
		t.Fatal(err)
	}
	svc.Invalidate(user)
	if e, _ := svc.For(ctx, user); e.Plan != Pro || e.Source != SourceGrant || e.Until != nil {
		t.Fatalf("grant: %+v", e)
	}
	revoked, err := RevokeOverride(ctx, pool, grant.ID, admin, now())
	if err != nil || revoked.RevokedAt == nil || revoked.RevokedBy != admin {
		t.Fatalf("revoke: %+v %v", revoked, err)
	}
	if _, err := RevokeOverride(ctx, pool, grant.ID, admin, now()); !errors.Is(err, ErrAlreadyRevoked) {
		t.Fatalf("second revoke: %v", err)
	}
	if _, err := RevokeOverride(ctx, pool, uuid.NewString(), admin, now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown revoke: %v", err)
	}
	if _, err := RevokeOverride(ctx, pool, "not-a-uuid", admin, now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("bad id revoke: %v", err)
	}
	svc.Invalidate(user)
	if e, _ := svc.For(ctx, user); e.Plan != Free {
		t.Fatalf("after revoke: %+v", e)
	}

	all, err := Overrides(ctx, pool, user)
	if err != nil || len(all) != 2 || all[0].ID != grant.ID || all[1].ID != trial.ID {
		t.Fatalf("list: %+v %v", all, err)
	}

	if _, err := CreateOverride(ctx, pool, NewOverride{UserID: uuid.NewString(), Kind: KindGrant, Plan: Pro, Reason: "x"}, now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown user: %v", err)
	}
	if _, err := CreateOverride(ctx, pool, NewOverride{UserID: user, Kind: KindGrant, Plan: Pro}, now()); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no reason: %v", err)
	}

	// ForMany: one query for several users, an unknown one gets the default.
	other := newUser(t, ctx, pool)
	if _, err := CreateOverride(ctx, pool, NewOverride{UserID: other, Kind: KindGrant, Plan: Pro, Reason: "x"}, now()); err != nil {
		t.Fatal(err)
	}
	m, err := svc.ForMany(ctx, []string{user, other, uuid.NewString()})
	if err != nil || len(m) != 3 || m[other].Plan != Pro || m[user].Plan != Free {
		t.Fatalf("many: %+v %v", m, err)
	}

	// Deleting the user removes the overrides (ON DELETE CASCADE).
	if _, err := pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, other); err != nil {
		t.Fatal(err)
	}
	if all, _ := Overrides(ctx, pool, other); len(all) != 0 {
		t.Fatalf("cascade: %+v", all)
	}
}
