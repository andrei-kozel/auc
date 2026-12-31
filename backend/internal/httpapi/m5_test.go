package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// m5Route is one M5 route (docs/architecture/m5-design.md §3, §5, §6, §7, §8), the handler
// method it reaches and who may call it: public (anonymous, /api/public), user (session),
// optional (session optional, /api/v1), admin (admin session on the admin host) or adminOpen
// (admin host, no session: login, callback, logout).
type m5Route struct {
	method, path, handler, access string
}

var m5Routes = []m5Route{
	{"GET", "/api/public/s/streamer_one/auctions?type=games", "Auctions", "public"},
	{"GET", "/api/public/s/streamer_one/auctions/" + testID, "Auction", "public"},
	{"GET", "/api/public/s/streamer_one/participants", "Participants", "public"},
	{"GET", "/api/public/s/streamer_one/lots?type=games", "Lots", "public"},
	{"GET", "/api/public/s/streamer_one/live", "Live", "public"},

	{"GET", "/api/v1/public-settings", "GetSettings", "user"},
	{"PUT", "/api/v1/public-settings", "PutSettings", "user"},
	{"PUT", "/api/v1/auctions/" + testID + "/visibility", "PutVisibility", "user"},
	{"GET", "/api/v1/public-redactions", "ListRedactions", "user"},
	{"POST", "/api/v1/public-redactions", "CreateRedaction", "user"},
	{"DELETE", "/api/v1/public-redactions/" + testID, "DeleteRedaction", "user"},

	{"GET", "/api/v1/dashboard/summary?from=2026-01-01T00:00:00Z&to=2026-02-01T00:00:00Z&tz=UTC", "Summary", "user"},
	{"GET", "/api/v1/dashboard/viewers", "Viewers", "user"},
	{"GET", "/api/v1/dashboard/lots?lotType=games", "Lots", "user"},
	{"GET", "/api/v1/dashboard/winners", "Winners", "user"},
	{"GET", "/api/v1/dashboard/viewers/search?q=vi", "SearchViewers", "user"},
	{"GET", "/api/v1/dashboard/viewers/" + testID, "Viewer", "user"},

	{"POST", "/api/v1/reports", "Create", "optional"},
	{"POST", "/api/v1/privacy-requests", "CreateRequest", "optional"},
	{"POST", "/api/v1/privacy-requests/status", "RequestStatus", "optional"},

	{"GET", "/admin/api/auth/login?returnTo=/users", "Login", "adminOpen"},
	{"GET", "/admin/api/auth/callback?code=x&state=y", "Callback", "adminOpen"},
	{"POST", "/admin/api/auth/logout", "Logout", "adminOpen"},
	{"GET", "/admin/api/me", "Me", "admin"},
	{"GET", "/admin/api/users?q=streamer", "Users", "admin"},
	{"GET", "/admin/api/users/" + testID, "User", "admin"},
	{"POST", "/admin/api/users/" + testID + "/plan", "GrantPlan", "admin"},
	{"POST", "/admin/api/plan-overrides/" + testID + "/revoke", "RevokeOverride", "admin"},
	{"POST", "/admin/api/users/" + testID + "/block", "Block", "admin"},
	{"POST", "/admin/api/users/" + testID + "/unblock", "Unblock", "admin"},
	{"GET", "/admin/api/reports?status=open", "Reports", "admin"},
	{"GET", "/admin/api/reports/" + testID + "?reveal=1", "Report", "admin"},
	{"POST", "/admin/api/reports/resolve", "ResolveReports", "admin"},
	{"GET", "/admin/api/participants?handle=streamer_one&nickname=x", "Participants", "admin"},
	{"GET", "/admin/api/privacy-requests?status=open", "PrivacyRequests", "admin"},
	{"GET", "/admin/api/privacy-requests/" + testID, "PrivacyRequest", "admin"},
	{"POST", "/admin/api/privacy-requests/" + testID + "/execute", "ExecutePrivacy", "admin"},
	{"POST", "/admin/api/privacy-requests/" + testID + "/reject", "RejectPrivacy", "admin"},
	{"GET", "/admin/api/privacy-requests/" + testID + "/export", "ExportPrivacy", "admin"},
	{"GET", "/admin/api/audit", "Audit", "admin"},
	{"GET", "/admin/api/features", "Features", "admin"},
	{"PUT", "/admin/api/features/ai", "SetFeature", "admin"},
	{"POST", "/admin/api/imports/steam/start", "StartImport", "admin"},
	{"POST", "/admin/api/imports/steam/stop", "StopImport", "admin"},
}

