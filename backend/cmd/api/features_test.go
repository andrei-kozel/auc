package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/platform/db/dbtest"
)

func TestFeaturesAndStarterTitles(t *testing.T) {
	url := dbtest.NewURL(t)
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	t.Setenv("DATABASE_URL", url)
	t.Setenv("MIGRATE_ON_START", "false")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"features"}, "ai: off\naiAutoRefund: off\n"},
		{[]string{"features", "set", "ai", "on"}, "ai: on\naiAutoRefund: off\n"},
		{[]string{"features", "set", "ai", "off"}, "ai: off\naiAutoRefund: off\n"},
		{[]string{"catalog", "starter"}, "1000 titles added\n"},
		{[]string{"catalog", "starter"}, "0 titles added\n"},
	} {
		var out, errOut bytes.Buffer
		if err := run(tc.args, &out, &errOut); err != nil || out.String() != tc.want {
			t.Errorf("%v: %q, %v (%s)", tc.args, out.String(), err, errOut.String())
		}
	}
	var audited int
	if err := pool.QueryRow(context.Background(), `SELECT count(*) FROM admin_audit WHERE action = 'feature.set' AND admin_id IS NULL`).Scan(&audited); err != nil || audited != 2 {
		t.Errorf("%d audit rows, %v", audited, err)
	}
}
