package auth

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/auth/authtest"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db/dbtest"
)

// flow runs the auth handlers behind a test server with a fake Twitch, mounted as the
// router mounts them (login without session middleware, logout without the sliding touch).
type flow struct {
	t        *testing.T
	store    *Store
	sessions *Sessions
	handler  *Handler
	oidc     *authtest.Provider
	srv      *httptest.Server

	mu           sync.Mutex
	endedSession []string
	loggedOut    []string
}

func newFlow(t *testing.T) *flow {
	t.Helper()
	f := &flow{t: t, store: NewStore(dbtest.New(t)), oidc: authtest.New(t)}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	f.sessions = NewSessions(f.store, SessionOptions{Logger: logger})
	f.handler = &Handler{
		Logger: logger, Store: f.store, Sessions: f.sessions, Keyring: crypto.NewEphemeralKeyring(),
		OnSessionEnd: func(id string) { f.mu.Lock(); f.endedSession = append(f.endedSession, id); f.mu.Unlock() },
		OnUserLogout: func(id string) { f.mu.Lock(); f.loggedOut = append(f.loggedOut, id); f.mu.Unlock() },
	}
	s, h := f.sessions, f.handler
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/auth/{provider}/login", http.HandlerFunc(h.LoginStart)) // no session middleware (M1 review M15)
	mux.Handle("GET /api/v1/auth/{provider}/callback", http.HandlerFunc(h.Callback))
	mux.Handle("POST /api/v1/auth/logout", s.AttachNoTouch(http.HandlerFunc(h.Logout)))
	mux.Handle("POST /api/v1/auth/logout-all", s.AttachNoTouch(RequireUser(http.HandlerFunc(h.LogoutAll))))
	mux.Handle("GET /api/v1/me", s.Attach(RequireUser(http.HandlerFunc(h.Me))))
	mux.Handle("POST /api/v1/me/handle", s.Attach(RequireUser(http.HandlerFunc(h.ClaimHandle))))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	h.Provider = NewOIDCProvider(TwitchConfig(f.oidc.Issuer(), f.oidc.ClientID, f.oidc.ClientSecret, f.srv.URL+"/api/v1/auth/twitch/callback", true))
	return f
}

// browser is a client with its own cookie jar that does not follow redirects.
func (f *flow) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (f *flow) do(c *http.Client, method, target string, body string) *http.Response {
	f.t.Helper()
	if strings.HasPrefix(target, "/") {
		target = f.srv.URL + target
	}
	req, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		f.t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { resp.Body.Close() })
	return resp
}

// login runs the whole code flow and returns the callback response.
func (f *flow) login(c *http.Client, returnTo string) *http.Response {
	f.t.Helper()
	resp := f.do(c, "GET", "/api/v1/auth/twitch/login?returnTo="+url.QueryEscape(returnTo), "")
	if resp.StatusCode != http.StatusFound {
		f.t.Fatalf("login start: %d", resp.StatusCode)
	}
	resp = f.do(c, "GET", resp.Header.Get("Location"), "") // the fake consents at once
	return f.do(c, "GET", resp.Header.Get("Location"), "")
}

func (f *flow) sessionID(c *http.Client) string {
	u, _ := url.Parse(f.srv.URL)
	for _, ck := range c.Jar.Cookies(u) {
		if ck.Name == f.sessions.CookieName() {
			return hex.EncodeToString(hashToken(ck.Value))
		}
	}
	return ""
}

func sessionCookies(resp *http.Response, name string) []*http.Cookie {
	var out []*http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == name {
			out = append(out, c)
		}
	}
	return out
}

func (f *flow) calls() (ended, loggedOut []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.endedSession), slices.Clone(f.loggedOut)
}

