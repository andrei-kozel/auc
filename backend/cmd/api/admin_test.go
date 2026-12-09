package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/platform/db/dbtest"
)

// m5-design §7.1: grant and revoke both write an admin_audit row (admin_id NULL); revoke
// ends the user's admin sessions and keeps app sessions.
func TestAdminGrantRevokeAudit(t *testing.T) {
	url := dbtest.NewURL(t)
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ctx := context.Background()
	user := uuid.Must(uuid.NewV7()).String()
	for _, q := range []string{
		`INSERT INTO users (id) VALUES ($1)`,
		`INSERT INTO streamers (user_id, handle) VALUES ($1, 'demoted')`,
		`INSERT INTO sessions (token_hash, user_id, expires_at, kind) VALUES (sha256(convert_to(gen_random_uuid()::text, 'UTF8')), $1, now() + interval '1 hour', 'admin')`,
		`INSERT INTO sessions (token_hash, user_id, expires_at, kind) VALUES (sha256(convert_to(gen_random_uuid()::text, 'UTF8')), $1, now() + interval '1 hour', 'app')`,
	} {
		if _, err := pool.Exec(ctx, q, user); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_URL", url)
	t.Setenv("MIGRATE_ON_START", "false")
	var out, errOut bytes.Buffer
	if err := run([]string{"admin", "grant", "@demoted"}, &out, &errOut); err != nil {
		t.Fatalf("grant: %v (%s)", err, errOut.String())
	}
	if err := run([]string{"admin", "revoke", user}, &out, &errOut); err != nil {
		t.Fatalf("revoke: %v (%s)", err, errOut.String())
	}
	if !strings.Contains(out.String(), "no longer an admin") || !strings.Contains(errOut.String(), `"action":"admin.revoke"`) {
		t.Fatalf("output: %s / %s", out.String(), errOut.String())
	}
	var role string
	var admins, apps int
	if err := pool.QueryRow(ctx, `SELECT role, (SELECT count(*) FROM sessions WHERE user_id = $1 AND kind = 'admin'),
		(SELECT count(*) FROM sessions WHERE user_id = $1 AND kind = 'app') FROM users WHERE id = $1`, user).Scan(&role, &admins, &apps); err != nil {
		t.Fatal(err)
	}
	if role != "user" || admins != 0 || apps != 1 {
		t.Fatalf("role %s, admin sessions %d, app sessions %d", role, admins, apps)
	}
	rows, err := pool.Query(ctx, `SELECT action, admin_id IS NULL, target_kind, target_id, summary->>'after' FROM admin_audit ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action, kind, target, after string
		var cli bool
		if err := rows.Scan(&action, &cli, &kind, &target, &after); err != nil {
			t.Fatal(err)
		}
		if !cli || kind != "user" || target != user {
			t.Errorf("row %s: cli=%v %s %s", action, cli, kind, target)
		}
		got = append(got, action+":"+after)
	}
	if strings.Join(got, ",") != "admin.grant:admin,admin.revoke:user" {
		t.Fatalf("audit rows %v", got)
	}
	if err := run([]string{"admin", "revoke", "@nobody_here"}, &out, &errOut); err == nil {
		t.Fatal("unknown handle must fail")
	}
}
