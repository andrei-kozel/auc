package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auth/authtest"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/realtime"
	"auc/backend/internal/twitch/twitchtest"
)

// The app is reached as http://auc.test; a custom dialer routes that host to the listener,
// so the public URL, cookies and Origin checks behave as in production.
const publicHost = "auc.test"

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type e2e struct {
	t      *testing.T
	app    *App
	dbURL  string
	oidc   *authtest.Provider
	logs   *syncBuffer
	client *http.Client
	cancel context.CancelFunc
	done   chan error
}

func startApp(t *testing.T) *e2e { return startAppWith(t, nil) }

// startAppWith is startApp with all of Twitch (the login, its API) served by fake; nil = a
// login-only provider.
func startAppWith(t *testing.T, fake *twitchtest.Fake) *e2e {
	t.Helper()
	dbURL := dbtest.NewURL(t)
	var oidc *authtest.Provider
	env := map[string]string{
		"ENV": "dev", "ROLES": "api,worker,ingest",
		"HTTP_ADDR": "127.0.0.1:0", "METRICS_ADDR": "127.0.0.1:0",
		"DATABASE_URL": dbURL, "PUBLIC_BASE_URL": "http://" + publicHost,
		"LOG_LEVEL": "debug", "SHUTDOWN_TIMEOUT": "10s",
	}
	if fake != nil {
		oidc = fake.OIDC()
		env["TWITCH_API_URL"] = fake.APIURL()
	} else {
		oidc = authtest.New(t)
	}
	env["TWITCH_CLIENT_ID"], env["TWITCH_CLIENT_SECRET"], env["TWITCH_ISSUER"] = oidc.ClientID, oidc.ClientSecret, oidc.Issuer()
	env["ENCRYPTION_KEY"], _ = crypto.GenerateKeySpec("k1")
	for k, v := range env {
		t.Setenv(k, v)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Version = "test-1"

	logs := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx, cancel := context.WithCancel(context.Background())
	a, err := New(ctx, cfg, logger)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() { done <- a.Serve(ctx, func() { close(ready) }) }()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("Serve: %v", err)
	}

	addr := a.Addr("http")
	jar, _ := cookiejar.New(nil)
	transport := &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
		if strings.HasPrefix(target, publicHost+":") {
			target = addr
		}
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}}
	client := &http.Client{
		Jar: jar, Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	e := &e2e{t: t, app: a, dbURL: dbURL, oidc: oidc, logs: logs, client: client, cancel: cancel, done: done}
	t.Cleanup(e.stop)
	return e
}

func (e *e2e) stop() {
	if e.cancel == nil {
		return
	}
	e.cancel()
	e.cancel = nil
	select {
	case err := <-e.done:
		if err != nil {
			e.t.Errorf("Serve returned %v", err)
		}
	case <-time.After(15 * time.Second):
		e.t.Error("app did not shut down")
	}
}

func (e *e2e) do(method, path string, body any, origin bool) *http.Response {
	e.t.Helper()
	target := path
	if !strings.HasPrefix(path, "http") {
		target = "http://" + publicHost + path
	}
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, target, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if origin {
		req.Header.Set("Origin", "http://"+publicHost)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	e.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func decode[T any](t *testing.T, resp *http.Response) T {
	t.Helper()
	var v T
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatalf("decode %T: %v", v, err)
	}
	return v
}

func wantStatus(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	if resp.StatusCode != want {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s: status %d, want %d; body %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, want, body)
	}
}

// login runs the whole code flow and returns where the app sent the browser at the end.
func (e *e2e) login(returnTo string) string {
	e.t.Helper()
	resp := e.do("GET", "/api/v1/auth/twitch/login?returnTo="+url.QueryEscape(returnTo), nil, false)
	wantStatus(e.t, resp, http.StatusFound)
	resp = e.do("GET", resp.Header.Get("Location"), nil, false) // provider consents at once
	wantStatus(e.t, resp, http.StatusFound)
	resp = e.do("GET", resp.Header.Get("Location"), nil, false) // our callback
	wantStatus(e.t, resp, http.StatusSeeOther)
	return resp.Header.Get("Location")
}

func (e *e2e) dialWS() (*websocket.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws://"+publicHost+"/ws", &websocket.DialOptions{
		HTTPClient: e.client,
		HTTPHeader: http.Header{"Origin": {"http://" + publicHost}},
	})
	return c, err
}

func readWS(t *testing.T, c *websocket.Conn) realtime.ServerMessage {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var m realtime.ServerMessage
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("ws frame %q: %v", data, err)
	}
	return m
}

func closeCode(t *testing.T, c *websocket.Conn) websocket.StatusCode {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			var ce websocket.CloseError
			if errors.As(err, &ce) {
				return ce.Code
			}
			t.Fatalf("ws ended without a close frame: %v", err)
		}
	}
}

