// Package httpapi wires HTTP routes into groups, each with its own middleware
// (docs/architecture/README.md, item 5):
//
//	/healthz, /readyz      liveness and readiness (readiness checks the pool and draining)
//	/api/public/...        anonymous, cacheable at Cloudflare, strict rate limit, never cookies
//	/api/v1/...            session cookie, CSRF origin check, no-store
//	/ws                    privileged WebSocket (auth before upgrade)
//	/webhooks/...          provider-signed, no cookies (Twitch in M3, Paddle in M9)
//	/internal/...          owner forwarding; separate private listener + shared secret
//
// The admin API (/admin/api, own hostname) arrives with M5-08.
package httpapi

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/platform/obs"
	"auc/backend/internal/saves"
	"auc/backend/internal/settings"
)

// bigBodyBytes is the body limit of the commands and saves routes (lots.replace and saves
// carry up to 2,000 lots); every other /api/v1 route keeps MAX_BODY_BYTES.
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
}

// NewRouter returns the public HTTP handler.
func NewRouter(d Deps) http.Handler {
	cfg := d.Config
	root := http.NewServeMux()

	// Health: no rate limit, no logging of successes beyond sampling.
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, dto.Health{Status: "ok", Version: cfg.Version, Instance: cfg.InstanceID})
	})
	root.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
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
	public.HandleFunc("GET /api/public/s/{handle}", d.Auth.PublicStreamer)
	public.HandleFunc("/api/public/", notFound)
	root.Handle("/api/public/", httpx.Chain(public,
		httpx.RateLimit(d.PublicLimiter),
		httpx.MaxBytes(1<<10),
		publicTimeout,
	))

	// /api/v1: session-authenticated.
	v1 := http.NewServeMux()
	user := auth.RequireUser
	v1.HandleFunc("GET /api/v1/auth/{provider}/login", d.Auth.LoginStart)
	v1.HandleFunc("GET /api/v1/auth/{provider}/callback", d.Auth.Callback)
	v1.HandleFunc("POST /api/v1/auth/logout", d.Auth.Logout)
	v1.Handle("POST /api/v1/auth/logout-all", user(http.HandlerFunc(d.Auth.LogoutAll)))
	v1.Handle("GET /api/v1/me", user(http.HandlerFunc(d.Auth.Me)))
	v1.Handle("POST /api/v1/me/handle", user(http.HandlerFunc(d.Auth.ClaimHandle)))
	v1.Handle("GET /api/v1/handles/{handle}", user(http.HandlerFunc(d.Auth.HandleAvailability)))
	v1.HandleFunc("/api/v1/", notFound)
	v1Chain := func(h http.Handler, maxBody int64) http.Handler {
		return httpx.Chain(h,
			httpx.NoStore,
			httpx.RateLimit(d.APILimiter),
			httpx.MaxBytes(maxBody),
			httpx.SameOrigin(cfg.AllowedOrigins),
			d.Sessions.Attach,
		)
	}
	root.Handle("/api/v1/", v1Chain(v1, cfg.MaxBodyBytes))

	if d.Engine != nil {
		h := &auctionHandlers{logger: d.Logger, engine: d.Engine, saves: d.Saves,
			maxLots: cfg.MaxLotsPerAuction, verifyLast: map[string]time.Time{}}
		uf := func(f http.HandlerFunc) http.Handler { return user(f) }
		v1.Handle("POST /api/v1/auctions", uf(h.create))
		v1.Handle("GET /api/v1/auctions", uf(h.list))
		v1.Handle("GET /api/v1/auctions/current", uf(h.current))
		v1.Handle("GET /api/v1/auctions/{id}", uf(h.get))
		v1.Handle("GET /api/v1/auctions/{id}/verify", uf(h.verify))
		v1.Handle("GET /api/v1/saves", uf(h.listSaves))
		v1.Handle("GET /api/v1/saves/{id}", uf(h.getSave))
		v1.Handle("DELETE /api/v1/saves/{id}", uf(h.deleteSave))

		// Bodies of up to 1 MiB, in their own chain (the group default stays MAX_BODY_BYTES).
		big := http.NewServeMux()
		big.Handle("POST /api/v1/auctions/{id}/commands", uf(h.command))
		big.Handle("POST /api/v1/saves", uf(h.createSave))
		big.Handle("PUT /api/v1/saves/{id}", uf(h.overwriteSave))
		bigChain := v1Chain(big, bigBodyBytes)
		root.Handle("POST /api/v1/auctions/{id}/commands", bigChain)
		root.Handle("POST /api/v1/saves", bigChain)
		root.Handle("PUT /api/v1/saves/{id}", bigChain)
	}
	if d.Settings != nil {
		v1.Handle("GET /api/v1/settings", user(http.HandlerFunc(d.Settings.Get)))
		v1.Handle("PUT /api/v1/settings", user(http.HandlerFunc(d.Settings.Put)))
	}

	if d.WS != nil {
		root.Handle("GET /ws", httpx.Chain(d.WS, httpx.RateLimit(d.APILimiter)))
	}

	// Webhooks: signature-verified by each provider adapter; raw body; no cookies.
	webhooks := http.NewServeMux()
	webhooks.HandleFunc("/webhooks/", notFound)
	root.Handle("/webhooks/", httpx.Chain(webhooks, httpx.MaxBytes(256<<10)))

	root.HandleFunc("/api/", notFound)

	accessOpts := httpx.AccessLogOptions{}
	if d.Metrics != nil {
		accessOpts.OnDone = d.Metrics.ObserveHTTP
	}
	logged := httpx.AccessLog(d.Logger, accessOpts)
	return httpx.Chain(root,
		httpx.Recover(d.Logger),
		httpx.WithRequestID,
		httpx.RealIP(cfg.TrustedProxies, cfg.ClientIPHeader),
		httpx.SecurityHeaders,
		sampledForPublic(d.Logger, accessOpts, logged),
	)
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

// NewInternalRouter serves /internal on the private listener. Every request must carry the
// shared secret. Owner forwarding (ADR-0003) registers here with M1.
func NewInternalRouter(logger *slog.Logger, secret string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/internal/", notFound)
	return httpx.Chain(mux,
		httpx.Recover(logger),
		httpx.WithRequestID,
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
