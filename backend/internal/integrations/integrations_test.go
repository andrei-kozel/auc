package integrations

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"auc/backend/internal/auth"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

const testSecret = "integration-test-secret"

// fakeIngest records backfilled redemptions and answers OpenCount from a map.
type fakeIngest struct {
	mu       sync.Mutex
	inserted map[string]eventsub.RedemptionEvent
	open     map[string]int // reward id ("" = all) → count
}

func (f *fakeIngest) Insert(_ context.Context, _ Connection, ev eventsub.RedemptionEvent, _ []byte) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.inserted[ev.ID]; ok {
		return false, nil
	}
	f.inserted[ev.ID] = ev
	return true, nil
}

func (f *fakeIngest) OpenCount(_ context.Context, _ string, rewardID string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.open[rewardID], nil
}

func (f *fakeIngest) setOpen(rewardID string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.open[rewardID] = n
}

type env struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	fake   *twitchtest.Fake
	svc    *Service
	ingest *fakeIngest
	srv    *httptest.Server
	opts   Options

	mu      sync.Mutex
	changes []string // streamer ids from OnChange
	userID  string   // the streamer (logs in as fake's default user)
}

// newEnv starts a fake Twitch (auto-verifying subscriptions), a fresh database with one
// streamer whose Twitch login is the fake's default user, and the service behind a test
// server that attaches that user to every request (X-Test-User: none removes it).
func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, twitchtest.Options{AutoVerify: true})
}

// newEnvWith is newEnv with the fake's options.
func newEnvWith(t *testing.T, fo twitchtest.Options) *env {
	t.Helper()
	e := &env{t: t, ctx: context.Background(), pool: dbtest.New(t), fake: twitchtest.New(t, fo),
		ingest: &fakeIngest{inserted: map[string]eventsub.RedemptionEvent{}, open: map[string]int{}}}
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(sink.Close)
	e.userID = e.addStreamer(twitchtest.DefaultUserID, "cool_streamer", true)

	mux := http.NewServeMux()
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Test-User") != "none" {
			id := e.userID
			if h := r.Header.Get("X-Test-User"); h != "" {
				id = h
			}
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: id}))
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(e.srv.Close)

	jobs, err := river.NewClient(riverpgxv5.New(e.pool), &river.Config{Logger: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	e.opts = Options{
		Pool: e.pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Keyring: crypto.NewEphemeralKeyring(),
		ClientID: e.fake.ClientID, ClientSecret: e.fake.ClientSecret, Issuer: e.fake.Issuer(), APIURL: e.fake.APIURL(),
		PKCE: true, PublicBaseURL: e.srv.URL, EventSubCallbackURL: sink.URL + "/webhooks/twitch",
		EventSubSecrets: []string{testSecret},
		// Tests save and connect in quick succession; TestRateLimits checks the real limits.
		ConnectLimit: httpx.NewKeyLimiter(time.Millisecond, 1000), RewardsLimit: httpx.NewKeyLimiter(time.Millisecond, 1000),
		CheckLimit: httpx.NewKeyLimiter(time.Millisecond, 1000), ListeningLimit: httpx.NewKeyLimiter(time.Millisecond, 1000),
		OnChange: func(streamerID string, _ int) {
			e.mu.Lock()
			e.changes = append(e.changes, streamerID)
			e.mu.Unlock()
		},
	}
	e.svc = e.newService(jobs)
	h := e.svc.Handler()
	mux.HandleFunc("GET /api/v1/integrations", h.List)
	mux.HandleFunc("GET /api/v1/integrations/twitch/connect", h.Connect)
	mux.HandleFunc("GET /api/v1/integrations/twitch/callback", h.Callback)
	mux.HandleFunc("PUT /api/v1/integrations/twitch/listening", h.PutListening)
	mux.HandleFunc("POST /api/v1/integrations/twitch/check", h.Check)
	mux.HandleFunc("DELETE /api/v1/integrations/twitch", h.Disconnect)
	mux.HandleFunc("GET /api/v1/integrations/twitch/rewards", h.GetRewards)
	mux.HandleFunc("PUT /api/v1/integrations/twitch/rewards", h.PutRewards)
	return e
}

// newService builds another Service on the same database and keyring (a second instance).
func (e *env) newService(jobs *river.Client[pgx.Tx]) *Service {
	e.t.Helper()
	s, err := New(e.opts)
	if err != nil {
		e.t.Fatal(err)
	}
	s.SetIngest(e.ingest)
	s.SetJobs(jobs)
	return s
}

func (e *env) addStreamer(twitchID, handle string, streamer bool) string {
	e.t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	qs := []string{
		`INSERT INTO users (id) VALUES ($1)`,
		`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', '` + twitchID + `', $1, 'x')`,
	}
	if streamer {
		qs = append(qs, `INSERT INTO streamers (user_id, handle) VALUES ($1, '`+handle+`')`)
	}
	for _, q := range qs {
		if _, err := e.pool.Exec(e.ctx, q, id); err != nil {
			e.t.Fatal(err)
		}
	}
	return id
}

// browser does not follow redirects and keeps cookies.
func (e *env) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (e *env) get(c *http.Client, target string, hdr ...string) *http.Response {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

// connectFlow runs connect → fake consent → callback and returns the final redirect.
func (e *env) connectFlow(hdr ...string) *url.URL {
	e.t.Helper()
	b := e.browser()
	resp := e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect?returnTo=/settings%23twitch", hdr...)
	if resp.StatusCode != http.StatusFound {
		e.t.Fatalf("connect status %d", resp.StatusCode)
	}
	resp = e.get(b, resp.Header.Get("Location")) // the fake's consent
	if resp.StatusCode != http.StatusFound {
		e.t.Fatalf("authorize status %d", resp.StatusCode)
	}
	resp = e.get(b, resp.Header.Get("Location"), hdr...) // our callback
	if resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("callback status %d", resp.StatusCode)
	}
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	return u
}

// connect connects the default streamer and runs the setup.
func (e *env) connect() conn {
	e.t.Helper()
	if u := e.connectFlow(); u.Query().Get("twitch") != "connected" {
		e.t.Fatalf("connect result %s", u)
	}
	c, err := e.svc.connByStreamer(e.ctx, e.pool, e.userID)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.svc.Setup(e.ctx, c.ID, false); err != nil {
		e.t.Fatal(err)
	}
	c, err = e.svc.connByID(e.ctx, e.pool, c.ID)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *env) conn() conn {
	e.t.Helper()
	c, err := e.svc.connByStreamer(e.ctx, e.pool, e.userID)
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

func (e *env) exec(q string, args ...any) {
	e.t.Helper()
	if _, err := e.pool.Exec(e.ctx, q, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) count(q string, args ...any) int {
	e.t.Helper()
	var n int
	if err := e.pool.QueryRow(e.ctx, q, args...).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func (e *env) jobs(kind string) int {
	return e.count(`SELECT count(*) FROM river_job WHERE kind = $1`, kind)
}

// fakeRewards maps title → reward on the fake for the default channel.
func (e *env) fakeRewards() map[string]twitchtest.Reward {
	out := map[string]twitchtest.Reward{}
	for _, r := range e.fake.Rewards(twitchtest.DefaultUserID) {
		out[r.Title] = r
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func contains(s, sub string) bool { return strings.Contains(s, sub) }

func ptr[T any](v T) *T { return &v }

func itoa(i int) string { return strconv.Itoa(i) }

func contextWithCancel(e *env) (context.Context, context.CancelFunc) {
	return context.WithCancel(e.ctx)
}