func TestEndToEndLoginHandleAndLogout(t *testing.T) {
	e := startApp(t)

	// Health and readiness.
	health := decode[dto.Health](t, e.do("GET", "/healthz", nil, false))
	if health.Version != "test-1" {
		t.Errorf("healthz version = %q", health.Version)
	}
	wantStatus(t, e.do("GET", "/readyz", nil, false), http.StatusOK)

	// Anonymous.
	wantStatus(t, e.do("GET", "/api/v1/me", nil, false), http.StatusUnauthorized)
	if _, err := e.dialWS(); err == nil {
		t.Fatal("anonymous WebSocket accepted")
	}

	// Login: minimal scope, nonce, PKCE, and Twitch's claims parameter.
	if dest := e.login("/dashboard?tab=1"); dest != "/dashboard?tab=1" {
		t.Fatalf("after login the app redirected to %q", dest)
	}
	q := e.oidc.LastAuthorizeQuery()
	if q.Get("scope") != "openid" || q.Get("nonce") == "" || q.Get("code_challenge_method") != "S256" || !strings.Contains(q.Get("claims"), "preferred_username") {
		t.Errorf("authorize query = %v", q)
	}

	me := decode[dto.Me](t, e.do("GET", "/api/v1/me", nil, false))
	if me.User.DisplayName != "Cool_Streamer" || me.Streamer != nil || me.SuggestedHandle != "cool_streamer" {
		t.Fatalf("me = %+v", me)
	}

	// No email anywhere: not in any table, not in the logs (ADR-0011).
	assertNoEmailStored(t, e.dbURL)
	if strings.Contains(e.logs.String(), authtest.LeakedEmail) {
		t.Fatal("the provider's email reached the logs")
	}

	// Handle checks.
	for handle, reason := range map[string]string{"admin": "handle_reserved", "ab": "handle_invalid", "cool_streamer": ""} {
		av := decode[dto.HandleAvailability](t, e.do("GET", "/api/v1/handles/"+handle, nil, false))
		if av.Reason != reason || av.Available != (reason == "") {
			t.Errorf("handle %q: %+v, want reason %q", handle, av, reason)
		}
	}

	// CSRF: a state-changing request without our Origin is refused.
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, false), http.StatusForbidden)

	resp := e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: " Cool_Streamer "}, true)
	wantStatus(t, resp, http.StatusCreated)
	if me := decode[dto.Me](t, resp); me.Streamer == nil || me.Streamer.Handle != "cool_streamer" {
		t.Fatalf("after claiming, me = %+v", me)
	}
	resp = e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "another_one"}, true)
	wantStatus(t, resp, http.StatusConflict)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeHasHandle {
		t.Errorf("second claim code = %q", body.Code)
	}

	// Public page: cacheable, no cookies.
	resp = e.do("GET", "/api/public/s/cool_streamer", nil, false)
	wantStatus(t, resp, http.StatusOK)
	if resp.Header.Get("Set-Cookie") != "" || !strings.Contains(resp.Header.Get("Cache-Control"), "public") || resp.Header.Get("Cloudflare-CDN-Cache-Control") == "" {
		t.Errorf("public headers: %v", resp.Header)
	}
	if p := decode[dto.PublicStreamer](t, resp); p.DisplayName != "Cool_Streamer" {
		t.Errorf("public streamer = %+v", p)
	}
	wantStatus(t, e.do("GET", "/api/public/s/nobody_here", nil, false), http.StatusNotFound)

	// WebSocket with the session; subscriptions are not_found until auctions exist (M1).
	ws, err := e.dialWS()
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	if m := readWS(t, ws); m.Type != realtime.MsgHello {
		t.Fatalf("first ws message = %+v", m)
	}
	data, _ := json.Marshal(realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: "auction-1"})
	_ = ws.Write(context.Background(), websocket.MessageText, data)
	if m := readWS(t, ws); m.Type != realtime.MsgError || m.Code != realtime.ErrCodeAuctionNotFound {
		t.Fatalf("subscribe reply = %+v", m)
	}

	// Logout ends the session and closes the user's sockets with 4401.
	wantStatus(t, e.do("POST", "/api/v1/auth/logout", nil, true), http.StatusNoContent)
	if code := closeCode(t, ws); code != realtime.CloseUnauthorized {
		t.Fatalf("socket close code after logout = %d, want 4401", code)
	}
	wantStatus(t, e.do("GET", "/api/v1/me", nil, false), http.StatusUnauthorized)

	// Logging in again finds the same user, who already has the handle.
	e.login("/")
	if me := decode[dto.Me](t, e.do("GET", "/api/v1/me", nil, false)); me.Streamer == nil {
		t.Fatalf("second login lost the handle: %+v", me)
	}

	// Metrics are served on the internal listener.
	mresp, err := http.Get("http://" + e.app.Addr("metrics") + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer mresp.Body.Close()
	body, _ := io.ReadAll(mresp.Body)
	for _, series := range []string{"auc_http_requests_total", "auc_ws_connections", "auc_db_pool_max_conns", `auc_build_info{roles="api,worker,ingest",version="test-1"}`} {
		if !bytes.Contains(body, []byte(series)) {
			t.Errorf("metrics lack %s", series)
		}
	}
}

