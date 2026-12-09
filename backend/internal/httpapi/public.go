package httpapi

import (
	"net/http"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// PublicHandlers serve the public history of a streamer (docs/architecture/m5-design.md
// §3.1, §3.4; engineer B, M5 PR 7), under /api/public: anonymous, no session middleware,
// never Set-Cookie, cacheable at Cloudflare. Each checks the canonical query before any
// database work (V2) and sets its own cache headers and tags (§4.2).
type PublicHandlers interface {
	Auctions(w http.ResponseWriter, r *http.Request)     // GET /api/public/s/{handle}/auctions?type=&from=&to=&nickname=&cursor=
	Auction(w http.ResponseWriter, r *http.Request)      // GET /api/public/s/{handle}/auctions/{id}
	Participants(w http.ResponseWriter, r *http.Request) // GET /api/public/s/{handle}/participants?type=
	Lots(w http.ResponseWriter, r *http.Request)         // GET /api/public/s/{handle}/lots?type=
}

// PublicPageHandlers serve the streamer's settings for the public page (§3.2; engineer B,
// M5 PR 6): /api/v1, behind auth.RequireUser; the handlers check that the user is a streamer
// (403 handle_required). Each write queues the page's purge tag in its transaction (V3).
type PublicPageHandlers interface {
	GetSettings(w http.ResponseWriter, r *http.Request)     // GET    /api/v1/public-settings
	PutSettings(w http.ResponseWriter, r *http.Request)     // PUT    /api/v1/public-settings
	PutVisibility(w http.ResponseWriter, r *http.Request)   // PUT    /api/v1/auctions/{id}/visibility
	ListRedactions(w http.ResponseWriter, r *http.Request)  // GET    /api/v1/public-redactions
	CreateRedaction(w http.ResponseWriter, r *http.Request) // POST   /api/v1/public-redactions
	DeleteRedaction(w http.ResponseWriter, r *http.Request) // DELETE /api/v1/public-redactions/{id}
}

// mountPublic adds the M5 public routes to the /api/public mux and the public-page settings
// to the /api/v1 mux. The profile (GET /api/public/s/{handle}) stays with auth.Handler until
// M5 PR 6 moves it to the new cache headers. Nil handlers mount stubs that answer 501.
func mountPublic(public, v1 *http.ServeMux, d Deps) {
	var p PublicHandlers = notImplementedM5{}
	if d.Public != nil {
		p = d.Public
	}
	public.Handle("GET /api/public/s/{handle}/auctions", publicStub(d.Public == nil, http.HandlerFunc(p.Auctions)))
	public.Handle("GET /api/public/s/{handle}/auctions/{id}", publicStub(d.Public == nil, http.HandlerFunc(p.Auction)))
	public.Handle("GET /api/public/s/{handle}/participants", publicStub(d.Public == nil, http.HandlerFunc(p.Participants)))
	public.Handle("GET /api/public/s/{handle}/lots", publicStub(d.Public == nil, http.HandlerFunc(p.Lots)))
	var live http.Handler = publicStub(true, http.HandlerFunc(notImplemented))
	if d.PublicLive != nil {
		live = d.PublicLive
	}
	public.Handle("GET /api/public/s/{handle}/live", live)
	public.HandleFunc("GET /api/public/config", publicConfig(d.Config.TurnstileSiteKey))

	user := auth.RequireUser
	var s PublicPageHandlers = notImplementedM5{}
	if d.PublicPage != nil {
		s = d.PublicPage
	}
	v1.Handle("GET /api/v1/public-settings", user(http.HandlerFunc(s.GetSettings)))
	v1.Handle("PUT /api/v1/public-settings", user(http.HandlerFunc(s.PutSettings)))
	v1.Handle("PUT /api/v1/auctions/{id}/visibility", user(http.HandlerFunc(s.PutVisibility)))
	v1.Handle("GET /api/v1/public-redactions", user(http.HandlerFunc(s.ListRedactions)))
	v1.Handle("POST /api/v1/public-redactions", user(http.HandlerFunc(s.CreateRedaction)))
	v1.Handle("DELETE /api/v1/public-redactions/{id}", user(http.HandlerFunc(s.DeleteRedaction)))
}

// publicStub keeps a 501 stub out of every cache (the public group sets no Cache-Control).
func publicStub(stub bool, h http.Handler) http.Handler {
	if !stub {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

// publicConfig answers GET /api/public/config with what the public report and privacy forms
// need (As built M5 PR 1). It changes only with a deploy, which purges tag "html".
func publicConfig(turnstileSiteKey string) http.HandlerFunc {
	body := dto.PublicClientConfig{TurnstileSiteKey: turnstileSiteKey}
	return func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Set("Cache-Control", "public, max-age=300")
		h.Set("Cloudflare-CDN-Cache-Control", "max-age=3600")
		h.Set("Cache-Tag", "html")
		httpx.WriteJSON(w, http.StatusOK, body)
	}
}
