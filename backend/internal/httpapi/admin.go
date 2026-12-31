package httpapi

import (
	"net"
	"net/http"
	"strings"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// AdminHandlers serve the admin API (docs/architecture/m5-design.md §7, §8.3; engineer D,
// M5 PRs 11, 16, 17) under /admin/api, mounted only when ADMIN_BASE_URL is set and answered
// only on that host (any other host gets the normal 404). The group is no-store, limited per
// IP and per admin (10 per second), and its CSRF check allows exactly the admin origin.
// Login, Callback and Logout are mounted without the admin check; every other method behind
// it (an admin session's user with role admin, else 401). The handlers enforce the 10-minute
// re-login of block, unblock, execute and export (401 reauth_required) and write the audit
// row in the same transaction (V6).
type AdminHandlers interface {
	Login(w http.ResponseWriter, r *http.Request)           // GET  /admin/api/auth/login?returnTo=
	Callback(w http.ResponseWriter, r *http.Request)        // GET  /admin/api/auth/callback
	Logout(w http.ResponseWriter, r *http.Request)          // POST /admin/api/auth/logout
	Me(w http.ResponseWriter, r *http.Request)              // GET  /admin/api/me
	Users(w http.ResponseWriter, r *http.Request)           // GET  /admin/api/users?q=
	User(w http.ResponseWriter, r *http.Request)            // GET  /admin/api/users/{id}
	GrantPlan(w http.ResponseWriter, r *http.Request)       // POST /admin/api/users/{id}/plan
	RevokeOverride(w http.ResponseWriter, r *http.Request)  // POST /admin/api/plan-overrides/{id}/revoke
	Block(w http.ResponseWriter, r *http.Request)           // POST /admin/api/users/{id}/block (re-login)
	Unblock(w http.ResponseWriter, r *http.Request)         // POST /admin/api/users/{id}/unblock (re-login)
	Reports(w http.ResponseWriter, r *http.Request)         // GET  /admin/api/reports?status=&cursor=
	Report(w http.ResponseWriter, r *http.Request)          // GET  /admin/api/reports/{id}[?reveal=1]
	ResolveReports(w http.ResponseWriter, r *http.Request)  // POST /admin/api/reports/resolve
	Participants(w http.ResponseWriter, r *http.Request)    // GET  /admin/api/participants?handle=&nickname= | ?twitchId=
	PrivacyRequests(w http.ResponseWriter, r *http.Request) // GET  /admin/api/privacy-requests?status=
	PrivacyRequest(w http.ResponseWriter, r *http.Request)  // GET  /admin/api/privacy-requests/{id}
	ExecutePrivacy(w http.ResponseWriter, r *http.Request)  // POST /admin/api/privacy-requests/{id}/execute (re-login)
	RejectPrivacy(w http.ResponseWriter, r *http.Request)   // POST /admin/api/privacy-requests/{id}/reject
	ExportPrivacy(w http.ResponseWriter, r *http.Request)   // GET  /admin/api/privacy-requests/{id}/export (re-login)
	Audit(w http.ResponseWriter, r *http.Request)           // GET  /admin/api/audit?admin=&targetKind=&targetId=&cursor=
	Features(w http.ResponseWriter, r *http.Request)        // GET  /admin/api/features
	SetFeature(w http.ResponseWriter, r *http.Request)      // PUT  /admin/api/features/{name}
	StartImport(w http.ResponseWriter, r *http.Request)     // POST /admin/api/imports/{source}/start
	StopImport(w http.ResponseWriter, r *http.Request)      // POST /admin/api/imports/{source}/stop
}

// mountAdmin adds /admin/api to root when the admin area is configured. Requests for it on
// any other host go to other (the normal 404). A nil d.Admin mounts stubs that answer 501
// behind the same checks; a nil d.AdminAuth attaches no admin, so every route behind the
// admin check answers 401 (app sessions are never read on the admin host).
func mountAdmin(root *http.ServeMux, d Deps, limits *RouteLimits, other http.Handler) {
	cfg := d.Config
	if !cfg.AdminEnabled() {
		return
	}
	var h AdminHandlers = notImplementedM5{}
	if d.Admin != nil {
		h = d.Admin
	}
	admin := http.NewServeMux()
	open := func(f http.HandlerFunc) http.Handler { return f }
	guarded := func(f http.HandlerFunc) http.Handler {
		return requireAdmin(perUser(limits.Admin, "", f))
	}
	admin.Handle("GET /admin/api/auth/login", open(h.Login))
	admin.Handle("GET /admin/api/auth/callback", open(h.Callback))
	admin.Handle("POST /admin/api/auth/logout", open(h.Logout))
	admin.Handle("GET /admin/api/me", guarded(h.Me))
	admin.Handle("GET /admin/api/users", guarded(h.Users))
	admin.Handle("GET /admin/api/users/{id}", guarded(h.User))
	admin.Handle("POST /admin/api/users/{id}/plan", guarded(h.GrantPlan))
	admin.Handle("POST /admin/api/plan-overrides/{id}/revoke", guarded(h.RevokeOverride))
	admin.Handle("POST /admin/api/users/{id}/block", guarded(h.Block))
	admin.Handle("POST /admin/api/users/{id}/unblock", guarded(h.Unblock))
	admin.Handle("GET /admin/api/reports", guarded(h.Reports))
	admin.Handle("GET /admin/api/reports/{id}", guarded(h.Report))
	admin.Handle("POST /admin/api/reports/resolve", guarded(h.ResolveReports))
	admin.Handle("GET /admin/api/participants", guarded(h.Participants))
	admin.Handle("GET /admin/api/privacy-requests", guarded(h.PrivacyRequests))
	admin.Handle("GET /admin/api/privacy-requests/{id}", guarded(h.PrivacyRequest))
	admin.Handle("POST /admin/api/privacy-requests/{id}/execute", guarded(h.ExecutePrivacy))
	admin.Handle("POST /admin/api/privacy-requests/{id}/reject", guarded(h.RejectPrivacy))
	admin.Handle("GET /admin/api/privacy-requests/{id}/export", guarded(h.ExportPrivacy))
	admin.Handle("GET /admin/api/audit", guarded(h.Audit))
	admin.Handle("GET /admin/api/features", guarded(h.Features))
	admin.Handle("PUT /admin/api/features/{name}", guarded(h.SetFeature))
	admin.Handle("POST /admin/api/imports/{source}/start", guarded(h.StartImport))
	admin.Handle("POST /admin/api/imports/{source}/stop", guarded(h.StopImport))
	admin.HandleFunc("/admin/api/", notFound)

	attach := d.AdminAuth
	if attach == nil {
		attach = func(next http.Handler) http.Handler { return next }
	}
	chain := httpx.Chain(httpx.InnerRoute(admin),
		httpx.NoStore,
		rateLimit(d.APILimiter),
		httpx.MaxBytes(cfg.MaxBodyBytes),
		httpx.SameOrigin([]string{cfg.AdminOrigin()}),
		attach,
	)
	root.Handle("/admin/api/", onHost(cfg.AdminBaseURL.Hostname(), chain, other))
}

// requireAdmin rejects requests without an admin user with 401. The admin session
// middleware (d.AdminAuth) attaches only admins on admin sessions; the role is checked here
// again so a mistake there cannot open the API.
func requireAdmin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if u, ok := auth.UserFrom(r.Context()); !ok || !u.IsAdmin() {
			httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "admin login required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// onHost sends requests whose Host is host (case-insensitive, any port) to h, others to
// other.
func onHost(host string, h, other http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Host
		if hh, _, err := net.SplitHostPort(got); err == nil {
			got = hh
		}
		if strings.EqualFold(strings.Trim(got, "[]"), host) {
			h.ServeHTTP(w, r)
			return
		}
		other.ServeHTTP(w, r)
	})
}
