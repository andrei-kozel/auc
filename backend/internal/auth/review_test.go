package auth

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"auc/backend/internal/auth/authtest"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/crypto"
)

// M1 review L1 and the M0 auth tests: Exchange refuses an empty or different nonce and a
// wrong PKCE verifier, and accepts the right ones.
func TestExchangeChecksNonceAndVerifier(t *testing.T) {
	fake := authtest.New(t)
	p := NewOIDCProvider(TwitchConfig(fake.Issuer(), fake.ClientID, fake.ClientSecret, "http://localhost/cb", true))
	ctx := context.Background()
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	code := func(nonce, verifier string) string {
		t.Helper()
		target, err := p.AuthCodeURL(ctx, "state", nonce, verifier)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := noFollow.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		back, err := url.Parse(resp.Header.Get("Location"))
		if err != nil || back.Query().Get("code") == "" {
			t.Fatalf("authorize answered %d %q", resp.StatusCode, resp.Header.Get("Location"))
		}
		return back.Query().Get("code")
	}
	v := oauth2.GenerateVerifier()
	if _, err := p.Exchange(ctx, code("", v), "", v); err == nil {
		t.Error("an id_token without a nonce was accepted for an empty expected nonce")
	}
	if _, err := p.Exchange(ctx, code("nonce-a", v), "nonce-b", v); err == nil {
		t.Error("a nonce mismatch was accepted")
	}
	if _, err := p.Exchange(ctx, code("nonce-a", v), "nonce-a", oauth2.GenerateVerifier()); err == nil {
		t.Error("a wrong PKCE verifier was accepted")
	}
	id, err := p.Exchange(ctx, code("nonce-a", v), "nonce-a", v)
	if err != nil || id.Subject == "" {
		t.Fatalf("the right nonce and verifier: %+v, %v", id, err)
	}
}

// M0 auth tests: an expired or tampered login cookie ends in login_expired.
func TestCallbackRefusesExpiredOrTamperedLoginState(t *testing.T) {
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	h := &Handler{
		Logger: slog.New(slog.DiscardHandler), Keyring: crypto.NewEphemeralKeyring(), Provider: stubProvider("twitch"),
		Now: func() time.Time { return now },
	}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/v1/auth/twitch/login", nil)
	r.SetPathValue("provider", "twitch")
	h.LoginStart(rec, r)
	var login *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == h.loginCookieName() {
			login = c
		}
	}
	if login == nil {
		t.Fatal("no login cookie")
	}
	callback := func(c *http.Cookie) string {
		r := httptest.NewRequest("GET", "/api/v1/auth/twitch/callback?code=c&state=s", nil)
		r.SetPathValue("provider", "twitch")
		r.AddCookie(c)
		rec := httptest.NewRecorder()
		h.Callback(rec, r)
		return rec.Header().Get("Location")
	}
	// Within the TTL the state is read (and then refused for the wrong state value).
	if loc := callback(login); loc != "/login?error=login_failed" {
		t.Fatalf("fresh state → %q, want login_failed (state mismatch)", loc)
	}
	tampered := *login
	tampered.Value = login.Value[:len(login.Value)-2] + "AA"
	if loc := callback(&tampered); loc != "/login?error=login_expired" {
		t.Errorf("tampered cookie → %q", loc)
	}
	now = now.Add(loginStateTTL + time.Second)
	if loc := callback(login); loc != "/login?error=login_expired" {
		t.Errorf("expired cookie → %q", loc)
	}
}

// M1 review L2: reserved handles are answered without a query (the store is nil here).
func TestPublicStreamerAnswersReservedHandlesWithoutQuery(t *testing.T) {
	h := &Handler{}
	for _, handle := range []string{"admin", "webhooks", "settings"} {
		r := httptest.NewRequest("GET", "/api/public/s/x", nil)
		r.SetPathValue("handle", handle)
		rec := httptest.NewRecorder()
		h.PublicStreamer(rec, r)
		if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") == "" {
			t.Errorf("reserved %q → %d %v", handle, rec.Code, rec.Header())
		}
	}
}

