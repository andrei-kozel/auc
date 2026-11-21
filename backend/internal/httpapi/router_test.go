package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/platform/obs"
	"auc/backend/internal/saves"
)

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

// lines returns the JSON log records.
func (l *logBuffer) lines(t *testing.T) []map[string]any {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []map[string]any
	for line := range strings.SplitSeq(strings.TrimSpace(l.b.String()), "\n") {
		if line == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

type routerFixture struct {
	handler http.Handler
	logs    *logBuffer
	metrics *obs.Metrics
}

func newRouterFixture(t *testing.T, mod func(*Deps)) *routerFixture {
	t.Helper()
	logs := &logBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	metrics := obs.New("test", []string{"api"})
	d := Deps{
		Logger: logger,
		Config: config.Config{
			Version: "v1", InstanceID: "host-secret-name", MaxBodyBytes: 1 << 16,
			AllowedOrigins: []string{"https://auc.example"},
		},
		Auth:          &auth.Handler{Logger: logger},
		Sessions:      auth.NewSessions(auth.NewStore(nil), auth.SessionOptions{}),
		Metrics:       metrics,
		PublicLimiter: httpx.NewIPLimiter(1000, 1000),
		APILimiter:    httpx.NewIPLimiter(1000, 1000),
	}
	if mod != nil {
		mod(&d)
	}
	return &routerFixture{handler: NewRouter(d), logs: logs, metrics: metrics}
}

func (f *routerFixture) do(method, target string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.RemoteAddr = "203.0.113.9:4444"
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, r)
	return rec
}

func scrape(t *testing.T, m *obs.Metrics) string {
	t.Helper()
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	return rec.Body.String()
}

// TestPanicIsLoggedWithRequestIDAndCounted: Recover sits inside WithRequestID and the
// access log, so a panic gets a request id, an access-log line and a 5xx metric.
func TestPanicIsLoggedWithRequestIDAndCounted(t *testing.T) {
	f := newRouterFixture(t, func(d *Deps) {
		d.WS = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") })
	})
	rec := f.do("GET", "/ws")
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	id := rec.Header().Get("X-Request-Id")
	if id == "" {
		t.Fatal("500 response without X-Request-Id")
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("security headers missing on the 500")
	}
	var panicked, accessed bool
	for _, l := range f.logs.lines(t) {
		switch l["msg"] {
		case "panic in handler":
			panicked = true
			if l["request_id"] != id {
				t.Errorf("panic log request_id = %v, want %s", l["request_id"], id)
			}
			if s, _ := l["stack"].(string); !strings.Contains(s, "goroutine") {
				t.Errorf("panic log has no stack trace: %v", l)
			}
		case "http request":
			accessed = true
			if l["request_id"] != id || l["status"] != float64(500) {
				t.Errorf("access log = %v, want request_id %s and status 500", l, id)
			}
		}
	}
	if !panicked || !accessed {
		t.Fatalf("panic logged %v, access logged %v:\n%v", panicked, accessed, f.logs.lines(t))
	}
	if body := scrape(t, f.metrics); !strings.Contains(body, `auc_http_requests_total{code="5xx",group="ws",method="GET"} 1`) {
		t.Errorf("5xx not counted:\n%s", body)
	}
}

func TestHealthEndpoints(t *testing.T) {
	draining := false
	f := newRouterFixture(t, func(d *Deps) { d.Draining = func() bool { return draining } })

	rec := f.do("GET", "/healthz")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("healthz: %d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if strings.Contains(rec.Body.String(), "host-secret-name") || strings.Contains(rec.Body.String(), "instance") {
		t.Errorf("healthz exposes the instance: %s", rec.Body)
	}

	rec = f.do("GET", "/readyz")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("readyz: %d, Cache-Control %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	draining = true
	rec = f.do("GET", "/readyz")
	var h dto.Health
	_ = json.Unmarshal(rec.Body.Bytes(), &h)
	if rec.Code != http.StatusServiceUnavailable || h.Status != "draining" || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("readyz while draining: %d %s", rec.Code, rec.Body)
	}
}

func TestReadyzUnavailableWhenDatabaseIsDown(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://auc:auc@127.0.0.1:1/auc?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	f := newRouterFixture(t, func(d *Deps) { d.Pool = pool })
	rec := f.do("GET", "/readyz")
	var h dto.Health
	_ = json.Unmarshal(rec.Body.Bytes(), &h)
	if rec.Code != http.StatusServiceUnavailable || h.Status != "unavailable" {
		t.Fatalf("readyz with the database down: %d %s", rec.Code, rec.Body)
	}
}

// TestUnmatchedRoutesAreRateLimitedAndNotLoggedRaw: unknown paths go through the public
// limiter and never reach the log verbatim.
func TestUnmatchedRoutesAreRateLimitedAndNotLoggedRaw(t *testing.T) {
	f := newRouterFixture(t, func(d *Deps) { d.PublicLimiter = httpx.NewIPLimiter(1, 2) })
	long := "/no/such/" + strings.Repeat("segment/", 500)
	for i, want := range []int{404, 404, 429} {
		if rec := f.do("GET", long); rec.Code != want {
			t.Fatalf("request %d: status %d, want %d", i, rec.Code, want)
		}
	}
	if rec := f.do("POST", "/api/whatever"); rec.Code != http.StatusTooManyRequests {
		t.Errorf("/api/ fallback shares the limit: status %d, want 429", rec.Code)
	}
	for _, l := range f.logs.lines(t) {
		if r, _ := l["route"].(string); strings.Contains(r, "segment") || len(r) > 32 {
			t.Errorf("unmatched path logged: %.100s", r)
		}
	}
}

func TestInternalRouter(t *testing.T) {
	logs := &logBuffer{}
	metrics := obs.New("test", nil)
	h := NewInternalRouter(slog.New(slog.NewJSONHandler(logs, nil)), "0123456789abcdef0123456789abcdef", metrics)

	r := httptest.NewRequest("POST", "/internal/x", strings.NewReader("{}"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("X-Request-Id") == "" {
		t.Fatalf("no secret: %d (request id %q), want 401", rec.Code, rec.Header().Get("X-Request-Id"))
	}
	r = httptest.NewRequest("GET", "/internal/x", nil)
	r.Header.Set("X-Internal-Secret", "0123456789abcdef0123456789abcdef")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("with secret: %d, want 404 (no internal routes yet)", rec.Code)
	}
	if n := len(logs.lines(t)); n != 2 {
		t.Errorf("%d access log lines, want 2", n)
	}
	body := scrape(t, metrics)
	for _, series := range []string{
		`auc_http_requests_total{code="4xx",group="internal",method="POST"} 1`,
		`auc_http_requests_total{code="4xx",group="internal",method="GET"} 1`,
	} {
		if !strings.Contains(body, series) {
			t.Errorf("metrics lack %s", series)
		}
	}

	// /internal/... probed on the public listener is not counted as internal traffic.
	f := newRouterFixture(t, nil)
	f.do("GET", "/internal/x")
	if body := scrape(t, f.metrics); strings.Contains(body, `group="internal"`) || !strings.Contains(body, `group="other"`) {
		t.Errorf("public /internal probe counted as internal:\n%s", body)
	}
}

// TestAccessLogNamesTheInnerRoute (QA BUG-15): routes behind the /api/v1 group's
// middleware are logged by their own pattern, not as "/api/v1/".
func TestAccessLogNamesTheInnerRoute(t *testing.T) {
	f := newRouterFixture(t, nil)
	f.do("GET", "/api/v1/me") // 401 without a session, still a matched route
	var routes []string
	for _, l := range f.logs.lines(t) {
		if r, ok := l["route"].(string); ok {
			routes = append(routes, r)
		}
	}
	if !slices.Contains(routes, "GET /api/v1/me") {
		t.Fatalf("routes logged = %v, want GET /api/v1/me", routes)
	}
}

// M1 review M14: /webhooks/* shares the public per-IP limit, so it cannot flood the logs.
func TestWebhooksAreRateLimited(t *testing.T) {
	f := newRouterFixture(t, func(d *Deps) { d.PublicLimiter = httpx.NewIPLimiter(1, 2) })
	for i, want := range []int{404, 404, 429} {
		if rec := f.do("POST", "/webhooks/twitch"); rec.Code != want {
			t.Fatalf("request %d: status %d, want %d", i, rec.Code, want)
		}
	}
}

// M1 review M15: login start and callback run without session middleware, so a session
// cookie is never looked up or touched there, and a database outage still ends in the
// /login error redirect instead of a JSON 503 on a top-level navigation.
func TestLoginRoutesDoNotTouchTheSession(t *testing.T) {
	// A pool that cannot connect: any session lookup fails.
	pool, err := pgxpool.New(context.Background(), "postgres://u:p@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	f := newRouterFixture(t, func(d *Deps) {
		d.Sessions = auth.NewSessions(auth.NewStore(pool), auth.SessionOptions{Logger: d.Logger})
	})
	for _, target := range []string{"/api/v1/auth/twitch/login?returnTo=/x", "/api/v1/auth/twitch/callback?code=c&state=s"} {
		r := httptest.NewRequest("GET", target, nil)
		r.RemoteAddr = "203.0.113.9:4444"
		r.AddCookie(&http.Cookie{Name: "auc_session", Value: "some-session-token"})
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, r)
		if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login?error=") {
			t.Errorf("%s: %d %q, want the /login error redirect", target, rec.Code, rec.Header().Get("Location"))
		}
		for _, c := range rec.Result().Cookies() {
			if c.Name == "auc_session" {
				t.Errorf("%s set the session cookie: %v", target, c)
			}
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control %q", target, rec.Header().Get("Cache-Control"))
		}
	}
	// The other /api/v1 routes still refuse with 503 when the session store is down.
	r := httptest.NewRequest("GET", "/api/v1/me", nil)
	r.AddCookie(&http.Cookie{Name: "auc_session", Value: "some-session-token"})
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, r)
	if rec.Code != http.StatusServiceUnavailable {
		t.Errorf("/api/v1/me with the store down: %d, want 503", rec.Code)
	}
}

// Router nit: the saves routes are mounted by Saves alone; the auction routes need Engine.
func TestSavesRoutesDoNotNeedTheEngine(t *testing.T) {
	f := newRouterFixture(t, func(d *Deps) { d.Saves = saves.NewStore(nil, nil) })
	if rec := f.do("GET", "/api/v1/saves"); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /api/v1/saves without the engine: %d, want 401 (mounted, needs a user)", rec.Code)
	}
	if rec := f.do("GET", "/api/v1/auctions/current"); rec.Code != http.StatusNotFound {
		t.Errorf("auction route without the engine: %d, want 404", rec.Code)
	}
}