func TestLoginFailures(t *testing.T) {
	e := startApp(t)

	// The user cancels at Twitch.
	resp := e.do("GET", "/api/v1/auth/twitch/callback?error=access_denied&state=x", nil, false)
	if loc := resp.Header.Get("Location"); loc != "/login?error=login_cancelled" {
		t.Errorf("cancel → %q", loc)
	}
	// A callback with no login cookie (expired or from another browser).
	resp = e.do("GET", "/api/v1/auth/twitch/callback?code=x&state=y", nil, false)
	if loc := resp.Header.Get("Location"); loc != "/login?error=login_expired" {
		t.Errorf("no cookie → %q", loc)
	}
	// A forged state.
	resp = e.do("GET", "/api/v1/auth/twitch/login", nil, false)
	authorize, _ := url.Parse(resp.Header.Get("Location"))
	resp = e.do("GET", authorize.String(), nil, false)
	callback, _ := url.Parse(resp.Header.Get("Location"))
	cq := callback.Query()
	cq.Set("state", "forged")
	callback.RawQuery = cq.Encode()
	resp = e.do("GET", callback.String(), nil, false)
	if loc := resp.Header.Get("Location"); loc != "/login?error=login_failed" {
		t.Errorf("forged state → %q", loc)
	}
	// An open redirect attempt lands on "/".
	if dest := e.login("//evil.example/x"); dest != "/" {
		t.Errorf("returnTo //evil.example → %q", dest)
	}
	// An unknown provider.
	resp = e.do("GET", "/api/v1/auth/kick/login", nil, false)
	if loc := resp.Header.Get("Location"); loc != "/login?error=login_unavailable" {
		t.Errorf("unknown provider → %q", loc)
	}
}

func TestShutdownDrainsSockets(t *testing.T) {
	e := startApp(t)
	e.login("/")
	ws, err := e.dialWS()
	if err != nil {
		t.Fatal(err)
	}
	readWS(t, ws) // hello

	// Keep reading, as a browser does, so the close handshake completes at once.
	codes := make(chan websocket.StatusCode, 1)
	go func() { codes <- closeCode(t, ws) }()
	start := time.Now()
	e.stop()
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("shutdown took %v; the drain should not wait for timeouts", d)
	}
	if code := <-codes; code != realtime.CloseServiceRestart {
		t.Fatalf("close code on shutdown = %d, want 1012", code)
	}
	if !strings.Contains(e.logs.String(), `"step":"websockets"`) || !strings.Contains(e.logs.String(), `"step":"workers"`) {
		t.Errorf("drain steps not logged:\n%s", e.logs.String())
	}
}

// TestServeClosesStartedListenersWhenStartupFails: when a later listener cannot bind, the
// ones already bound are closed instead of leaking.
func TestServeClosesStartedListenersWhenStartupFails(t *testing.T) {
	dbURL := dbtest.NewURL(t)
	busy, err := net.Listen("tcp", "127.0.0.1:0") // METRICS_ADDR is taken
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	for k, v := range map[string]string{
		"ENV": "dev", "ROLES": "api", "HTTP_ADDR": "127.0.0.1:0", "METRICS_ADDR": busy.Addr().String(),
		"DATABASE_URL": dbURL, "PUBLIC_BASE_URL": "http://" + publicHost,
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Serve(context.Background()); err == nil || !strings.Contains(err.Error(), "listen metrics") {
		t.Fatalf("Serve = %v, want the metrics listen error", err)
	}
	addr := a.Addr("http") // bound before metrics failed
	if addr == "" {
		t.Fatal("http listener was never bound")
	}
	if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
		c.Close()
		t.Fatalf("http listener %s still accepts connections after the failed start", addr)
	}
}

func assertNoEmailStored(t *testing.T, dbURL string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`)
	if err != nil {
		t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range tables {
		var hits int
		// security: table names come from information_schema, quoted with Sanitize.
		q := `SELECT count(*) FROM ` + pgx.Identifier{table}.Sanitize() + ` t WHERE t::text ILIKE '%' || $1 || '%'`
		if err := conn.QueryRow(ctx, q, authtest.LeakedEmail).Scan(&hits); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		if hits > 0 {
			t.Errorf("table %s stores the provider's email", table)
		}
	}
}

func TestBurstIsAtLeastOne(t *testing.T) {
	for _, c := range []struct {
		rps, seconds float64
		want         int
	}{{0.2, 3, 1}, {0.4, 2, 1}, {0.5, 3, 2}, {10, 3, 30}} {
		if got := burst(c.rps, c.seconds); got != c.want {
			t.Errorf("burst(%v, %v) = %d, want %d", c.rps, c.seconds, got, c.want)
		}
	}
}
