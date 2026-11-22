package integrations

import (
	"net/http"

	"auc/backend/internal/platform/httpx"
)

// Handler serves /api/v1/integrations (m3-design §7.1). Mount every method in the /api/v1
// group (session attached, SameOrigin, no-store):
//
//	GET    /api/v1/integrations                      List         (auth.RequireUser)
//	GET    /api/v1/integrations/twitch/connect       Connect      (no RequireUser: redirects to /login itself)
//	GET    /api/v1/integrations/twitch/callback      Callback     (no RequireUser: redirects itself)
//	PUT    /api/v1/integrations/twitch/listening     PutListening (auth.RequireUser)
//	POST   /api/v1/integrations/twitch/check         Check        (auth.RequireUser)
//	DELETE /api/v1/integrations/twitch               Disconnect   (auth.RequireUser)
//	GET    /api/v1/integrations/twitch/rewards       GetRewards   (auth.RequireUser)
//	PUT    /api/v1/integrations/twitch/rewards       PutRewards   (auth.RequireUser)
//
// The per-user rate limits of §7.1 (connect 5/min; rewards PUT burst 3, then 1 per 2 s) are
// applied inside the handlers.
type Handler struct {
	svc *Service
}

// Handler returns the HTTP handlers.
func (s *Service) Handler() *Handler { return &Handler{svc: s} }

func notImplemented(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteError(w, http.StatusNotImplemented, "not_implemented", "not implemented yet")
}

// List handles GET /api/v1/integrations → dto.IntegrationList.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// Connect handles GET /api/v1/integrations/twitch/connect?returnTo= → 302 to Twitch.
func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// Callback handles GET /api/v1/integrations/twitch/callback → 303 to returnTo with
// ?twitch=connected or ?twitch_error=<code>.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// PutListening handles PUT /api/v1/integrations/twitch/listening {listening} → dto.Integration.
func (h *Handler) PutListening(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// Check handles POST /api/v1/integrations/twitch/check → 202 (reruns twitch.setup).
func (h *Handler) Check(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// Disconnect handles DELETE /api/v1/integrations/twitch[?force=true] → 204.
func (h *Handler) Disconnect(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// GetRewards handles GET /api/v1/integrations/twitch/rewards → dto.TwitchRewards.
func (h *Handler) GetRewards(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }

// PutRewards handles PUT /api/v1/integrations/twitch/rewards dto.TwitchRewardsWrite →
// dto.TwitchRewards (synchronous sync with Twitch, §5.4).
func (h *Handler) PutRewards(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
