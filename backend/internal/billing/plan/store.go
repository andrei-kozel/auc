package plan

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"auc/backend/internal/platform/db"
)

// DB is what the store runs on: the pool, or a transaction (the admin writes an override and
// its audit row in one transaction, m5-design V6).
type DB interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Errors of the store.
var (
	ErrNotFound       = errors.New("plan: not found")
	ErrAlreadyRevoked = errors.New("plan: override already revoked")
	ErrInvalid        = errors.New("plan: invalid override")
)

// MaxReasonRunes bounds an override's (and a revocation's) reason.
const MaxReasonRunes = 500

// NewOverride is what an admin asks for (POST /admin/api/users/{id}/plan).
type NewOverride struct {
	UserID    string
	Kind      string
	Plan      Plan
	ExpiresAt *time.Time
	Reason    string
	CreatedBy string // the admin's user id
}

// Validate checks n against now: a known kind and plan, a reason of 1–500 runes, an end in
// the future. A trial is always of Pro and always ends (m5-design §7.4: "extend a trial" is a
// new trial with a later end).
func (n NewOverride) Validate(now time.Time) error {
	switch {
	case n.Kind != KindGrant && n.Kind != KindTrial:
		return fmt.Errorf("%w: kind must be grant or trial", ErrInvalid)
	case !n.Plan.Valid():
		return fmt.Errorf("%w: plan must be free or pro", ErrInvalid)
	case n.Kind == KindTrial && n.Plan != Pro:
		return fmt.Errorf("%w: a trial is of pro", ErrInvalid)
	case n.Kind == KindTrial && n.ExpiresAt == nil:
		return fmt.Errorf("%w: a trial needs expiresAt", ErrInvalid)
	case n.ExpiresAt != nil && !n.ExpiresAt.After(now):
		return fmt.Errorf("%w: expiresAt must be in the future", ErrInvalid)
	}
	return ValidateReason(n.Reason)
}

// ValidateReason checks an admin reason: 1–500 runes of valid UTF-8.
func ValidateReason(r string) error {
	if !utf8.ValidString(r) || r == "" || utf8.RuneCountInString(r) > MaxReasonRunes {
		return fmt.Errorf("%w: reason must be 1–%d characters", ErrInvalid, MaxReasonRunes)
	}
	return nil
}

const overrideColumns = `id::text, user_id::text, kind, plan, starts_at, expires_at, reason,
	COALESCE(created_by::text, ''), created_at, revoked_at, COALESCE(revoked_by::text, '')`

func scanOverride(row pgx.Row) (Override, error) {
	var o Override
	var p string
	err := row.Scan(&o.ID, &o.UserID, &o.Kind, &p, &o.StartsAt, &o.ExpiresAt, &o.Reason,
		&o.CreatedBy, &o.CreatedAt, &o.RevokedAt, &o.RevokedBy)
	o.Plan = Plan(p)
	return o, err
}

func collect(rows pgx.Rows, err error) ([]Override, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Override
	for rows.Next() {
		o, err := scanOverride(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// maxListed bounds the overrides the admin's user detail shows.
const maxListed = 100

// Overrides lists a user's overrides, revoked and expired included, newest first (≤ 100).
func Overrides(ctx context.Context, q DB, userID string) ([]Override, error) {
	out, err := collect(q.Query(ctx, `SELECT `+overrideColumns+` FROM plan_overrides
		WHERE user_id = $1 ORDER BY created_at DESC, id DESC LIMIT `+fmt.Sprint(maxListed), userID))
	if err != nil {
		return nil, fmt.Errorf("plan: list overrides: %w", err)
	}
	return out, nil
}

// ActiveOverrides loads all non-revoked, non-expired overrides for userID at now (uncapped),
// for computing effective entitlements inside a transaction alongside history displays.
func ActiveOverrides(ctx context.Context, q DB, userID string, now time.Time) ([]Override, error) {
	m, err := activeOverrides(ctx, q, []string{userID}, now)
	if err != nil {
		return nil, err
	}
	return m[userID], nil
}

// activeOverrides loads the overrides of userIDs that may be active at now or later: not
// revoked, not expired. Compute picks among them (starts_at is checked there).
func activeOverrides(ctx context.Context, q DB, userIDs []string, now time.Time) (map[string][]Override, error) {
	out, err := collect(q.Query(ctx, `SELECT `+overrideColumns+` FROM plan_overrides
		WHERE user_id = ANY($1::uuid[]) AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at > $2)`,
		userIDs, now))
	if err != nil {
		return nil, fmt.Errorf("plan: load overrides: %w", err)
	}
	m := make(map[string][]Override, len(userIDs))
	for _, o := range out {
		m[o.UserID] = append(m[o.UserID], o)
	}
	return m, nil
}

// CreateOverride inserts a validated override starting at now. ErrNotFound: no such user.
func CreateOverride(ctx context.Context, q DB, n NewOverride, now time.Time) (Override, error) {
	if err := n.Validate(now); err != nil {
		return Override{}, err
	}
	var createdBy *string
	if n.CreatedBy != "" {
		createdBy = &n.CreatedBy
	}
	o, err := scanOverride(q.QueryRow(ctx, `
		INSERT INTO plan_overrides (id, user_id, kind, plan, starts_at, expires_at, reason, created_by, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $5)
		RETURNING `+overrideColumns,
		uuid.Must(uuid.NewV7()).String(), n.UserID, n.Kind, string(n.Plan), now, n.ExpiresAt, n.Reason, createdBy))
	switch {
	case isForeignKeyViolation(err, "plan_overrides_user_id_fkey"):
		return Override{}, ErrNotFound
	case err != nil:
		return Override{}, fmt.Errorf("plan: create override: %w", err)
	}
	return o, nil
}

// RevokeOverride ends an override now. ErrNotFound: no such override; ErrAlreadyRevoked:
// revoked before (the row is returned as it is).
func RevokeOverride(ctx context.Context, q DB, id, by string, now time.Time) (Override, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Override{}, ErrNotFound
	}
	var revokedBy *string
	if by != "" {
		revokedBy = &by
	}
	o, err := scanOverride(q.QueryRow(ctx, `
		UPDATE plan_overrides SET revoked_at = $2, revoked_by = $3
		WHERE id = $1 AND revoked_at IS NULL RETURNING `+overrideColumns, id, now, revokedBy))
	if err == nil {
		return o, nil
	}
	if !db.IsNoRows(err) {
		return Override{}, fmt.Errorf("plan: revoke override: %w", err)
	}
	o, err = scanOverride(q.QueryRow(ctx, `SELECT `+overrideColumns+` FROM plan_overrides WHERE id = $1`, id))
	switch {
	case db.IsNoRows(err):
		return Override{}, ErrNotFound
	case err != nil:
		return Override{}, fmt.Errorf("plan: load override: %w", err)
	}
	return o, ErrAlreadyRevoked
}

func isForeignKeyViolation(err error, constraint string) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23503" && pgErr.ConstraintName == constraint
}
