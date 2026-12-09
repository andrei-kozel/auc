package httpapi

import (
	"net/http"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// ModeratorHandlers serve the moderator routes (docs/architecture/m4-design.md §7.1), all
// under /api/v1 behind the session middleware and the CSRF origin check. ImportStart and
// ImportCallback are top-level navigations: they are mounted without auth.RequireUser and
// redirect to /login themselves; every other method is mounted behind auth.RequireUser.
// The streamer-only routes (moderators, invites, import) check the handle in the handler.
type ModeratorHandlers interface {
	List(w http.ResponseWriter, r *http.Request)           // GET    /api/v1/moderators
	Update(w http.ResponseWriter, r *http.Request)         // PUT    /api/v1/moderators/{id}
	Remove(w http.ResponseWriter, r *http.Request)         // DELETE /api/v1/moderators/{id}
	CreateInvite(w http.ResponseWriter, r *http.Request)   // POST   /api/v1/moderators/invites
	RevokeInvite(w http.ResponseWriter, r *http.Request)   // DELETE /api/v1/moderators/invites/{id}
	ImportStart(w http.ResponseWriter, r *http.Request)    // GET    /api/v1/moderators/twitch/import?returnTo=
	ImportCallback(w http.ResponseWriter, r *http.Request) // GET    /api/v1/moderators/twitch/callback
	PreviewInvite(w http.ResponseWriter, r *http.Request)  // POST   /api/v1/invites/preview
	AcceptInvite(w http.ResponseWriter, r *http.Request)   // POST   /api/v1/invites/accept
	Moderating(w http.ResponseWriter, r *http.Request)     // GET    /api/v1/moderating
	Leave(w http.ResponseWriter, r *http.Request)          // DELETE /api/v1/moderating/{streamerId}
}

// AuctionLogHandlers serve the event log, the rollback preview and the state at a seq of a
// live auction (m4-design §6.4, §6.6, §7.1): the streamer or an active grant, the last two
// with the rollback permission; the engine decides. Mounted behind auth.RequireUser.
type AuctionLogHandlers interface {
	Events(w http.ResponseWriter, r *http.Request)          // GET /api/v1/auctions/{id}/events?before=&limit=&actor=&categories=
	RollbackPreview(w http.ResponseWriter, r *http.Request) // GET /api/v1/auctions/{id}/rollback-preview?toSeq=
	StateAt(w http.ResponseWriter, r *http.Request)         // GET /api/v1/auctions/{id}/state?atSeq=
}

// mountModerators adds the M4 routes to the /api/v1 mux. A nil d.Moderators mounts stubs
// that answer 501 behind the same authentication the real routes have; a nil d.AuctionLog
// serves the log from d.Engine (the rollback routes answer 501 until M4 PR 11), or stubs
// without an engine.
func mountModerators(v1 *http.ServeMux, d Deps) {
	user := auth.RequireUser
	var m ModeratorHandlers = notImplementedModerators{}
	if d.Moderators != nil {
		m = d.Moderators
	}
	v1.Handle("GET /api/v1/moderators", user(http.HandlerFunc(m.List)))
	v1.Handle("PUT /api/v1/moderators/{id}", user(http.HandlerFunc(m.Update)))
	v1.Handle("DELETE /api/v1/moderators/{id}", user(http.HandlerFunc(m.Remove)))
	v1.Handle("POST /api/v1/moderators/invites", user(http.HandlerFunc(m.CreateInvite)))
	v1.Handle("DELETE /api/v1/moderators/invites/{id}", user(http.HandlerFunc(m.RevokeInvite)))
	v1.Handle("GET /api/v1/moderators/twitch/import", http.HandlerFunc(m.ImportStart))
	v1.Handle("GET /api/v1/moderators/twitch/callback", http.HandlerFunc(m.ImportCallback))
	// The invite token travels in these bodies: no Referer to anywhere (security.md).
	v1.Handle("POST /api/v1/invites/preview", noReferrer(user(http.HandlerFunc(m.PreviewInvite))))
	v1.Handle("POST /api/v1/invites/accept", noReferrer(user(http.HandlerFunc(m.AcceptInvite))))
	v1.Handle("GET /api/v1/moderating", user(http.HandlerFunc(m.Moderating)))
	v1.Handle("DELETE /api/v1/moderating/{streamerId}", user(http.HandlerFunc(m.Leave)))

	var l AuctionLogHandlers = notImplementedAuctionLog{}
	switch {
	case d.AuctionLog != nil:
		l = d.AuctionLog
	case d.Engine != nil:
		l = auctionLog{h: &auctionHandlers{logger: d.Logger, engine: d.Engine}}
	}
	v1.Handle("GET /api/v1/auctions/{id}/events", user(http.HandlerFunc(l.Events)))
	v1.Handle("GET /api/v1/auctions/{id}/rollback-preview", user(http.HandlerFunc(l.RollbackPreview)))
	v1.Handle("GET /api/v1/auctions/{id}/state", user(http.HandlerFunc(l.StateAt)))
}

// noReferrer sets Referrer-Policy: no-referrer (the group already sends no-store).
func noReferrer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		next.ServeHTTP(w, r)
	})
}

func notImplemented(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteError(w, http.StatusNotImplemented, dto.CodeNotImplemented, "not implemented yet")
}

// notImplementedNavigation is the stub of a top-level navigation: without a user it
// redirects to /login like the real handler will.
func notImplementedNavigation(w http.ResponseWriter, r *http.Request) {
	if _, ok := auth.UserFrom(r.Context()); !ok {
		http.Redirect(w, r, "/login", http.StatusFound)
		return
	}
	notImplemented(w, r)
}

// notImplementedModerators answers every moderator route with 501.
type notImplementedModerators struct{}

func (notImplementedModerators) List(w http.ResponseWriter, r *http.Request)   { notImplemented(w, r) }
func (notImplementedModerators) Update(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
func (notImplementedModerators) Remove(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
func (notImplementedModerators) CreateInvite(w http.ResponseWriter, r *http.Request) {
	notImplemented(w, r)
}
func (notImplementedModerators) RevokeInvite(w http.ResponseWriter, r *http.Request) {
	notImplemented(w, r)
}
func (notImplementedModerators) ImportStart(w http.ResponseWriter, r *http.Request) {
	notImplementedNavigation(w, r)
}
func (notImplementedModerators) ImportCallback(w http.ResponseWriter, r *http.Request) {
	notImplementedNavigation(w, r)
}
func (notImplementedModerators) PreviewInvite(w http.ResponseWriter, r *http.Request) {
	notImplemented(w, r)
}
func (notImplementedModerators) AcceptInvite(w http.ResponseWriter, r *http.Request) {
	notImplemented(w, r)
}
func (notImplementedModerators) Moderating(w http.ResponseWriter, r *http.Request) {
	notImplemented(w, r)
}
func (notImplementedModerators) Leave(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// notImplementedAuctionLog answers the log, preview and state-at routes with 501.
type notImplementedAuctionLog struct{}

func (notImplementedAuctionLog) Events(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
func (notImplementedAuctionLog) RollbackPreview(w http.ResponseWriter, r *http.Request) {
	notImplemented(w, r)
}
func (notImplementedAuctionLog) StateAt(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