// Auth nit: an invalid handle is echoed back bounded, not as sent.
func TestHandleAvailabilityBoundsTheEcho(t *testing.T) {
	h := &Handler{}
	r := httptest.NewRequest("GET", "/api/v1/handles/x", nil)
	r.SetPathValue("handle", strings.Repeat("ab-", 1000))
	rec := httptest.NewRecorder()
	h.HandleAvailability(rec, r)
	var out dto.HandleAvailability
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Available || out.Reason != string(HandleInvalid) || len([]rune(out.Handle)) > maxHandleEcho {
		t.Fatalf("answer = %+v", out)
	}
}

// failSessions makes session inserts and/or deletes fail (a trigger), like a database
// that refuses one statement.
func failSessions(t *testing.T, f *flow, op string, on bool) {
	t.Helper()
	ctx := context.Background()
	name := "fail_session_" + strings.ToLower(op)
	q := `DROP TRIGGER IF EXISTS ` + name + ` ON sessions`
	if on {
		q = `CREATE OR REPLACE FUNCTION fail_session() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
			CREATE TRIGGER ` + name + ` BEFORE ` + op + ` ON sessions FOR EACH ROW EXECUTE FUNCTION fail_session()`
	}
	if _, err := f.store.pool.Exec(ctx, q); err != nil {
		t.Fatal(err)
	}
}

func sessionCookie(t *testing.T, f *flow, resp *http.Response) *http.Cookie {
	t.Helper()
	got := sessionCookies(resp, f.sessions.CookieName())
	if len(got) > 1 {
		t.Fatalf("%d session Set-Cookies", len(got))
	}
	if len(got) == 0 {
		return nil
	}
	return got[0]
}

// M1 review L3: the callback clears the previous cookie only when that session really
// ended, and the old session's sockets close whenever the browser stops using it.
func TestCallbackWhenRevokeOrCreateFails(t *testing.T) {
	f := newFlow(t)
	b := f.browser()
	f.login(b, "/")
	first := f.sessionID(b)

	// The revoke fails but the new session is created: the browser switches, the old
	// session's sockets are closed.
	failSessions(t, f, "DELETE", true)
	resp := f.login(b, "/")
	if c := sessionCookie(t, f, resp); c == nil || c.Value == "" || resp.Header.Get("Location") != "/" {
		t.Fatalf("revoke failed: %q, cookie %v", resp.Header.Get("Location"), c)
	}
	second := f.sessionID(b)
	if ended, _ := f.calls(); second == first || !slices.Equal(ended, []string{first}) {
		t.Fatalf("revoke failed: ended %v (first %s, second %s)", ended, first, second)
	}
	failSessions(t, f, "DELETE", false)

	// The revoke works but the create fails: the cookie of the ended session is cleared.
	failSessions(t, f, "INSERT", true)
	resp = f.login(b, "/")
	c := sessionCookie(t, f, resp)
	if resp.Header.Get("Location") != "/login?error=login_failed" || c == nil || c.MaxAge >= 0 {
		t.Fatalf("create failed: %q, cookie %v", resp.Header.Get("Location"), c)
	}
	if ended, _ := f.calls(); !slices.Equal(ended, []string{first, second}) {
		t.Fatalf("create failed: ended %v", ended)
	}
	failSessions(t, f, "INSERT", false)

	// Both fail: the browser keeps its (still valid) session and cookie.
	other := f.browser()
	f.login(other, "/")
	third := f.sessionID(other)
	failSessions(t, f, "DELETE", true)
	failSessions(t, f, "INSERT", true)
	resp = f.login(other, "/")
	if c := sessionCookie(t, f, resp); resp.Header.Get("Location") != "/login?error=login_failed" || c != nil {
		t.Fatalf("both failed: %q, cookie %v", resp.Header.Get("Location"), c)
	}
	if ended, _ := f.calls(); slices.Contains(ended, third) {
		t.Fatalf("both failed: the kept session was ended: %v", ended)
	}
	if f.sessionID(other) != third {
		t.Fatal("both failed: the browser lost its session")
	}
}
