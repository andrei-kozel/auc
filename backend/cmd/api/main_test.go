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

// Bad subcommands are reported before the configuration is read, so a typo does not print a
// wall of configuration errors (or need a database).
func TestRunValidatesCommandBeforeConfig(t *testing.T) {
	t.Setenv("ENV", "broken") // would fail config.Load
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"serv"}, "unknown command"},
		{[]string{"migrate", "down"}, "usage: api migrate"},
		{[]string{"migrate", "up", "extra"}, "usage: api migrate"},
		{[]string{"admin"}, "usage: api admin grant"},
		{[]string{"admin", "demote", "@x"}, "usage: api admin grant|revoke"},
		{[]string{"admin", "revoke"}, "usage: api admin grant|revoke"},
		{[]string{"serve", "extra"}, "usage: api [serve]"},
		{[]string{"keygen", "k1", "extra"}, "usage: api keygen"},
		{[]string{"version", "extra"}, "usage: api version"},
		{[]string{"features", "set", "nope", "on"}, "usage: api features [set ai|aiAutoRefund on|off]"},
		{[]string{"features", "set", "ai"}, "usage: api features"},
		{[]string{"catalog"}, "usage: api catalog import [wikidata|steam]"},
		{[]string{"catalog", "drop"}, "usage: api catalog import"},
		{[]string{"catalog", "import", "imdb"}, "usage: api catalog import"},
		{[]string{"catalog", "import", "steam", "extra"}, "usage: api catalog import"},
	} {
		var out, errOut bytes.Buffer
		err := run(tc.args, &out, &errOut)
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "configuration") {
			t.Errorf("run(%v) = %v, want %q before any configuration error", tc.args, err, tc.want)
		}
	}
	var out bytes.Buffer
	if err := run([]string{"version"}, &out, &out); err != nil || strings.TrimSpace(out.String()) != version {
		t.Errorf("version: %q, %v", out.String(), err)
	}
	if err := run([]string{"migrate", "up"}, &out, &out); err == nil || !strings.Contains(err.Error(), "configuration") {
		t.Errorf("a valid command must still load the configuration: %v", err)
	}
}

// M1 review L6: the admin grant audit record is written even when LOG_LEVEL hides info.
func TestAdminGrantAuditIgnoresLogLevel(t *testing.T) {
	url := dbtest.NewURL(t)
	pool, err := pgxpool.New(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	user := uuid.Must(uuid.NewV7()).String()
	for _, q := range []string{`INSERT INTO users (id) VALUES ($1)`, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'audited')`} {
		if _, err := pool.Exec(context.Background(), q, user); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("DATABASE_URL", url)
	t.Setenv("LOG_LEVEL", "error")
	t.Setenv("MIGRATE_ON_START", "false")
	var out, errOut bytes.Buffer
	if err := run([]string{"admin", "grant", "@audited"}, &out, &errOut); err != nil {
		t.Fatalf("grant: %v (%s)", err, errOut.String())
	}
	if !strings.Contains(errOut.String(), `"msg":"audit: admin role granted"`) || !strings.Contains(errOut.String(), user) {
		t.Fatalf("no audit record at LOG_LEVEL=error:\n%s", errOut.String())
	}
}

// Without its setting a source is refused before any request goes out.
func TestCatalogImportNeedsSettings(t *testing.T) {
	t.Setenv("DATABASE_URL", dbtest.NewURL(t))
	t.Setenv("CATALOG_CONTACT_URL", "")
	t.Setenv("STEAM_API_KEY", "")
	for _, tc := range []struct{ source, setting string }{{"wikidata", "CATALOG_CONTACT_URL"}, {"steam", "STEAM_API_KEY"}} {
		var out, errOut bytes.Buffer
		err := run([]string{"catalog", "import", tc.source}, &out, &errOut)
		if err == nil || !strings.Contains(err.Error(), tc.setting) || out.Len() != 0 {
			t.Errorf("import %s: %v, printed %q, want an error naming %s", tc.source, err, out.String(), tc.setting)
		}
	}
}
