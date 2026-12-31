// Package httpapi wires HTTP routes into groups, each with its own middleware
// (docs/architecture/README.md, item 5):
//
//	/healthz, /readyz      liveness and readiness (readiness checks the pool and draining)
//	/api/public/...        anonymous, cacheable at Cloudflare, strict rate limit, never cookies
//	/api/v1/...            session cookie, CSRF origin check, no-store
//	/ws                    privileged WebSocket (auth before upgrade)
//	/webhooks/...          provider-signed, no cookies (Twitch in M3, Paddle in M9); Twitch has
//	                       its own chain, the rest keep the public limiter
//	/internal/...          owner forwarding; separate private listener + shared secret
//	/admin/api/...         admin session, own hostname (ADMIN_BASE_URL) only, no-store
//	                       (docs/architecture/m5-design.md §7.2)
package httpapi

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/platform/obs"
	"auc/backend/internal/publicpage"
	"auc/backend/internal/saves"
	"auc/backend/internal/settings"
	"auc/backend/internal/wheel"
)

// bigBodyBytes is the body limit of the commands, saves and own wheel list routes
// (lots.replace, saves and the list carry up to 2,000 rows); every other /api/v1 route keeps
// MAX_BODY_BYTES.
const bigBodyBytes = 1 << 20

// Deps are the collaborators the router needs. Pool may be nil in tests of a single group.
type Deps struct {
	Logger   *slog.Logger
	Config   config.Config
	Pool     *pgxpool.Pool
	Auth     *auth.Handler
	Sessions *auth.Sessions
	WS       http.Handler // the realtime hub; nil when the api role is off
	Metrics  *obs.Metrics
	Draining func() bool
	// PublicLimiter and APILimiter are per-IP token buckets; the caller runs their janitors.
	PublicLimiter *httpx.IPLimiter
	APILimiter    *httpx.IPLimiter
	// Engine, Saves and Settings serve the auction routes (M1); nil leaves them unmounted.
	Engine   *engine.Engine
	Saves    *saves.Store
	Settings *settings.Handler
	// Wheel serves the own wheel list (M2); nil leaves it unmounted.
	Wheel *wheel.Handler
	// Integrations, Redemptions and TwitchWebhook serve the M3 routes (m3-design §7.1); nil
	// leaves each unmounted. RouteLimits are their per-user limits; the caller runs the
	// janitors (nil: fresh limits without janitors, for tests).
	Integrations  IntegrationHandlers
	Redemptions   RedemptionHandlers
	TwitchWebhook http.Handler
	RouteLimits   *RouteLimits
	// AI serves the AI settings, rules and status (m6-design §7); nil = not mounted.
	AI AIHandlers
	// Moderators and AuctionLog serve the M4 routes (m4-design §7.1); nil mounts stubs that
	// answer 501 until their handlers land.
	Moderators ModeratorHandlers
	AuctionLog AuctionLogHandlers
	// Public, PublicLive, PublicPage, Dashboard, Reports, Privacy and Admin serve the M5
	// routes (docs/architecture/m5-design.md §3, §5, §6, §7, §8); nil mounts stubs that
	// answer 501 behind the same authentication until their handlers land.
	Public     PublicHandlers     // public history (B, M5 PR 7)
	PublicLive http.Handler       // GET /api/public/s/{handle}/live (A, M5 PR 14)
	PublicPage PublicPageHandlers // public-page settings, visibility, redactions (B, M5 PR 6)
	// PublicPages resolves handles for every public route and serves the profile
	// (GET /api/public/s/{handle}); nil answers the profile 501.
	PublicPages *publicpage.Resolver
	// AuctionHidden fills AuctionState.Hidden on GET /api/v1/auctions/{id} (nil: omitted).
	AuctionHidden func(ctx context.Context, auctionID string) (bool, error)
	Dashboard     DashboardHandlers // dashboard and viewer profile (A, M5 PR 9)
	Reports       ReportHandlers    // report form (D, M5 PR 10)
	Privacy       PrivacyHandlers   // privacy request intake (D, M5 PR 10)
	Admin         AdminHandlers     // admin API (D, M5 PRs 11, 16, 17)
	// AdminAuth attaches the user of a valid admin session on the admin host (D, M5 PR 11:
	// the admin cookie, sessions.kind = 'admin', the Cloudflare Access JWT when configured).
	// nil attaches nobody: every admin route behind the admin check answers 401.
	AdminAuth httpx.Middleware
}

