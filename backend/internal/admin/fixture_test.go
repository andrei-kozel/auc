package admin

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auth"
	"auc/backend/internal/auth/authtest"
	"auc/backend/internal/billing/plan"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi"
	"auc/backend/internal/jobs"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/platform/obs"
)

var _ httpapi.AdminHandlers = (*Handlers)(nil)

// fixture is the whole router with the real admin API on a test server whose address
// (127.0.0.1) is the admin host; the app host is "localhost". The admin logs in through a
// fake Twitch.
type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	srv      *httptest.Server
	oidc     *authtest.Provider
	sessions *auth.AdminSessions
	appSess  *auth.Sessions
	plans    *plan.Service
	handlers *Handlers
	live     *fakeLive
	clock    atomic.Int64 // offset from the real time
	origin   string
}

func (f *fixture) now() time.Time { return time.Now().Add(time.Duration(f.clock.Load())) }

func (f *fixture) advance(d time.Duration) { f.clock.Add(int64(d)) }

type fixtureOption func(*fixture, *httpapi.Deps)

func newFixture(t *testing.T, opts ...fixtureOption) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: dbtest.New(t), oidc: authtest.New(t)}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := auth.NewStore(f.pool)
	f.sessions = auth.NewAdminSessions(store, false, f.now, logger)
	f.appSess = auth.NewSessions(store, auth.SessionOptions{Logger: logger})
	f.plans = plan.NewService(f.pool, plan.Options{Default: plan.Free, MaxModerators: 5, Now: f.now})
	login := &auth.AdminLogin{Logger: logger, Store: store, Sessions: f.sessions, Keyring: crypto.NewEphemeralKeyring()}
	jobClient, err := jobs.NewInsertClient(f.pool, logger)
	if err != nil {
		t.Fatal(err)
	}
	f.live = &fakeLive{}
	f.handlers = New(Options{Pool: f.pool, Logger: logger, Plans: f.plans, Login: login, Sessions: f.sessions,
		Jobs: jobClient, Live: f.live})

	f.srv = httptest.NewUnstartedServer(nil)
	addr := f.srv.Listener.Addr().String()
	_, port, _ := strings.Cut(addr, ":")
	f.origin = "http://" + addr
	adminURL, _ := url.Parse(f.origin)
	cfg := config.Config{Version: "test", MaxBodyBytes: 64 << 10,
		PublicBaseURL:  &url.URL{Scheme: "http", Host: "localhost:" + port},
		AllowedOrigins: []string{"http://localhost:" + port},
		AdminBaseURL:   adminURL, PlanDefault: config.PlanFree}
	login.Provider = auth.NewOIDCProvider(auth.TwitchConfig(f.oidc.Issuer(), f.oidc.ClientID, f.oidc.ClientSecret,
		f.origin+"/admin/api/auth/callback", true))
	d := httpapi.Deps{Logger: logger, Config: cfg, Pool: f.pool,
		Auth: &auth.Handler{Logger: logger, Store: store, Sessions: f.appSess}, Sessions: f.appSess,
		Metrics: obs.New("test", []string{"api"}), PublicLimiter: httpx.NewIPLimiter(1000, 1000),
		APILimiter: httpx.NewIPLimiter(1000, 1000), RouteLimits: httpapi.NewRouteLimits(),
		Admin: f.handlers, AdminAuth: f.sessions.Attach}
	d.RouteLimits.Admin = httpx.NewKeyLimiter(time.Millisecond, 1000)
	for _, o := range opts {
		o(f, &d)
	}
	f.srv.Config.Handler = httpapi.NewRouter(d)
	f.srv.Start()
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// user creates a user with a Twitch login; handle "" = not a streamer; role "admin" or "user".
func (f *fixture) user(twitchID, name, handle, role string) string {
	f.t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	f.exec(`INSERT INTO users (id, role) VALUES ($1, $2)`, id, role)
	f.exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1, $2, $3)`, twitchID, id, name)
	if handle != "" {
		f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle)
	}
	return id
}

// browser is a client with a cookie jar that does not follow redirects.
func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// login runs the admin code flow as the Twitch account twitchID and returns the callback
// response's Location.
func (f *fixture) login(c *http.Client, twitchID, returnTo string) string {
	f.t.Helper()
	f.oidc.SetUser(twitchID, "someone")
	resp := f.do(c, "GET", "/admin/api/auth/login?returnTo="+url.QueryEscape(returnTo), nil)
	if resp.StatusCode != http.StatusFound {
		f.t.Fatalf("login start: %d", resp.StatusCode)
	}
	resp = f.do(c, "GET", resp.Header.Get("Location"), nil)
	resp = f.do(c, "GET", resp.Header.Get("Location"), nil)
	if resp.StatusCode != http.StatusSeeOther {
		f.t.Fatalf("callback: %d", resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

// admin logs in a fresh browser as an admin with Twitch id twitchID.
func (f *fixture) admin(twitchID string) *http.Client {
	f.t.Helper()
	c := browser()
	if loc := f.login(c, twitchID, "/"); loc != "/" {
		f.t.Fatalf("admin login → %q", loc)
	}
	return c
}

type response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

func (r response) code() string {
	var e struct{ Code string }
	_ = json.Unmarshal(r.Body, &e)
	return e.Code
}

func (r response) decode(t *testing.T, v any) {
	t.Helper()
	if err := json.Unmarshal(r.Body, v); err != nil {
		t.Fatalf("decode %s: %v", r.Body, err)
	}
}

// do sends a request (body marshalled to JSON when not nil) with the admin origin.
func (f *fixture) do(c *http.Client, method, target string, body any) response {
	f.t.Helper()
	if strings.HasPrefix(target, "/") {
		target = f.srv.URL + target
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, target, rd)
	if err != nil {
		f.t.Fatal(err)
	}
	if strings.HasPrefix(target, f.srv.URL) {
		req.Header.Set("Origin", f.origin)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return response{StatusCode: resp.StatusCode, Header: resp.Header, Body: b}
}

// auditRows returns "action target_kind target_id" of every audit row, oldest first.
func (f *fixture) auditRows() []string {
	f.t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT action || ' ' || target_kind || ' ' || target_id FROM admin_audit ORDER BY id`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			f.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}