func TestCallbackReplacesSessionWithOneCookie(t *testing.T) {
	f := newFlow(t)
	b := f.browser()
	if resp := f.login(b, "/x"); resp.Header.Get("Location") != "/x" {
		t.Fatalf("first login → %d %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	first := f.sessionID(b)
	if first == "" {
		t.Fatal("no session after login")
	}

	// Logging in again in the same browser ends the previous session (fixation) and the
	// response sets the session cookie exactly once (RFC 6265 §4.1.1).
	resp := f.login(b, "/")
	if got := sessionCookies(resp, f.sessions.CookieName()); len(got) != 1 || got[0].Value == "" || got[0].MaxAge <= 0 {
		t.Fatalf("callback session Set-Cookies = %v, want exactly one new cookie", resp.Header.Values("Set-Cookie"))
	}
	second := f.sessionID(b)
	if second == "" || second == first {
		t.Fatalf("session not replaced: %q → %q", first, second)
	}
	ended, loggedOut := f.calls()
	if !slices.Equal(ended, []string{first}) || len(loggedOut) != 0 {
		t.Fatalf("OnSessionEnd = %v, OnUserLogout = %v; want [%s] and none", ended, loggedOut, first)
	}
	var n int
	if err := f.store.pool.QueryRow(context.Background(), `SELECT count(*) FROM sessions`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("%d session rows (err %v), want 1: the previous one must be deleted", n, err)
	}
}

func TestLogoutEndsOnlyThatSession(t *testing.T) {
	f := newFlow(t)
	laptop, phone := f.browser(), f.browser()
	f.login(laptop, "/")
	f.login(phone, "/")
	laptopID := f.sessionID(laptop)

	resp := f.do(laptop, "POST", "/api/v1/auth/logout", "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if got := sessionCookies(resp, f.sessions.CookieName()); len(got) != 1 || got[0].MaxAge >= 0 {
		t.Fatalf("logout Set-Cookies = %v, want one clearing cookie", resp.Header.Values("Set-Cookie"))
	}
	ended, loggedOut := f.calls()
	if !slices.Equal(ended, []string{laptopID}) || len(loggedOut) != 0 {
		t.Fatalf("OnSessionEnd = %v, OnUserLogout = %v; want [%s] and none", ended, loggedOut, laptopID)
	}
	if code := f.do(laptop, "GET", "/api/v1/me", "").StatusCode; code != http.StatusUnauthorized {
		t.Errorf("laptop /me after logout = %d, want 401", code)
	}
	if code := f.do(phone, "GET", "/api/v1/me", "").StatusCode; code != http.StatusOK {
		t.Errorf("phone /me after the laptop logged out = %d, want 200", code)
	}
}

func TestLogoutAllEndsEverySession(t *testing.T) {
	f := newFlow(t)
	laptop, phone := f.browser(), f.browser()
	f.login(laptop, "/")
	f.login(phone, "/")
	me := decodeBody[dto.Me](t, f.do(phone, "GET", "/api/v1/me", ""))

	resp := f.do(laptop, "POST", "/api/v1/auth/logout-all", "")
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("logout-all: %d", resp.StatusCode)
	}
	if got := sessionCookies(resp, f.sessions.CookieName()); len(got) != 1 || got[0].MaxAge >= 0 {
		t.Fatalf("logout-all Set-Cookies = %v, want one clearing cookie", resp.Header.Values("Set-Cookie"))
	}
	if _, loggedOut := f.calls(); !slices.Equal(loggedOut, []string{me.User.ID}) {
		t.Fatalf("OnUserLogout = %v, want [%s]", loggedOut, me.User.ID)
	}
	for name, c := range map[string]*http.Client{"laptop": laptop, "phone": phone} {
		if code := f.do(c, "GET", "/api/v1/me", "").StatusCode; code != http.StatusUnauthorized {
			t.Errorf("%s /me after logout-all = %d, want 401", name, code)
		}
	}
	var n int
	if err := f.store.pool.QueryRow(context.Background(), `SELECT count(*) FROM sessions`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d session rows left (err %v)", n, err)
	}
	if code := f.do(f.browser(), "POST", "/api/v1/auth/logout-all", "").StatusCode; code != http.StatusUnauthorized {
		t.Errorf("anonymous logout-all = %d, want 401", code)
	}
}

func TestLogoutKeepsCookieWhenTheStoreFails(t *testing.T) {
	f := newFlow(t)
	b := f.browser()
	f.login(b, "/")
	f.do(b, "GET", "/api/v1/me", "") // cached now
	f.store.pool.Close()

	// The cached session still identifies the user, but the delete fails: 503, and the
	// cookie stays so the client can retry.
	resp := f.do(b, "POST", "/api/v1/auth/logout", "")
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("logout with the database down = %d, want 503", resp.StatusCode)
	}
	if got := resp.Header.Values("Set-Cookie"); len(got) != 0 {
		t.Fatalf("logout failure still sent Set-Cookie: %v", got)
	}
	if ended, _ := f.calls(); len(ended) != 0 {
		t.Fatalf("OnSessionEnd ran although the session was not ended: %v", ended)
	}
}