// NewRouter returns the public HTTP handler.
func NewRouter(d Deps) http.Handler {
	cfg := d.Config
	root := http.NewServeMux()

	// Health: no rate limit, no logging of successes beyond sampling, never cached. The
	// instance id is not exposed here (this listener is public); it is in the logs.
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		httpx.WriteJSON(w, http.StatusOK, dto.Health{Status: "ok", Version: cfg.Version})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if d.Draining != nil && d.Draining() {
			httpx.WriteJSON(w, http.StatusServiceUnavailable, dto.Health{Status: "draining", Version: cfg.Version})
			return
		}
		if d.Pool != nil {
			ctx, cancel := context.WithTimeout(r.Context(), time.Second)
			defer cancel()
			if err := d.Pool.Ping(ctx); err != nil {
				httpx.WriteJSON(w, http.StatusServiceUnavailable, dto.Health{Status: "unavailable", Version: cfg.Version})
				return
			}
		}
		httpx.WriteJSON(w, http.StatusOK, dto.Health{Status: "ready", Version: cfg.Version})
	})

	// /api/public: anonymous and cacheable. No session middleware, so no Set-Cookie.
	public := http.NewServeMux()
	public.HandleFunc("/api/public/", notFound)
	v1 := http.NewServeMux()
	mountPublic(public, v1, d)
	root.Handle("/api/public/", httpx.Chain(httpx.InnerRoute(public),
		rateLimit(d.PublicLimiter),
		httpx.MaxBytes(1<<10),
		publicTimeout,
	))

	// /api/v1: session-authenticated.
	chainWithBody := func(h http.Handler, attach httpx.Middleware, maxBody int64) http.Handler {
		return httpx.Chain(h,
			httpx.NoStore,
			rateLimit(d.APILimiter),
			httpx.MaxBytes(maxBody),
			httpx.SameOrigin(cfg.AllowedOrigins),
			attach,
		)
	}
	// bigBody is the limit of the routes that carry whole tables, never below the default.
	bigBody := max(bigBodyBytes, cfg.MaxBodyBytes)
	v1Chain := func(h http.Handler, attach httpx.Middleware) http.Handler {
		return chainWithBody(h, attach, cfg.MaxBodyBytes)
	}
	user := auth.RequireUser
	v1.Handle("GET /api/v1/me", user(http.HandlerFunc(d.Auth.Me)))
	v1.Handle("POST /api/v1/me/handle", user(http.HandlerFunc(d.Auth.ClaimHandle)))
	v1.Handle("GET /api/v1/handles/{handle}", user(http.HandlerFunc(d.Auth.HandleAvailability)))
	v1.HandleFunc("/api/v1/", notFound)
	root.Handle("/api/v1/", v1Chain(httpx.InnerRoute(v1), d.Sessions.Attach))
	// Login start and callback read no session: without session middleware they never
	// touch one (no sliding UPDATE or Set-Cookie on the redirect to Twitch), and a database
	// outage cannot turn these top-level navigations into a JSON 503 (M1 review M15).
	// Callback revokes the previous session from the cookie itself.
	noSession := func(next http.Handler) http.Handler { return next }
	root.Handle("GET /api/v1/auth/{provider}/login", v1Chain(http.HandlerFunc(d.Auth.LoginStart), noSession))
	root.Handle("GET /api/v1/auth/{provider}/callback", v1Chain(http.HandlerFunc(d.Auth.Callback), noSession))
	// Logout endpoints: the same chain, but they never extend the session they are about to
	// end, so each response sets the session cookie at most once.
	root.Handle("POST /api/v1/auth/logout", v1Chain(http.HandlerFunc(d.Auth.Logout), d.Sessions.AttachNoTouch))
	root.Handle("POST /api/v1/auth/logout-all", v1Chain(user(http.HandlerFunc(d.Auth.LogoutAll)), d.Sessions.AttachNoTouch))

	if d.Engine != nil || d.Saves != nil {
		h := &auctionHandlers{logger: d.Logger, engine: d.Engine, saves: d.Saves, hidden: d.AuctionHidden,
			ent:        auction.Entitlements{MaxBids: cfg.MaxBidsPerAuction, MaxLots: cfg.MaxLotsPerAuction},
			verifyLast: map[string]time.Time{}}
		// Bodies of up to 1 MiB, in their own chain (the group default stays MAX_BODY_BYTES).
		big := http.NewServeMux()
		bigChain := chainWithBody(httpx.InnerRoute(big), d.Sessions.Attach, bigBody)
		if d.Engine != nil {
			v1.Handle("POST /api/v1/auctions", withUser(h.create))
			v1.Handle("GET /api/v1/auctions", withUser(h.list))
			v1.Handle("GET /api/v1/auctions/current", withUser(h.current))
			v1.Handle("GET /api/v1/auctions/{id}", withUser(h.get))
			v1.Handle("GET /api/v1/auctions/{id}/verify", withUser(h.verify))
			big.Handle("POST /api/v1/auctions/{id}/commands", withUser(h.command))
			root.Handle("POST /api/v1/auctions/{id}/commands", bigChain)
		}
		if d.Saves != nil {
			v1.Handle("GET /api/v1/saves", withUser(h.listSaves))
			v1.Handle("GET /api/v1/saves/{id}", withUser(h.getSave))
			v1.Handle("DELETE /api/v1/saves/{id}", withUser(h.deleteSave))
			big.Handle("POST /api/v1/saves", withUser(h.createSave))
			big.Handle("PUT /api/v1/saves/{id}", withUser(h.overwriteSave))
			root.Handle("POST /api/v1/saves", bigChain)
			root.Handle("PUT /api/v1/saves/{id}", bigChain)
		}
	}
	if d.Settings != nil {
		v1.Handle("GET /api/v1/settings", user(http.HandlerFunc(d.Settings.Get)))
		v1.Handle("PUT /api/v1/settings", user(http.HandlerFunc(d.Settings.Put)))
	}
	if d.AI != nil {
		v1.Handle("GET /api/v1/ai/status", user(http.HandlerFunc(d.AI.Status)))
		v1.Handle("GET /api/v1/ai/settings", user(http.HandlerFunc(d.AI.GetSettings)))
		v1.Handle("PUT /api/v1/ai/settings", user(http.HandlerFunc(d.AI.PutSettings)))
		v1.Handle("GET /api/v1/ai/rules/{kind}", user(http.HandlerFunc(d.AI.GetRules)))
		v1.Handle("PUT /api/v1/ai/rules/{kind}", user(http.HandlerFunc(d.AI.PutRules)))
	}
	if d.Wheel != nil {
		v1.Handle("GET /api/v1/wheel", user(http.HandlerFunc(d.Wheel.Get)))
		v1.Handle("POST /api/v1/wheel/spin", user(http.HandlerFunc(d.Wheel.Spin)))
		v1.Handle("DELETE /api/v1/wheel/game", user(http.HandlerFunc(d.Wheel.CancelGame)))
		// The whole list (≤ 2,000 items) in one body: the 1 MiB chain.
		big := http.NewServeMux()
		big.Handle("PUT /api/v1/wheel", user(http.HandlerFunc(d.Wheel.Put)))
		root.Handle("PUT /api/v1/wheel", chainWithBody(httpx.InnerRoute(big), d.Sessions.Attach, bigBody))
	}

	mountIntegrations(root, v1, d)
	mountModerators(v1, d)
	limits := d.RouteLimits
	if limits == nil {
		limits = NewRouteLimits() // tests of a single group; nobody evicts, which is fine there
	}
	mountDashboard(v1, d, limits)
	mountPrivacy(v1, d)

	if d.WS != nil {
		root.Handle("GET /ws", httpx.Chain(d.WS, rateLimit(d.APILimiter)))
	}

	// Webhooks: signature-verified by each provider adapter; raw body; no cookies.
	webhooks := http.NewServeMux()
	webhooks.HandleFunc("/webhooks/", notFound)
	// Rate limited like the public group until the providers' adapters bring their own
	// (signature-first) limits, so the group cannot be used to flood the logs (M1 review M14).
	root.Handle("/webhooks/", httpx.Chain(httpx.InnerRoute(webhooks), rateLimit(d.PublicLimiter), httpx.MaxBytes(256<<10)))

	// Everything else is a 404, rate limited like the public group so unknown paths cannot
	// be used to flood the logs or the process.
	fallback := httpx.Chain(http.HandlerFunc(notFound), rateLimit(d.PublicLimiter))
	root.Handle("/api/", fallback)
	root.Handle("/", fallback)
	mountAdmin(root, d, limits, fallback)

	accessOpts := httpx.AccessLogOptions{}
	if d.Metrics != nil {
		accessOpts.OnDone = d.Metrics.ObserveHTTP
	}
	logged := httpx.AccessLog(d.Logger, accessOpts)
	// Recover runs inside the request id and the access log, so a panic is answered with a
	// request id, logged with it, and counted as a 5xx.
	return httpx.Chain(root,
		httpx.WithRequestID,
		httpx.RealIP(d.Logger, cfg.TrustedProxies, cfg.ClientIPHeader),
		httpx.SecurityHeaders,
		sampledForPublic(d.Logger, accessOpts, logged),
		httpx.Recover(d.Logger),
		httpx.ValidText,
	)
}

