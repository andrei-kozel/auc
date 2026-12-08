package config

import (
	"strings"
	"testing"
	"time"
)

func lookupFrom(m map[string]string) lookupFunc {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestLoadDevDefaults(t *testing.T) {
	cfg, err := load(lookupFrom(nil))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Env != EnvDev || cfg.IsProd() {
		t.Errorf("Env = %q, want dev", cfg.Env)
	}
	for _, r := range []Role{RoleAPI, RoleWorker, RoleIngest} {
		if !cfg.Has(r) {
			t.Errorf("default roles %v miss %q", cfg.Roles, r)
		}
	}
	if got, want := cfg.AllowedOrigins, []string{"http://localhost:5173"}; len(got) != 1 || got[0] != want[0] {
		t.Errorf("AllowedOrigins = %v, want %v", got, want)
	}
	if cfg.SecureCookies() {
		t.Error("SecureCookies() = true for an http dev URL")
	}
	if cfg.DrainDelay != 0 {
		t.Errorf("dev DrainDelay = %v, want 0", cfg.DrainDelay)
	}
	if cfg.ShutdownTimeout != 30*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 30s", cfg.ShutdownTimeout)
	}
}

func TestLoadReportsEveryInvalidVariable(t *testing.T) {
	_, err := load(lookupFrom(map[string]string{
		"ROLES":               "api,web",
		"SHUTDOWN_TIMEOUT":    "soon",
		"ALLOWED_ORIGINS":     "https://ok.example,ftp://bad",
		"TRUSTED_PROXY_CIDRS": "10.0.0.0/8,nope",
	}))
	if err == nil {
		t.Fatal("load succeeded with invalid variables")
	}
	for _, key := range []string{"ROLES", "SHUTDOWN_TIMEOUT", "ALLOWED_ORIGINS", "TRUSTED_PROXY_CIDRS"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestLoadParsesListsAndRoles(t *testing.T) {
	cfg, err := load(lookupFrom(map[string]string{
		"ROLES":               " worker , worker,ingest",
		"ALLOWED_ORIGINS":     "https://a.example/, https://b.example",
		"TRUSTED_PROXY_CIDRS": "10.1.2.3/8, ::1/128",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.Has(RoleAPI) || len(cfg.Roles) != 2 {
		t.Errorf("Roles = %v, want [worker ingest]", cfg.Roles)
	}
	if strings.Join(cfg.AllowedOrigins, " ") != "https://a.example https://b.example" {
		t.Errorf("AllowedOrigins = %v", cfg.AllowedOrigins)
	}
	if got := cfg.TrustedProxies[0].String(); got != "10.0.0.0/8" {
		t.Errorf("TrustedProxies[0] = %s, want masked 10.0.0.0/8", got)
	}
}

func TestProdRefusesDevDefaults(t *testing.T) {
	_, err := load(lookupFrom(map[string]string{"ENV": "prod"}))
	if err == nil {
		t.Fatal("prod started with development defaults")
	}
	for _, key := range []string{"DATABASE_URL", "ENCRYPTION_KEY", "PUBLIC_BASE_URL", "TWITCH_CLIENT_ID", "TWITCH_EVENTSUB_SECRET"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("prod error does not mention %s: %v", key, err)
		}
	}
}

func TestProdAcceptsCompleteConfig(t *testing.T) {
	cfg, err := load(lookupFrom(map[string]string{
		"ENV":                    "prod",
		"DATABASE_URL":           "postgres://auc_app:x@db.internal:5432/auc?sslmode=verify-full",
		"ENCRYPTION_KEY":         "k1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"PUBLIC_BASE_URL":        "https://auc.example",
		"TWITCH_CLIENT_ID":       "id",
		"TWITCH_CLIENT_SECRET":   "secret",
		"TWITCH_EVENTSUB_SECRET": "prod-eventsub-secret-1",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.TwitchEventSubCallbackURL != "https://auc.example/webhooks/twitch" {
		t.Errorf("TwitchEventSubCallbackURL = %q", cfg.TwitchEventSubCallbackURL)
	}
	if !cfg.SecureCookies() || cfg.DrainDelay != 3*time.Second {
		t.Errorf("SecureCookies=%v DrainDelay=%v, want true and 3s", cfg.SecureCookies(), cfg.DrainDelay)
	}
}

func TestProdRequiresVerifyFullTLS(t *testing.T) {
	_, err := load(lookupFrom(map[string]string{
		"ENV":          "prod",
		"DATABASE_URL": "postgres://auc_app:x@db.internal:5432/auc?sslmode=require",
	}))
	if err == nil || !strings.Contains(err.Error(), "verify-full") {
		t.Fatalf("err = %v, want a verify-full error", err)
	}
}

func TestInternalListenerNeedsSecret(t *testing.T) {
	_, err := load(lookupFrom(map[string]string{"INTERNAL_ADDR": "10.0.0.5:8081", "INTERNAL_SECRET": "short"}))
	if err == nil || !strings.Contains(err.Error(), "INTERNAL_SECRET") {
		t.Fatalf("err = %v, want INTERNAL_SECRET error", err)
	}
}

func TestAuctionLimits(t *testing.T) {
	cfg, err := load(lookupFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxBidsPerAuction != 10_000 || cfg.MaxLotsPerAuction != 2_000 {
		t.Errorf("defaults = %d bids, %d lots", cfg.MaxBidsPerAuction, cfg.MaxLotsPerAuction)
	}
	cfg, err = load(lookupFrom(map[string]string{"MAX_BIDS_PER_AUCTION": "20", "MAX_LOTS_PER_AUCTION": "10"}))
	if err != nil || cfg.MaxBidsPerAuction != 20 || cfg.MaxLotsPerAuction != 10 {
		t.Fatalf("lowered limits: %+v, %v", cfg, err)
	}
	_, err = load(lookupFrom(map[string]string{"MAX_BIDS_PER_AUCTION": "0", "MAX_LOTS_PER_AUCTION": "2001"}))
	if err == nil || !strings.Contains(err.Error(), "MAX_BIDS_PER_AUCTION") || !strings.Contains(err.Error(), "MAX_LOTS_PER_AUCTION") {
		t.Fatalf("out-of-range limits: err = %v", err)
	}
}

// M4 (m4-design §7.4): the moderator limit defaults to unlimited; invite links last 24 h and
// may be shortened in dev only.
func TestModeratorSettings(t *testing.T) {
	cfg, err := load(lookupFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.MaxModerators != 0 || cfg.InviteTTL != 24*time.Hour {
		t.Errorf("defaults = %d moderators, invite TTL %s", cfg.MaxModerators, cfg.InviteTTL)
	}
	cfg, err = load(lookupFrom(map[string]string{"MAX_MODERATORS": "1", "INVITE_TTL": "1m"}))
	if err != nil || cfg.MaxModerators != 1 || cfg.InviteTTL != time.Minute {
		t.Fatalf("QA values: %d, %s, %v", cfg.MaxModerators, cfg.InviteTTL, err)
	}
	for key, val := range map[string]string{
		"MAX_MODERATORS": "-1",
		"INVITE_TTL":     "25h",
	} {
		if _, err := load(lookupFrom(map[string]string{key: val})); err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%s=%s: err = %v", key, val, err)
		}
	}
	if _, err := load(lookupFrom(map[string]string{"INVITE_TTL": "0s"})); err == nil || !strings.Contains(err.Error(), "INVITE_TTL") {
		t.Errorf("INVITE_TTL=0s: err = %v", err)
	}
	if _, err := load(lookupFrom(prodEnv(map[string]string{"MAX_MODERATORS": "1"}))); err != nil {
		t.Errorf("prod with a moderator limit: %v", err)
	}
	if _, err := load(lookupFrom(prodEnv(map[string]string{"INVITE_TTL": "1h"}))); err == nil || !strings.Contains(err.Error(), "INVITE_TTL") {
		t.Errorf("prod with a shorter invite TTL: err = %v", err)
	}
	if _, err := load(lookupFrom(prodEnv(map[string]string{"INVITE_TTL": "24h"}))); err != nil {
		t.Errorf("prod with INVITE_TTL=24h: %v", err)
	}
}

func prodEnv(over map[string]string) map[string]string {
	m := map[string]string{
		"ENV":                    "prod",
		"DATABASE_URL":           "postgres://auc_app:x@db.internal:5432/auc?sslmode=verify-full",
		"ENCRYPTION_KEY":         "k1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"PUBLIC_BASE_URL":        "https://auc.example",
		"TWITCH_CLIENT_ID":       "id",
		"TWITCH_CLIENT_SECRET":   "secret",
		"TWITCH_EVENTSUB_SECRET": "prod-eventsub-secret-1",
	}
	for k, v := range over {
		m[k] = v
	}
	return m
}

// The TLS guard judges the connection string the way the driver parses it and fails closed.
func TestProdDatabaseTLS(t *testing.T) {
	for _, tc := range []struct {
		dsn string
		ok  bool
	}{
		{"postgres://auc_app:x@db.internal:5432/auc?sslmode=verify-full", true},
		{"host=db.internal user=auc_app password=x dbname=auc sslmode=verify-full", true},
		{"postgres://auc_app:x@db1.internal,db2.internal/auc?sslmode=verify-full", true},
		{"postgres://auc_app:x@db.internal/auc?sslmode=require", false},
		{"postgres://auc_app:x@db.internal/auc?sslmode=verify-ca", false}, // no host-name check
		{"postgres://auc_app:x@db.internal/auc?sslmode=prefer", false},    // plaintext fallback
		{"postgres://auc_app:x@db.internal/auc", false},                   // default is prefer
		{"postgres://auc_app:x@db.internal/auc?sslmode=disable", false},
		// pgx uses the last value of a repeated parameter.
		{"postgres://auc_app:x@db.internal/auc?sslmode=verify-full&sslmode=disable", false},
		// key=value DSNs that url.Parse cannot read: these used to skip the check.
		{"password=p%ss host=::1 user=auc dbname=auc sslmode=disable", false},
		{"password=p%ss host=db.internal user=auc dbname=auc sslmode=require", false},
		{"not a connection string at all ===", false},
	} {
		_, err := load(lookupFrom(prodEnv(map[string]string{"DATABASE_URL": tc.dsn})))
		if tc.ok && err != nil {
			t.Errorf("%q refused: %v", tc.dsn, err)
		}
		if !tc.ok && (err == nil || !strings.Contains(err.Error(), "DATABASE_URL")) {
			t.Errorf("%q accepted in prod (err = %v)", tc.dsn, err)
		}
	}
}

func TestProdDatabaseErrorHidesPassword(t *testing.T) {
	_, err := load(lookupFrom(prodEnv(map[string]string{"DATABASE_URL": "postgres://u:s3cr3t-pw@db.internal:notaport/auc"})))
	if err == nil {
		t.Fatal("invalid DATABASE_URL accepted")
	}
	if strings.Contains(err.Error(), "s3cr3t-pw") {
		t.Fatalf("error leaks the password: %v", err)
	}
}

func TestProdRefusals(t *testing.T) {
	for key, over := range map[string]map[string]string{
		"TWITCH_ISSUER":                {"TWITCH_ISSUER": "http://127.0.0.1:9999"},
		"ALLOWED_ORIGINS":              {"ALLOWED_ORIGINS": "https://auc.example,http://auc.example"},
		"PUBLIC_BASE_URL":              {"PUBLIC_BASE_URL": "http://auc.example"},
		"TWITCH_API_URL":               {"TWITCH_API_URL": "http://127.0.0.1:5556/helix"},
		"TWITCH_EVENTSUB_SECRET":       {"TWITCH_EVENTSUB_SECRET": "new-secret-123," + DevEventSubSecret},
		"TWITCH_EVENTSUB_CALLBACK_URL": {"TWITCH_EVENTSUB_CALLBACK_URL": "https://auc.example:8443/webhooks/twitch"},
	} {
		_, err := load(lookupFrom(prodEnv(over)))
		if err == nil || !strings.Contains(err.Error(), key) {
			t.Errorf("%v: err = %v, want a %s error", over, err, key)
		}
	}
}

func TestLoadRejectsBadValues(t *testing.T) {
	for key, val := range map[string][]string{
		"WS_MAX_CONNS":       {"0", "-1"},
		"WS_MAX_PER_IP":      {"0", "-5"},
		"RATE_PUBLIC_PER_IP": {"NaN", "Inf", "-Inf", "0", "-1"},
		"RATE_API_PER_IP":    {"nan", "+Inf", "0"},
		"PUBLIC_BASE_URL": {
			"ftp://auc.example", "https://user:pw@auc.example", "https://auc.example?x=1",
			"https://auc.example#top", "https://auc.example?", "auc.example",
		},
		"ALLOWED_ORIGINS": {",", " , "},
	} {
		for _, v := range val {
			_, err := load(lookupFrom(map[string]string{key: v}))
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q: err = %v, want a %s error", key, v, err, key)
			}
		}
	}
}

// M1 review L7 (the confirmed parts) and the DB_MAX_CONNS nit.
func TestLoadRefusesBadShutdownOriginsAndPoolSize(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"SHUTDOWN_TIMEOUT": {"SHUTDOWN_TIMEOUT": "0s"},
		"DRAIN_DELAY":      {"SHUTDOWN_TIMEOUT": "5s", "DRAIN_DELAY": "5s"},
		"DB_MAX_CONNS":     {"DB_MAX_CONNS": "4294967297"}, // wrapped to 1 as int32
	} {
		if _, err := load(lookupFrom(env)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := load(lookupFrom(map[string]string{"DRAIN_DELAY": "-1s"})); err == nil || !strings.Contains(err.Error(), "DRAIN_DELAY") {
		t.Errorf("negative DRAIN_DELAY: %v", err)
	}
	for _, o := range []string{"https://user:pw@a.example", "https://a.example?x=1", "https://a.example#f", "https://a.example?", "https:a.example"} {
		if _, err := load(lookupFrom(map[string]string{"ALLOWED_ORIGINS": o})); err == nil || !strings.Contains(err.Error(), "ALLOWED_ORIGINS") {
			t.Errorf("origin %q accepted: %v", o, err)
		}
	}
	// Follow-up 8: below the minimum a Twitch job cannot get its second connection.
	if _, err := load(lookupFrom(map[string]string{"DB_MAX_CONNS": "3"})); err == nil || !strings.Contains(err.Error(), "DB_MAX_CONNS") {
		t.Errorf("DB_MAX_CONNS=3: err = %v", err)
	}
	cfg, err := load(lookupFrom(map[string]string{"SHUTDOWN_TIMEOUT": "10s", "DRAIN_DELAY": "3s", "DB_MAX_CONNS": "4"}))
	if err != nil || cfg.DBMaxConns != 4 || cfg.DrainDelay != 3*time.Second {
		t.Fatalf("valid values: %+v, %v", cfg, err)
	}
}

// M3: the EventSub secrets, callback and API URL (m3-design §7.4).
func TestTwitchChannelPointsConfig(t *testing.T) {
	cfg, err := load(lookupFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.TwitchEventSubSecrets) != 1 || cfg.TwitchEventSubSecrets[0] != DevEventSubSecret {
		t.Errorf("dev secrets = %v", cfg.TwitchEventSubSecrets)
	}
	if cfg.TwitchEventSubCallbackURL != "http://localhost:5173/webhooks/twitch" || cfg.TwitchAPIURL != DefaultTwitchAPIURL {
		t.Errorf("callback %q, api %q", cfg.TwitchEventSubCallbackURL, cfg.TwitchAPIURL)
	}
	cfg, err = load(lookupFrom(map[string]string{
		"TWITCH_EVENTSUB_SECRET":       " new-secret-123 , old-secret-456 ",
		"TWITCH_EVENTSUB_CALLBACK_URL": "http://localhost:8080/webhooks/twitch",
		"TWITCH_API_URL":               "http://127.0.0.1:5556/helix/",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(cfg.TwitchEventSubSecrets, " ") != "new-secret-123 old-secret-456" {
		t.Errorf("secrets = %v", cfg.TwitchEventSubSecrets)
	}
	if cfg.TwitchAPIURL != "http://127.0.0.1:5556/helix" {
		t.Errorf("api = %q", cfg.TwitchAPIURL)
	}
	for _, bad := range []string{"short", strings.Repeat("x", 101), "has space inside", "ok-secret-123,", "ok-secret-123,caf\u00e9-secret"} {
		_, err := load(lookupFrom(map[string]string{"TWITCH_EVENTSUB_SECRET": bad}))
		if err == nil || !strings.Contains(err.Error(), "TWITCH_EVENTSUB_SECRET") {
			t.Errorf("secret %q: err = %v", bad, err)
		} else if strings.Contains(err.Error(), bad) && bad != "" {
			t.Errorf("error echoes the secret: %v", err)
		}
	}
	_, err = load(lookupFrom(map[string]string{"TWITCH_EVENTSUB_CALLBACK_URL": "ftp://x/webhooks/twitch"}))
	if err == nil || !strings.Contains(err.Error(), "TWITCH_EVENTSUB_CALLBACK_URL") {
		t.Errorf("bad callback: err = %v", err)
	}
	// M3 review L3: workers sign new subscriptions, so a worker-only prod process needs a real
	// secret too; an ingest-only one does not.
	if _, err := load(lookupFrom(prodEnv(map[string]string{"ROLES": "worker", "TWITCH_EVENTSUB_SECRET": ""}))); err == nil ||
		!strings.Contains(err.Error(), "TWITCH_EVENTSUB_SECRET") {
		t.Errorf("worker-only prod with the dev secret: %v", err)
	}
	if _, err := load(lookupFrom(prodEnv(map[string]string{"ROLES": "worker"}))); err != nil {
		t.Errorf("worker-only prod: %v", err)
	}
	if _, err := load(lookupFrom(prodEnv(map[string]string{"ROLES": "ingest", "TWITCH_EVENTSUB_SECRET": ""}))); err != nil {
		t.Errorf("ingest-only prod: %v", err)
	}
	if cfg, _ := load(lookupFrom(nil)); cfg.DBMaxConns != DefaultDBMaxConns {
		t.Errorf("DB_MAX_CONNS default = %d", cfg.DBMaxConns)
	}
	// M3 review M5: the worker role calls Twitch, so it needs the client credentials too.
	for _, key := range []string{"TWITCH_CLIENT_ID", "TWITCH_CLIENT_SECRET"} {
		if _, err := load(lookupFrom(prodEnv(map[string]string{"ROLES": "worker", key: ""}))); err == nil ||
			!strings.Contains(err.Error(), "TWITCH_CLIENT_ID") {
			t.Errorf("worker-only prod without %s: %v", key, err)
		}
	}
	if _, err := load(lookupFrom(prodEnv(map[string]string{"ROLES": "ingest", "TWITCH_CLIENT_ID": "", "TWITCH_CLIENT_SECRET": ""}))); err != nil {
		t.Errorf("ingest-only prod without Twitch credentials: %v", err)
	}
	// Nit: TWITCH_API_URL refuses a bare "?" and opaque URLs like the callback does.
	for _, bad := range []string{"http://127.0.0.1:5556/helix?", "https:api.twitch.tv/helix"} {
		if _, err := load(lookupFrom(map[string]string{"TWITCH_API_URL": bad})); err == nil || !strings.Contains(err.Error(), "TWITCH_API_URL") {
			t.Errorf("TWITCH_API_URL %q accepted: %v", bad, err)
		}
	}
}