func TestLoginRejectsEmptySubject(t *testing.T) {
	f := newFlow(t)
	f.oidc.SetUser("", "nobody")
	resp := f.login(f.browser(), "/")
	if loc := resp.Header.Get("Location"); loc != "/login?error=login_failed" {
		t.Fatalf("empty sub → %q, want login_failed", loc)
	}
	var n int
	if err := f.store.pool.QueryRow(context.Background(), `SELECT count(*) FROM users`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d users created (err %v), want 0", n, err)
	}
}

// TestCallbackCallsOnLogin: every successful login calls OnLogin once with the user, the
// provider and the provider's subject, after the session exists and before the redirect; a
// failed login does not call it, and a handler without the hook logs in as before.
func TestCallbackCallsOnLogin(t *testing.T) {
	type call struct{ userID, provider, subject string }
	f := newFlow(t)
	var (
		mu             sync.Mutex // the hook runs on the server's goroutine
		calls          []call
		sessionsAtCall = -1
	)
	f.handler.OnLogin = func(ctx context.Context, userID, provider, subject string) {
		var n int
		_ = f.store.pool.QueryRow(ctx, `SELECT count(*) FROM sessions WHERE user_id = $1`, userID).Scan(&n)
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, call{userID, provider, subject})
		sessionsAtCall = n
	}
	got := func() []call { mu.Lock(); defer mu.Unlock(); return slices.Clone(calls) }
	f.oidc.SetUser("777", "Bob")
	b := f.browser()
	if loc := f.login(b, "/x").Header.Get("Location"); loc != "/x" {
		t.Fatalf("login → %q, want /x", loc)
	}
	me := decodeMe(t, f.do(b, "GET", "/api/v1/me", ""))
	if c := got(); len(c) != 1 || c[0] != (call{me.User.ID, ProviderTwitch, "777"}) {
		t.Fatalf("OnLogin calls = %+v, want one for %s twitch 777", c, me.User.ID)
	}
	mu.Lock()
	n := sessionsAtCall
	mu.Unlock()
	if n != 1 {
		t.Fatalf("%d sessions when OnLogin ran, want the new one", n)
	}

	// Every login, not only the first (a pending grant the limit blocked activates later).
	f.login(f.browser(), "/")
	if c := got(); len(c) != 2 || c[1] != c[0] {
		t.Fatalf("second login: OnLogin calls = %+v", c)
	}

	f.oidc.SetUser("", "nobody")
	if loc := f.login(f.browser(), "/").Header.Get("Location"); loc != "/login?error=login_failed" {
		t.Fatalf("failed login → %q", loc)
	}
	if c := got(); len(c) != 2 {
		t.Fatalf("a failed login called OnLogin: %+v", c)
	}

	f.handler.OnLogin = nil
	f.oidc.SetUser("778", "Carol")
	if loc := f.login(f.browser(), "/y").Header.Get("Location"); loc != "/y" {
		t.Fatalf("login without a hook → %q, want /y", loc)
	}
}

func decodeMe(t *testing.T, resp *http.Response) dto.Me {
	t.Helper()
	var me dto.Me
	if err := json.NewDecoder(resp.Body).Decode(&me); err != nil || me.User.ID == "" {
		t.Fatalf("me: %+v, %v", me, err)
	}
	return me
}

func TestCallbackRejectsEmptyCode(t *testing.T) {
	f := newFlow(t)
	b := f.browser()
	resp := f.do(b, "GET", "/api/v1/auth/twitch/login", "")
	authorize, _ := url.Parse(resp.Header.Get("Location"))
	state := authorize.Query().Get("state")
	resp = f.do(b, "GET", "/api/v1/auth/twitch/callback?state="+url.QueryEscape(state), "")
	if loc := resp.Header.Get("Location"); loc != "/login?error=login_failed" {
		t.Fatalf("callback without code → %q, want login_failed", loc)
	}
}