// rateLimit is httpx.RateLimit, or no limit when l is nil (tests of a single group).
func rateLimit(l *httpx.IPLimiter) httpx.Middleware {
	if l == nil {
		return func(next http.Handler) http.Handler { return next }
	}
	return httpx.RateLimit(l)
}

// sampledForPublic logs public and health requests 1 in 20 (errors always), the rest fully.
func sampledForPublic(logger *slog.Logger, opts httpx.AccessLogOptions, full httpx.Middleware) httpx.Middleware {
	opts.SampleEvery = 20
	sampled := httpx.AccessLog(logger, opts)
	return func(next http.Handler) http.Handler {
		f, s := full(next), sampled(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch obs.RouteGroup(r.URL.Path) {
			case "public", "health":
				s.ServeHTTP(w, r)
			default:
				f.ServeHTTP(w, r)
			}
		})
	}
}

// publicTimeout bounds public queries at 2 s (docs/architecture/README.md item 6).
func publicTimeout(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// internalMaxBody bounds /internal request bodies (forwarded auction commands are small).
const internalMaxBody = 256 << 10

// NewInternalRouter serves /internal on the private listener. Every request must carry the
// shared secret. Owner forwarding (ADR-0003) registers here with M1. Requests are access
// logged and counted under the "internal" metrics group; metrics may be nil.
func NewInternalRouter(logger *slog.Logger, secret string, metrics *obs.Metrics) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/", notFound)
	mux.HandleFunc("/", notFound)
	accessOpts := httpx.AccessLogOptions{}
	if metrics != nil {
		accessOpts.OnDone = metrics.ObserveInternalHTTP
	}
	return httpx.Chain(mux,
		httpx.WithRequestID,
		httpx.RealIP(logger, nil, ""),
		httpx.AccessLog(logger, accessOpts),
		httpx.Recover(logger),
		httpx.MaxBytes(internalMaxBody),
		func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got := r.Header.Get("X-Internal-Secret")
				if secret == "" || subtle.ConstantTimeCompare([]byte(got), []byte(secret)) != 1 {
					httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "bad internal secret")
					return
				}
				next.ServeHTTP(w, r)
			})
		},
	)
}

func notFound(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "not found")
}
