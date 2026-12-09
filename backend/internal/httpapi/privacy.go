package httpapi

import "net/http"

// ReportHandlers serve the public Report form (docs/architecture/m5-design.md §6.1;
// engineer D, M5 PR 10): a POST under /api/v1 (the edge blocks non-GET methods on
// /api/public), behind the session middleware and the CSRF origin check but not
// auth.RequireUser: anyone may report. The handler verifies Turnstile and applies the per-IP
// (5 per hour) and global (300 per hour) limits; it stores nothing about the reporter.
type ReportHandlers interface {
	Create(w http.ResponseWriter, r *http.Request) // POST /api/v1/reports
}

// PrivacyHandlers serve the privacy request intake (§8.1; engineer D, M5 PR 10): POSTs under
// /api/v1 with the session optional (VerifyTwitch needs one; the handler answers 401). The
// handler verifies Turnstile and applies the per-IP (3 per day) and global limits.
type PrivacyHandlers interface {
	CreateRequest(w http.ResponseWriter, r *http.Request) // POST /api/v1/privacy-requests
	RequestStatus(w http.ResponseWriter, r *http.Request) // POST /api/v1/privacy-requests/status
}

// mountPrivacy adds the report and privacy request routes to the /api/v1 mux; nil handlers
// mount stubs that answer 501. The status token travels in the body: no Referer to anywhere.
func mountPrivacy(v1 *http.ServeMux, d Deps) {
	var rep ReportHandlers = notImplementedM5{}
	if d.Reports != nil {
		rep = d.Reports
	}
	v1.Handle("POST /api/v1/reports", http.HandlerFunc(rep.Create))

	var p PrivacyHandlers = notImplementedM5{}
	if d.Privacy != nil {
		p = d.Privacy
	}
	v1.Handle("POST /api/v1/privacy-requests", noReferrer(http.HandlerFunc(p.CreateRequest)))
	v1.Handle("POST /api/v1/privacy-requests/status", noReferrer(http.HandlerFunc(p.RequestStatus)))
}