func TestClaimHandleTaken(t *testing.T) {
	f := newFlow(t)
	alice, bob := f.browser(), f.browser()
	f.oidc.SetUser("1", "alice")
	f.login(alice, "/")
	f.oidc.SetUser("2", "bob")
	f.login(bob, "/")

	if code := f.do(alice, "POST", "/api/v1/me/handle", `{"handle":"wanted_name"}`).StatusCode; code != http.StatusCreated {
		t.Fatalf("first claim = %d", code)
	}
	resp := f.do(bob, "POST", "/api/v1/me/handle", `{"handle":"Wanted_Name"}`)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("second claim = %d, want 409", resp.StatusCode)
	}
	if body := decodeBody[dto.ErrorBody](t, resp); body.Code != dto.CodeHandleTaken {
		t.Errorf("code = %q, want %q", body.Code, dto.CodeHandleTaken)
	}
}

func TestLoginStateBoundToProvider(t *testing.T) {
	kr := crypto.NewEphemeralKeyring()
	twitch := &Handler{Keyring: kr, Provider: stubProvider("twitch")}
	kick := &Handler{Keyring: kr, Provider: stubProvider("kick")}
	raw, _ := json.Marshal(loginState{State: "s", Exp: time.Now().Add(time.Minute).Unix()})
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: twitch.loginCookieName(), Value: kr.SealString(string(raw), twitch.loginStateAAD())})
	if _, err := twitch.readLoginState(r); err != nil {
		t.Fatalf("own state rejected: %v", err)
	}
	if _, err := kick.readLoginState(r); err == nil {
		t.Fatal("a twitch login state was accepted by another provider's callback")
	}
}

func TestPublicStreamerAnswersOnlyCanonicalHandles(t *testing.T) {
	h := &Handler{} // the store is not reached for these
	for _, raw := range []string{"Cool_Streamer", "@cool_streamer", " cool_streamer", "cool_streamer%20"} {
		r := httptest.NewRequest("GET", "/api/public/s/x", nil)
		r.SetPathValue("handle", raw)
		rec := httptest.NewRecorder()
		h.PublicStreamer(rec, r)
		if rec.Code != http.StatusNotFound {
			t.Errorf("handle %q → %d, want 404", raw, rec.Code)
		}
	}
}

func TestHandlersRequireUser(t *testing.T) {
	h := &Handler{}
	for name, fn := range map[string]http.HandlerFunc{"Me": h.Me, "LogoutAll": h.LogoutAll, "ClaimHandle": h.ClaimHandle} {
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest("POST", "/", strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a user = %d, want 401", name, rec.Code)
		}
	}
}

type stubProvider string

func (p stubProvider) Name() string { return string(p) }
func (stubProvider) AuthCodeURL(context.Context, string, string, string) (string, error) {
	return "", nil
}
func (stubProvider) Exchange(context.Context, string, string, string) (Identity, error) {
	return Identity{}, nil
}

func decodeBody[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatalf("decode %T: %v", v, err)
	}
	return v
}

func TestClaimHandleBodyErrors(t *testing.T) {
	h := &Handler{}
	for _, tc := range []struct {
		body string
		want int
	}{
		{`{"handle":"` + strings.Repeat("a", 2048) + `"}`, http.StatusRequestEntityTooLarge},
		{`{"handle":`, http.StatusBadRequest},
	} {
		r := httptest.NewRequest("POST", "/api/v1/me/handle", strings.NewReader(tc.body))
		r = r.WithContext(WithUser(r.Context(), User{ID: "u"}))
		rec := httptest.NewRecorder()
		r.Body = http.MaxBytesReader(rec, r.Body, 1024) // what httpx.MaxBytes does
		h.ClaimHandle(rec, r)
		if rec.Code != tc.want {
			t.Errorf("body of %d bytes → %d, want %d", len(tc.body), rec.Code, tc.want)
		}
	}
}
