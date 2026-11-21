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
	for _, key := range []string{"DATABASE_URL", "ENCRYPTION_KEY", "PUBLIC_BASE_URL", "TWITCH_CLIENT_ID"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("prod error does not mention %s: %v", key, err)
		}
	}
}

func TestProdAcceptsCompleteConfig(t *testing.T) {
	cfg, err := load(lookupFrom(map[string]string{
		"ENV":                  "prod",
		"DATABASE_URL":         "postgres://auc_app:x@db.internal:5432/auc?sslmode=verify-full",
		"ENCRYPTION_KEY":       "k1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=",
		"PUBLIC_BASE_URL":      "https://auc.example",
		"TWITCH_CLIENT_ID":     "id",
		"TWITCH_CLIENT_SECRET": "secret",
	}))
	if err != nil {
		t.Fatalf("load: %v", err)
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