const (
	appHost     = "auc.example"
	appOrigin   = "https://auc.example"
	adminHost   = "admin.auc.example"
	adminOrigin = "https://admin.auc.example"
)

// m5Fixture is the whole router with the admin area on admin.auc.example. With handlers
// every M5 dependency is a fake; attach is the admin session middleware (nil: none).
func m5Fixture(t *testing.T, handlers bool, attach httpx.Middleware) *routerFixture {
	t.Helper()
	return newRouterFixture(t, func(d *Deps) {
		d.Config.PublicBaseURL = &url.URL{Scheme: "https", Host: appHost}
		d.Config.AdminBaseURL = &url.URL{Scheme: "https", Host: adminHost}
		d.Config.TurnstileSiteKey = config.TurnstileTestSiteKey
		d.AdminAuth = attach
		// The per-admin limit (10 per second, burst 10) has its own test.
		d.RouteLimits = NewRouteLimits()
		d.RouteLimits.Admin = httpx.NewKeyLimiter(time.Millisecond, 1000)
		if handlers {
			d.Public, d.PublicPage, d.Dashboard = fakeM5{}, fakeM5{}, fakeM5{}
			d.Reports, d.Privacy, d.Admin = fakeM5{}, fakeM5{}, fakeM5{}
			d.PublicLive = http.HandlerFunc(reply("Live"))
		}
	})
}

// as is an admin session middleware that attaches a user with the given role.
func as(role string) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: testID, Role: role})))
		})
	}
}

// request builds the request on the route's host with its origin (origin "-" sends none).
func (c m5Route) request(origin string) *http.Request {
	r := httptest.NewRequest(c.method, c.path, nil)
	r.RemoteAddr = "203.0.113.9:4444"
	r.Host = appHost
	if strings.HasPrefix(c.access, "admin") {
		r.Host = adminHost
	}
	switch {
	case origin == "-":
	case origin != "":
		r.Header.Set("Origin", origin)
	case r.Host == adminHost:
		r.Header.Set("Origin", adminOrigin)
	default:
		r.Header.Set("Origin", appOrigin)
	}
	return r
}

