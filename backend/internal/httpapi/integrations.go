package httpapi

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// IntegrationHandlers serve /api/v1/integrations (docs/architecture/m3-design.md §7.1;
// integrations.Handler, engineer D). Every method is mounted behind the session middleware
// and the CSRF origin check; all but Connect and Callback also behind auth.RequireUser.
// Connect and Callback are top-level navigations: without a session they redirect to /login
// themselves. The handlers apply their own per-user limits (connect 5/min; rewards PUT
// burst 3, then 1 per 2 s).
type IntegrationHandlers interface {
	List(w http.ResponseWriter, r *http.Request)         // GET    /api/v1/integrations
	Connect(w http.ResponseWriter, r *http.Request)      // GET    /api/v1/integrations/twitch/connect?returnTo=
	Callback(w http.ResponseWriter, r *http.Request)     // GET    /api/v1/integrations/twitch/callback
	PutListening(w http.ResponseWriter, r *http.Request) // PUT    /api/v1/integrations/twitch/listening
	Check(w http.ResponseWriter, r *http.Request)        // POST   /api/v1/integrations/twitch/check
	Disconnect(w http.ResponseWriter, r *http.Request)   // DELETE /api/v1/integrations/twitch[?force=true]
	GetRewards(w http.ResponseWriter, r *http.Request)   // GET    /api/v1/integrations/twitch/rewards
	PutRewards(w http.ResponseWriter, r *http.Request)   // PUT    /api/v1/integrations/twitch/rewards
}

// RedemptionHandlers serve the redemptions page and the end-of-auction settle dialog
// (m3-design §6.6; internal/ingest). Mounted behind auth.RequireUser.
type RedemptionHandlers interface {
	List(w http.ResponseWriter, r *http.Request)    // GET  /api/v1/redemptions
	Actions(w http.ResponseWriter, r *http.Request) // POST /api/v1/redemptions/actions
	Preview(w http.ResponseWriter, r *http.Request) // GET  /api/v1/auctions/{id}/redemptions
	Settle(w http.ResponseWriter, r *http.Request)  // POST /api/v1/auctions/{id}/redemptions/settle
}

// webhookMaxBody is the body limit of POST /webhooks/twitch (m3-design §6.1).
const webhookMaxBody = 64 << 10

// RouteLimits are the per-user limits of the redemptions routes (m3-design §7.1), in
// memory. The integration handlers apply their own.
type RouteLimits struct {
	Actions *httpx.KeyLimiter // 2 per second, burst 10
	Settle  *httpx.KeyLimiter // 1 per 5 s per user and auction
	Preview *httpx.KeyLimiter // 2 per second, burst 5, per user (it reads every open row)
	// Dashboard and Admin are the M5 per-user limits (m5-design §5.1, §7.3).
	Dashboard *httpx.KeyLimiter // 4 per second, burst 8 (the page loads four at once)
	Admin     *httpx.KeyLimiter // 10 per second, burst 10, per admin
}

// NewRouteLimits returns the limits of m3-design §7.1.
func NewRouteLimits() *RouteLimits {
	return &RouteLimits{
		Actions: httpx.NewKeyLimiter(500*time.Millisecond, 10),
		Settle:  httpx.NewKeyLimiter(5*time.Second, 1),
		Preview: httpx.NewKeyLimiter(500*time.Millisecond, 5),

		Dashboard: httpx.NewKeyLimiter(250*time.Millisecond, 8),
		Admin:     httpx.NewKeyLimiter(100*time.Millisecond, 10),
	}
}

// Run evicts idle buckets until ctx is done.
func (l *RouteLimits) Run(ctx context.Context) {
	for _, k := range []*httpx.KeyLimiter{l.Actions, l.Settle, l.Preview, l.Dashboard, l.Admin} {
		go k.Run(ctx)
	}
}

// perUser limits a route per logged-in user (and the path value named by also, if any; it
// must be a UUID). Requests without a user pass: the handler answers them (401 or a redirect
// to /login). A path value that is not a UUID shares one bucket per user, so random ids
// cannot allocate buckets (M3 review M4); the handler answers them 404.
func perUser(l *httpx.KeyLimiter, also string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := auth.UserFrom(r.Context())
		if ok {
			key := u.ID
			if also != "" {
				v := r.PathValue(also)
				if uuid.Validate(v) != nil {
					v = "invalid"
				}
				key += "/" + v
			}
			if allowed, wait := l.Allow(key, time.Now()); !allowed {
				httpx.Shed(r)
				w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
				httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "too many requests")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// mountIntegrations adds the M3 routes to the /api/v1 mux and the webhook to root.
func mountIntegrations(root, v1 *http.ServeMux, d Deps) {
	limits := d.RouteLimits
	if limits == nil {
		limits = NewRouteLimits() // tests of a single group; nobody evicts, which is fine there
	}
	user := auth.RequireUser
	if h := d.Integrations; h != nil {
		v1.Handle("GET /api/v1/integrations", user(http.HandlerFunc(h.List)))
		v1.Handle("GET /api/v1/integrations/twitch/connect", http.HandlerFunc(h.Connect))
		v1.Handle("GET /api/v1/integrations/twitch/callback", http.HandlerFunc(h.Callback))
		v1.Handle("PUT /api/v1/integrations/twitch/listening", user(http.HandlerFunc(h.PutListening)))
		v1.Handle("POST /api/v1/integrations/twitch/check", user(http.HandlerFunc(h.Check)))
		v1.Handle("DELETE /api/v1/integrations/twitch", user(http.HandlerFunc(h.Disconnect)))
		v1.Handle("GET /api/v1/integrations/twitch/rewards", user(http.HandlerFunc(h.GetRewards)))
		v1.Handle("PUT /api/v1/integrations/twitch/rewards", user(http.HandlerFunc(h.PutRewards)))
	}
	if h := d.Redemptions; h != nil {
		v1.Handle("GET /api/v1/redemptions", user(http.HandlerFunc(h.List)))
		v1.Handle("POST /api/v1/redemptions/actions", user(perUser(limits.Actions, "", http.HandlerFunc(h.Actions))))
		v1.Handle("GET /api/v1/auctions/{id}/redemptions", user(perUser(limits.Preview, "", http.HandlerFunc(h.Preview))))
		v1.Handle("POST /api/v1/auctions/{id}/redemptions/settle", user(perUser(limits.Settle, "id", http.HandlerFunc(h.Settle))))
	}
	if d.TwitchWebhook != nil {
		// Own chain, not the public per-IP limiter: Twitch sends from a few shared IPs. The
		// handler limits failed verifications per IP before verifying and bounds successful
		// ones per broadcaster after (m3-design §6.1).
		// The {key} form carries the id of the secret a subscription was created with (D's
		// rotation); the receiver ignores it and tries every secret.
		chain := httpx.Chain(d.TwitchWebhook, httpx.MaxBytes(webhookMaxBody))
		root.Handle("POST "+config.EventSubPath, chain)
		root.Handle("POST "+config.EventSubPath+"/{key}", chain)
	}
}
