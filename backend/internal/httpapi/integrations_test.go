package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auth"
	"auc/backend/internal/integrations"
	"auc/backend/internal/platform/httpx"
)

// fakeIntegrations answers every route with 299 and the method name.
type fakeIntegrations struct{}

func reply(name string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Handler", name)
		w.WriteHeader(299)
	}
}

func (fakeIntegrations) List(w http.ResponseWriter, r *http.Request)    { reply("List")(w, r) }
func (fakeIntegrations) Connect(w http.ResponseWriter, r *http.Request) { reply("Connect")(w, r) }
func (fakeIntegrations) Callback(w http.ResponseWriter, r *http.Request) {
	reply("Callback")(w, r)
}
func (fakeIntegrations) PutListening(w http.ResponseWriter, r *http.Request) {
	reply("PutListening")(w, r)
}
func (fakeIntegrations) Check(w http.ResponseWriter, r *http.Request) { reply("Check")(w, r) }
func (fakeIntegrations) Disconnect(w http.ResponseWriter, r *http.Request) {
	reply("Disconnect")(w, r)
}
func (fakeIntegrations) GetRewards(w http.ResponseWriter, r *http.Request) { reply("GetRewards")(w, r) }
func (fakeIntegrations) PutRewards(w http.ResponseWriter, r *http.Request) { reply("PutRewards")(w, r) }

// M3 routes: Connect and Callback reach the handler without a user (it redirects to /login
// itself); every other integration route needs one.
func TestIntegrationRoutesMounted(t *testing.T) {
	f := newRouterFixture(t, func(d *Deps) { d.Integrations = fakeIntegrations{} })
	var _ IntegrationHandlers = (*integrations.Handler)(nil) // D's handler fits the mount
	for _, c := range []struct{ method, path, handler string }{
		{"GET", "/api/v1/integrations/twitch/connect?returnTo=/settings", "Connect"},
		{"GET", "/api/v1/integrations/twitch/callback?code=x&state=y", "Callback"},
	} {
		if rec := f.do(c.method, c.path); rec.Code != 299 || rec.Header().Get("X-Handler") != c.handler {
			t.Errorf("%s %s: %d %q", c.method, c.path, rec.Code, rec.Header().Get("X-Handler"))
		}
	}
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/integrations"},
		{"GET", "/api/v1/integrations/twitch/rewards"},
	} {
		if rec := f.do(c.method, c.path); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a user: %d, want 401", c.method, c.path, rec.Code)
		}
	}
	// Unmounted without handlers.
	f = newRouterFixture(t, nil)
	if rec := f.do("GET", "/api/v1/integrations/twitch/connect"); rec.Code != http.StatusNotFound {
		t.Errorf("connect without handlers: %d, want 404", rec.Code)
	}
}

func TestPerUserLimit(t *testing.T) {
	l := httpx.NewKeyLimiter(time.Hour, 2)
	h := perUser(l, "id", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	mux := http.NewServeMux()
	mux.Handle("POST /a/{id}", h)
	call := func(user, id string) int {
		r := httptest.NewRequest("POST", "/a/"+id, nil)
		if user != "" {
			r = r.WithContext(auth.WithUser(context.Background(), auth.User{ID: user}))
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec.Code
	}
	for i, want := range []int{204, 204, 429} {
		if got := call("u1", "x"); got != want {
			t.Fatalf("u1/x request %d: %d, want %d", i, got, want)
		}
	}
	if call("u1", "y") != 204 || call("u2", "x") != 204 || call("", "x") != 204 {
		t.Fatal("another auction, another user or no user shares the bucket")
	}
}

// M1 review follow-up (m1 §12.1): POST /webhooks/twitch has its own chain without the
// public per-IP limiter and a 64 KiB body limit; other /webhooks/ paths keep the limiter.
func TestTwitchWebhookChain(t *testing.T) {
	var sizes []int
	var tooLarge bool
	f := newRouterFixture(t, func(d *Deps) {
		d.PublicLimiter = httpx.NewIPLimiter(1, 1)
		d.TwitchWebhook = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			b, err := io.ReadAll(r.Body)
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				tooLarge = true
				w.WriteHeader(http.StatusRequestEntityTooLarge)
				return
			}
			sizes = append(sizes, len(b))
			w.WriteHeader(204)
		})
	})
	post := func(body string) int {
		r := httptest.NewRequest("POST", "/webhooks/twitch", strings.NewReader(body))
		r.RemoteAddr = "203.0.113.9:4444"
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, r)
		return rec.Code
	}
	for i := range 5 {
		if code := post("{}"); code != 204 {
			t.Fatalf("webhook %d from one IP: %d, want 204 (no per-IP limit)", i, code)
		}
	}
	if code := post(strings.Repeat("x", 64<<10)); code != 204 {
		t.Fatalf("64 KiB body: %d", code)
	}
	if code := post(strings.Repeat("x", 64<<10+1)); code != 413 || !tooLarge {
		t.Fatalf("64 KiB + 1 body: %d", code)
	}
	if rec := f.do("POST", "/webhooks/paddle"); rec.Code != 404 {
		t.Fatalf("other webhook: %d", rec.Code)
	}
	if rec := f.do("POST", "/webhooks/paddle"); rec.Code != 429 {
		t.Fatalf("other webhook keeps the public limiter: %d", rec.Code)
	}
}

// §7.1: connect 5 per minute and rewards PUT burst 3 then 1 per 2 s, per user, on the
// mounted routes; a request without a user reaches Connect's own /login redirect unlimited.
func TestIntegrationRouteLimits(t *testing.T) {
	root, v1 := http.NewServeMux(), http.NewServeMux()
	mountIntegrations(root, v1, Deps{Integrations: fakeIntegrations{}})
	call := func(method, path, user string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		if user != "" {
			r = r.WithContext(auth.WithUser(context.Background(), auth.User{ID: user}))
		}
		rec := httptest.NewRecorder()
		v1.ServeHTTP(rec, r)
		return rec
	}
	for i := range 5 {
		if rec := call("GET", "/api/v1/integrations/twitch/connect", "u1"); rec.Code != 299 {
			t.Fatalf("connect %d: %d", i+1, rec.Code)
		}
	}
	if rec := call("GET", "/api/v1/integrations/twitch/connect", "u1"); rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("6th connect: %d %q", rec.Code, rec.Header().Get("Retry-After"))
	}
	if rec := call("GET", "/api/v1/integrations/twitch/connect", "u2"); rec.Code != 299 {
		t.Fatalf("another user's connect: %d", rec.Code)
	}
	for i := range 10 {
		if rec := call("GET", "/api/v1/integrations/twitch/connect", ""); rec.Code != 299 {
			t.Fatalf("connect without a user %d: %d (the handler redirects)", i, rec.Code)
		}
	}
	for i := range 3 {
		if rec := call("PUT", "/api/v1/integrations/twitch/rewards", "u1"); rec.Code != 299 {
			t.Fatalf("rewards PUT %d: %d", i+1, rec.Code)
		}
	}
	if rec := call("PUT", "/api/v1/integrations/twitch/rewards", "u1"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("4th rewards PUT: %d", rec.Code)
	}
	// Reading the rewards is not limited.
	for range 5 {
		if rec := call("GET", "/api/v1/integrations/twitch/rewards", "u1"); rec.Code != 299 {
			t.Fatalf("rewards GET: %d", rec.Code)
		}
	}
}
