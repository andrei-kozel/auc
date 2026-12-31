package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/publicpage"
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
	Ticket(w http.ResponseWriter, r *http.Request)       // GET /api/public/tickets/{id}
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
// to the /api/v1 mux. Nil handlers mount stubs that answer 501.
func mountPublic(public, v1 *http.ServeMux, d Deps) {
	if d.PublicPages != nil {
		pr := &PublicResolve{Logger: d.Logger, Pages: d.PublicPages}
		public.HandleFunc("GET /api/public/s/{handle}", pr.Profile)
	} else {
		public.Handle("GET /api/public/s/{handle}", publicStub(true, http.HandlerFunc(notImplemented)))
	}
	var p PublicHandlers = notImplementedM5{}
	if d.Public != nil {
		p = d.Public
	}
	public.Handle("GET /api/public/s/{handle}/auctions", publicStub(d.Public == nil, http.HandlerFunc(p.Auctions)))
	public.Handle("GET /api/public/s/{handle}/auctions/{id}", publicStub(d.Public == nil, http.HandlerFunc(p.Auction)))
	public.Handle("GET /api/public/s/{handle}/participants", publicStub(d.Public == nil, http.HandlerFunc(p.Participants)))
	public.Handle("GET /api/public/s/{handle}/lots", publicStub(d.Public == nil, http.HandlerFunc(p.Lots)))
	public.Handle("GET /api/public/tickets/{id}", publicStub(d.Public == nil, http.HandlerFunc(p.Ticket)))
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
		h.Set("Cache-Tag", httpx.TagHTML)
		httpx.WriteJSON(w, http.StatusOK, body)
	}
}

// PublicResolve resolves the {handle} of a public route (m5-design §3.1) and serves the
// profile. Every public handler starts with Page.
type PublicResolve struct {
	Logger *slog.Logger
	Pages  *publicpage.Resolver
}

// Page resolves r's {handle}. It answers the request itself and returns false when the
// handle cannot be served: 404 not_found (no such streamer), 404 streamer_unavailable
// (blocked), 404 private (unless allowPrivate), 503 on a database failure. class is the cache
// class of those answers (the history class, or the live class for the live board).
func (p *PublicResolve) Page(w http.ResponseWriter, r *http.Request, class httpx.CacheClass, allowPrivate bool) (publicpage.Page, bool) {
	raw := r.PathValue("handle")
	handle := auth.NormalizeHandle(raw)
	// Only the canonical form is served (one cache entry per page); reserved and malformed
	// handles cannot belong to anyone and are answered without a query (M0 L3).
	if raw != handle || auth.CheckHandle(handle) != auth.HandleOK {
		httpx.PublicCache(w, httpx.CacheHistory, "")
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such streamer")
		return publicpage.Page{}, false
	}
	page, err := p.Pages.Resolve(r.Context(), handle)
	switch {
	case errors.Is(err, publicpage.ErrNotFound):
		httpx.PublicCache(w, httpx.CacheMissing, "")
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such streamer")
		return publicpage.Page{}, false
	case err != nil:
		p.unavailable(w, r, "resolve", err)
		return publicpage.Page{}, false
	case page.Blocked:
		httpx.PublicCache(w, class, handle)
		httpx.WriteError(w, http.StatusNotFound, dto.CodeStreamerUnavailable, "this page is unavailable")
		return publicpage.Page{}, false
	case page.Settings.Private && !allowPrivate:
		if class == httpx.CacheLive {
			class = httpx.CacheLiveNone
		}
		httpx.PublicCache(w, class, handle)
		httpx.WriteError(w, http.StatusNotFound, dto.CodePrivate, "this page is private")
		return publicpage.Page{}, false
	}
	return page, true
}

// unavailable answers a database failure on a public route: 503, never cached.
func (p *PublicResolve) unavailable(w http.ResponseWriter, r *http.Request, op string, err error) {
	if p.Logger != nil {
		p.Logger.ErrorContext(r.Context(), "public: "+op, "err", err, "request_id", httpx.RequestID(r.Context()))
	}
	httpx.NoStoreHeaders(w)
	w.Header().Set("Retry-After", "1")
	httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
}

// Profile handles GET /api/public/s/{handle}: the page header. A private page answers 200
// with private: true and nothing else switched on, so the page can say so (PD5-8).
func (p *PublicResolve) Profile(w http.ResponseWriter, r *http.Request) {
	if _, err := canonicalQuery(r.URL.RawQuery, nil); err != nil {
		badQuery(w, r, err)
		return
	}
	page, ok := p.Page(w, r, httpx.CacheHistory, true)
	if !ok {
		return
	}
	out := dto.PublicStreamer{Handle: page.Handle, DisplayName: page.DisplayName, Private: page.Settings.Private}
	if !out.Private {
		out.ShowNicknames = page.Settings.ShowNicknames
		out.ShowTotals = page.Settings.ShowHistoryTotals
	}
	httpx.PublicCache(w, httpx.CacheHistory, page.Handle)
	httpx.WriteJSON(w, http.StatusOK, out)
}
