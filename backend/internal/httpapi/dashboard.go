package httpapi

import (
	"net/http"

	"auc/backend/internal/auth"
)

// DashboardHandlers serve the streamer dashboard and the viewer profile
// (docs/architecture/m5-design.md §5; engineer A, M5 PR 9), under /api/v1 behind
// auth.RequireUser and a per-user limit of 4 requests per second (burst 8). The figures are
// for the streamer or, with `?streamer=<handle>`, a moderator with View amounts; the viewer
// search and profile for the streamer only. The handlers check, in this order: the handle
// (404), the role (403 forbidden), the plan (403 plan_required), the query (400).
type DashboardHandlers interface {
	Summary(w http.ResponseWriter, r *http.Request)       // GET /api/v1/dashboard/summary?from=&to=&tz=&type=&bucket=&streamer=
	Viewers(w http.ResponseWriter, r *http.Request)       // GET /api/v1/dashboard/viewers?from=&to=&type=&sort=&streamer=
	Lots(w http.ResponseWriter, r *http.Request)          // GET /api/v1/dashboard/lots?from=&to=&lotType=&sort=&streamer=
	Winners(w http.ResponseWriter, r *http.Request)       // GET /api/v1/dashboard/winners?from=&to=&type=&cursor=&streamer=
	SearchViewers(w http.ResponseWriter, r *http.Request) // GET /api/v1/dashboard/viewers/search?q=
	Viewer(w http.ResponseWriter, r *http.Request)        // GET /api/v1/dashboard/viewers/{participantId}?cursor=
}

// mountDashboard adds the dashboard routes to the /api/v1 mux; a nil d.Dashboard mounts
// stubs that answer 501 behind the same authentication and limit.
func mountDashboard(v1 *http.ServeMux, d Deps, limits *RouteLimits) {
	var h DashboardHandlers = notImplementedM5{}
	if d.Dashboard != nil {
		h = d.Dashboard
	}
	route := func(f http.HandlerFunc) http.Handler {
		return auth.RequireUser(perUser(limits.Dashboard, "", f))
	}
	v1.Handle("GET /api/v1/dashboard/summary", route(h.Summary))
	v1.Handle("GET /api/v1/dashboard/viewers", route(h.Viewers))
	v1.Handle("GET /api/v1/dashboard/lots", route(h.Lots))
	v1.Handle("GET /api/v1/dashboard/winners", route(h.Winners))
	v1.Handle("GET /api/v1/dashboard/viewers/search", route(h.SearchViewers))
	v1.Handle("GET /api/v1/dashboard/viewers/{participantId}", route(h.Viewer))
}
