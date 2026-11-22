package httpapi

import (
	"context"
	"errors"
	"fmt"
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
	const x, y = "0193a000-0000-7000-8000-000000000001", "0193a000-0000-7000-8000-000000000002"
	for i, want := range []int{204, 204, 429} {
		if got := call("u1", x); got != want {
			t.Fatalf("u1/x request %d: %d, want %d", i, got, want)
		}
	}
	if call("u1", y) != 204 || call("u2", x) != 204 || call("", x) != 204 {
		t.Fatal("another auction, another user or no user shares the bucket")
	}
	// M3 review M4: ids that are not UUIDs share one bucket per user instead of each
	// allocating its own.
	before := l.Len()
	for i, want := range []int{204, 204, 429, 429} {
		if got := call("u3", fmt.Sprintf("junk-%d", i)); got != want {
			t.Fatalf("u3 junk request %d: %d, want %d", i, got, want)
		}
	}
	if n := l.Len(); n != before+1 {
		t.Fatalf("%d buckets after junk ids, want %d", n, before+1)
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
	// The form with a secret key id in the path (D's rotation) reaches the same chain.
	for i := range 5 {
		r := httptest.NewRequest("POST", "/webhooks/twitch/k2", strings.NewReader("{}"))
		r.RemoteAddr = "203.0.113.9:4444"
		rec := httptest.NewRecorder()
		f.handler.ServeHTTP(rec, r)
		if rec.Code != 204 {
			t.Fatalf("/webhooks/twitch/k2 %d: %d, want 204 (no per-IP limit)", i, rec.Code)
		}
	}
	if len(sizes) != 10 {
		t.Fatalf("%d requests reached the receiver, want 10", len(sizes))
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

// fakeRedemptions answers every redemptions route with 299.
type fakeRedemptions struct{}

func (fakeRedemptions) List(w http.ResponseWriter, r *http.Request)    { reply("List")(w, r) }
func (fakeRedemptions) Actions(w http.ResponseWriter, r *http.Request) { reply("Actions")(w, r) }
func (fakeRedemptions) Preview(w http.ResponseWriter, r *http.Request) { reply("Preview")(w, r) }
func (fakeRedemptions) Settle(w http.ResponseWriter, r *http.Request)  { reply("Settle")(w, r) }

// §7.1 and review L5: per-user limits on actions, settle (per auction) and the preview.
func TestRedemptionRouteLimits(t *testing.T) {
	root, v1 := http.NewServeMux(), http.NewServeMux()
	mountIntegrations(root, v1, Deps{Redemptions: fakeRedemptions{}})
	call := func(method, path string) int {
		r := httptest.NewRequest(method, path, nil).WithContext(auth.WithUser(context.Background(), auth.User{ID: "u1"}))
		rec := httptest.NewRecorder()
		v1.ServeHTTP(rec, r)
		return rec.Code
	}
	const a, b = "/api/v1/auctions/0190aaaa-0000-7000-8000-000000000001", "/api/v1/auctions/0190aaaa-0000-7000-8000-000000000002"
	for i := range 5 {
		if code := call("GET", a+"/redemptions"); code != 299 {
			t.Fatalf("preview %d: %d", i, code)
		}
	}
	if code := call("GET", a+"/redemptions"); code != http.StatusTooManyRequests {
		t.Fatalf("6th preview: %d", code)
	}
	if code := call("POST", a+"/redemptions/settle"); code != 299 {
		t.Fatalf("settle: %d", code)
	}
	if code := call("POST", a+"/redemptions/settle"); code != http.StatusTooManyRequests {
		t.Fatalf("second settle of one auction: %d", code)
	}
	if code := call("POST", b+"/redemptions/settle"); code != 299 {
		t.Fatalf("settle of another auction: %d", code)
	}
	for i := range 10 {
		if code := call("POST", "/api/v1/redemptions/actions"); code != 299 {
			t.Fatalf("action %d: %d", i, code)
		}
	}
	if code := call("POST", "/api/v1/redemptions/actions"); code != http.StatusTooManyRequests {
		t.Fatalf("11th action: %d", code)
	}
}