func serve(h http.Handler, r *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func isNotImplemented(rec *httptest.ResponseRecorder) bool {
	var body dto.ErrorBody
	return rec.Code == http.StatusNotImplemented && json.Unmarshal(rec.Body.Bytes(), &body) == nil && body.Code == dto.CodeNotImplemented
}

// Without a session: the public, report and privacy routes and the admin login, callback
// and logout reach their stubs (501); the streamer and dashboard routes answer 401, the other
// admin routes 401. Nothing is cacheable: the stubs say no-store too.
func TestM5RoutesWithoutASession(t *testing.T) {
	f := m5Fixture(t, false, nil)
	for _, c := range m5Routes {
		rec := serve(f.handler, c.request(""))
		switch c.access {
		case "public", "optional", "adminOpen":
			if !isNotImplemented(rec) {
				t.Errorf("%s %s: %d %s, want 501 not_implemented", c.method, c.path, rec.Code, rec.Body)
			}
		case "user", "admin":
			var body dto.ErrorBody
			if rec.Code != http.StatusUnauthorized || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Code != dto.CodeUnauthorized {
				t.Errorf("%s %s without a session: %d %s, want 401", c.method, c.path, rec.Code, rec.Body)
			}
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s %s: Cache-Control %q, want no-store", c.method, c.path, got)
		}
		if got := rec.Header().Get("Set-Cookie"); got != "" {
			t.Errorf("%s %s sets a cookie: %q", c.method, c.path, got)
		}
	}
	// A cookie sent to a public route is never read (no session middleware, no Set-Cookie).
	r := m5Routes[0].request("-")
	r.Header.Set("Cookie", "auc_session=x; __Host-auc_session=y")
	if rec := serve(f.handler, r); !isNotImplemented(rec) || rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("public route with a cookie: %d, Set-Cookie %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	// The privacy routes carry the status token in their bodies: no Referer to anywhere.
	for _, path := range []string{"/api/v1/privacy-requests", "/api/v1/privacy-requests/status"} {
		if got := serve(f.handler, m5Route{method: "POST", path: path}.request("")).Header().Get("Referrer-Policy"); got != "no-referrer" {
			t.Errorf("%s: Referrer-Policy %q", path, got)
		}
	}
	// Reports and privacy requests are POSTs under /api/v1, so the CSRF check applies; the
	// admin origin is not an app origin either.
	for _, origin := range []string{"https://evil.example", adminOrigin, "-"} {
		for _, path := range []string{"/api/v1/reports", "/api/v1/privacy-requests", "/api/v1/privacy-requests/status"} {
			if rec := serve(f.handler, m5Route{method: "POST", path: path}.request(origin)); rec.Code != http.StatusForbidden {
				t.Errorf("POST %s from origin %q: %d, want 403", path, origin, rec.Code)
			}
		}
	}
}

// Given handlers, every route reaches its method: the anonymous and admin ones through the
// whole router (an admin attached by the admin session middleware), the session ones through
// the mount functions with a user, as the M4 tests do.
func TestM5RoutesReachTheirHandlers(t *testing.T) {
	f := m5Fixture(t, true, as("admin"))
	withUser := func(d Deps, c m5Route) *httptest.ResponseRecorder {
		public, v1 := http.NewServeMux(), http.NewServeMux()
		mountPublic(public, v1, d)
		mountDashboard(v1, d, NewRouteLimits())
		return serve(v1, c.request("").WithContext(auth.WithUser(context.Background(), auth.User{ID: testID})))
	}
	for _, c := range m5Routes {
		if c.access == "user" {
			if rec := withUser(Deps{}, c); !isNotImplemented(rec) {
				t.Errorf("%s %s stub with a user: %d %s, want 501", c.method, c.path, rec.Code, rec.Body)
			}
			if rec := withUser(Deps{PublicPage: fakeM5{}, Dashboard: fakeM5{}}, c); rec.Code != 299 || rec.Header().Get("X-Handler") != c.handler {
				t.Errorf("%s %s: %d %q, want %s", c.method, c.path, rec.Code, rec.Header().Get("X-Handler"), c.handler)
			}
			continue
		}
		if rec := serve(f.handler, c.request("")); rec.Code != 299 || rec.Header().Get("X-Handler") != c.handler {
			t.Errorf("%s %s: %d %q, want %s", c.method, c.path, rec.Code, rec.Header().Get("X-Handler"), c.handler)
		}
	}
	// With an admin attached the stubs answer 501 (not 401).
	stubs := m5Fixture(t, false, as("admin"))
	for _, c := range m5Routes {
		if c.access == "admin" {
			if rec := serve(stubs.handler, c.request("")); !isNotImplemented(rec) {
				t.Errorf("%s %s stub as admin: %d %s, want 501", c.method, c.path, rec.Code, rec.Body)
			}
		}
	}
}

// The admin API answers only on the admin host, only to admins, and only from the admin
// origin; without ADMIN_BASE_URL it does not exist.
func TestAdminAreaHostAndAuth(t *testing.T) {
	me := m5Route{method: "GET", path: "/admin/api/me", access: "admin"}
	block := m5Route{method: "POST", path: "/admin/api/users/" + testID + "/block", access: "admin"}
	f := m5Fixture(t, false, as("admin"))

	if rec := serve(f.handler, me.request("")); !isNotImplemented(rec) || rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("admin on the admin host: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	r := me.request("")
	r.Host = "ADMIN.auc.example:443"
	if rec := serve(f.handler, r); !isNotImplemented(rec) {
		t.Errorf("admin host in upper case with a port: %d", rec.Code)
	}
	for _, host := range []string{appHost, "evil.example", "admin.auc.example.evil.example", ""} {
		r := me.request("")
		r.Host = host
		if rec := serve(f.handler, r); rec.Code != http.StatusNotFound {
			t.Errorf("admin API on host %q: %d, want 404", host, rec.Code)
		}
	}
	if rec := serve(f.handler, m5Route{method: "GET", path: "/admin/api/nope", access: "admin"}.request("")); rec.Code != http.StatusNotFound {
		t.Errorf("unknown admin route: %d, want 404", rec.Code)
	}
	// CSRF: only the admin origin may write; the app origin is refused.
	for _, origin := range []string{appOrigin, "https://evil.example", "-"} {
		if rec := serve(f.handler, block.request(origin)); rec.Code != http.StatusForbidden {
			t.Errorf("block from origin %q: %d, want 403", origin, rec.Code)
		}
	}
	if rec := serve(f.handler, block.request(adminOrigin)); !isNotImplemented(rec) {
		t.Errorf("block from the admin origin: %d", rec.Code)
	}
	// A non-admin user on an admin session is refused.
	if rec := serve(m5Fixture(t, false, as("user")).handler, me.request("")); rec.Code != http.StatusUnauthorized {
		t.Errorf("non-admin: %d, want 401", rec.Code)
	}
	// 10 requests per second per admin, burst 10.
	limited := newRouterFixture(t, func(d *Deps) {
		d.Config.AdminBaseURL = &url.URL{Scheme: "https", Host: adminHost}
		d.AdminAuth = as("admin")
	})
	for i := range 10 {
		if rec := serve(limited.handler, me.request("")); !isNotImplemented(rec) {
			t.Fatalf("admin request %d: %d", i+1, rec.Code)
		}
	}
	if rec := serve(limited.handler, me.request("")); rec.Code != http.StatusTooManyRequests {
		t.Errorf("11th admin request: %d, want 429", rec.Code)
	}
	// Without ADMIN_BASE_URL there is no admin API on any host.
	off := newRouterFixture(t, nil)
	for _, host := range []string{appHost, adminHost} {
		r := me.request("")
		r.Host = host
		if rec := serve(off.handler, r); rec.Code != http.StatusNotFound {
			t.Errorf("admin area off, host %s: %d, want 404", host, rec.Code)
		}
	}
	// The app's routes on the app host are unaffected.
	if rec := serve(f.handler, m5Route{method: "GET", path: "/api/v1/dashboard/summary", access: "user"}.request("")); rec.Code != http.StatusUnauthorized {
		t.Errorf("dashboard without a user: %d, want 401", rec.Code)
	}
}

// GET /api/public/config gives the forms the Turnstile site key: cacheable at the edge and
// purged with the deploy's "html" tag.
func TestPublicConfig(t *testing.T) {
	f := m5Fixture(t, false, nil)
	rec := f.do("GET", "/api/public/config")
	var body dto.PublicClientConfig
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.TurnstileSiteKey != config.TurnstileTestSiteKey {
		t.Fatalf("config: %d %s", rec.Code, rec.Body)
	}
	h := rec.Header()
	if h.Get("Cache-Control") != "public, max-age=300" || h.Get("Cloudflare-CDN-Cache-Control") != "max-age=3600" ||
		h.Get("Cache-Tag") != "html" || h.Get("Set-Cookie") != "" {
		t.Errorf("config headers: %v", h)
	}
}

// The dashboard limit (4 per second, burst 8) is per user.
func TestDashboardRateLimit(t *testing.T) {
	v1 := http.NewServeMux()
	mountDashboard(v1, Deps{Dashboard: fakeM5{}}, NewRouteLimits())
	get := func(user string) int {
		r := httptest.NewRequest("GET", "/api/v1/dashboard/summary", nil)
		return serve(v1, r.WithContext(auth.WithUser(context.Background(), auth.User{ID: user}))).Code
	}
	for i := range 8 {
		if code := get("a"); code != 299 {
			t.Fatalf("request %d: %d", i+1, code)
		}
	}
	if code := get("a"); code != http.StatusTooManyRequests {
		t.Errorf("9th request: %d, want 429", code)
	}
	if code := get("b"); code != 299 {
		t.Errorf("another user: %d", code)
	}
}

type fakeM5 struct{}

func (fakeM5) Auctions(w http.ResponseWriter, r *http.Request)        { reply("Auctions")(w, r) }
func (fakeM5) Auction(w http.ResponseWriter, r *http.Request)         { reply("Auction")(w, r) }
func (fakeM5) Participants(w http.ResponseWriter, r *http.Request)    { reply("Participants")(w, r) }
func (fakeM5) Ticket(w http.ResponseWriter, r *http.Request)          { reply("Ticket")(w, r) }
func (fakeM5) Lots(w http.ResponseWriter, r *http.Request)            { reply("Lots")(w, r) }
func (fakeM5) GetSettings(w http.ResponseWriter, r *http.Request)     { reply("GetSettings")(w, r) }
func (fakeM5) PutSettings(w http.ResponseWriter, r *http.Request)     { reply("PutSettings")(w, r) }
func (fakeM5) PutVisibility(w http.ResponseWriter, r *http.Request)   { reply("PutVisibility")(w, r) }
func (fakeM5) ListRedactions(w http.ResponseWriter, r *http.Request)  { reply("ListRedactions")(w, r) }
func (fakeM5) CreateRedaction(w http.ResponseWriter, r *http.Request) { reply("CreateRedaction")(w, r) }
func (fakeM5) DeleteRedaction(w http.ResponseWriter, r *http.Request) { reply("DeleteRedaction")(w, r) }
func (fakeM5) Summary(w http.ResponseWriter, r *http.Request)         { reply("Summary")(w, r) }
func (fakeM5) Viewers(w http.ResponseWriter, r *http.Request)         { reply("Viewers")(w, r) }
func (fakeM5) Winners(w http.ResponseWriter, r *http.Request)         { reply("Winners")(w, r) }
func (fakeM5) SearchViewers(w http.ResponseWriter, r *http.Request)   { reply("SearchViewers")(w, r) }
func (fakeM5) Viewer(w http.ResponseWriter, r *http.Request)          { reply("Viewer")(w, r) }
func (fakeM5) Create(w http.ResponseWriter, r *http.Request)          { reply("Create")(w, r) }
func (fakeM5) CreateRequest(w http.ResponseWriter, r *http.Request)   { reply("CreateRequest")(w, r) }
func (fakeM5) RequestStatus(w http.ResponseWriter, r *http.Request)   { reply("RequestStatus")(w, r) }
func (fakeM5) Login(w http.ResponseWriter, r *http.Request)           { reply("Login")(w, r) }
func (fakeM5) Callback(w http.ResponseWriter, r *http.Request)        { reply("Callback")(w, r) }
func (fakeM5) Logout(w http.ResponseWriter, r *http.Request)          { reply("Logout")(w, r) }
func (fakeM5) Me(w http.ResponseWriter, r *http.Request)              { reply("Me")(w, r) }
func (fakeM5) Users(w http.ResponseWriter, r *http.Request)           { reply("Users")(w, r) }
func (fakeM5) User(w http.ResponseWriter, r *http.Request)            { reply("User")(w, r) }
func (fakeM5) GrantPlan(w http.ResponseWriter, r *http.Request)       { reply("GrantPlan")(w, r) }
func (fakeM5) RevokeOverride(w http.ResponseWriter, r *http.Request)  { reply("RevokeOverride")(w, r) }
func (fakeM5) Block(w http.ResponseWriter, r *http.Request)           { reply("Block")(w, r) }
func (fakeM5) Unblock(w http.ResponseWriter, r *http.Request)         { reply("Unblock")(w, r) }
func (fakeM5) Reports(w http.ResponseWriter, r *http.Request)         { reply("Reports")(w, r) }
func (fakeM5) Report(w http.ResponseWriter, r *http.Request)          { reply("Report")(w, r) }
func (fakeM5) ResolveReports(w http.ResponseWriter, r *http.Request)  { reply("ResolveReports")(w, r) }
func (fakeM5) PrivacyRequests(w http.ResponseWriter, r *http.Request) { reply("PrivacyRequests")(w, r) }
func (fakeM5) PrivacyRequest(w http.ResponseWriter, r *http.Request)  { reply("PrivacyRequest")(w, r) }
func (fakeM5) ExecutePrivacy(w http.ResponseWriter, r *http.Request)  { reply("ExecutePrivacy")(w, r) }
func (fakeM5) RejectPrivacy(w http.ResponseWriter, r *http.Request)   { reply("RejectPrivacy")(w, r) }
func (fakeM5) ExportPrivacy(w http.ResponseWriter, r *http.Request)   { reply("ExportPrivacy")(w, r) }
func (fakeM5) Audit(w http.ResponseWriter, r *http.Request)           { reply("Audit")(w, r) }
func (fakeM5) Features(w http.ResponseWriter, r *http.Request)        { reply("Features")(w, r) }
func (fakeM5) SetFeature(w http.ResponseWriter, r *http.Request)      { reply("SetFeature")(w, r) }
func (fakeM5) StartImport(w http.ResponseWriter, r *http.Request)     { reply("StartImport")(w, r) }
func (fakeM5) StopImport(w http.ResponseWriter, r *http.Request)      { reply("StopImport")(w, r) }
