package settings

import (
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// Handler serves GET/PUT /api/v1/settings. Routes are mounted behind auth.RequireUser.
type Handler struct {
	Logger *slog.Logger
	Store  *Store
	// OnChange runs after a successful PUT: the app tells the user's auction actor the new
	// timer rules and the user's other tabs to refetch (§8.1).
	OnChange func(userID string, s dto.Settings)
}

// user is the logged-in user; without one (a route mounted without auth.RequireUser) it
// answers 401 and returns false.
func user(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
	}
	return u, ok
}

// unavailable logs a database failure and answers 503 with Retry-After, like the engine
// routes (m1-design §4.9), so clients retry.
func (h *Handler) unavailable(w http.ResponseWriter, r *http.Request, op string, err error) {
	h.Logger.ErrorContext(r.Context(), "settings: "+op, "err", err, "request_id", httpx.RequestID(r.Context()))
	w.Header().Set("Retry-After", "1")
	httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
}

// Get handles GET /api/v1/settings.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	s, err := h.Store.Get(r.Context(), u.ID)
	if err != nil {
		h.unavailable(w, r, "get", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

// Put handles PUT /api/v1/settings.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	// The sections added after M1 are pointers here, so a body without one (a client from
	// before that section existed) keeps the stored section instead of failing validation or
	// resetting it. The stored version's sections are used: if that is not in.Version, Put
	// refuses anyway.
	var body struct {
		dto.Settings
		Wheel *struct {
			dto.WheelSettings
			// A tab from before the games (M7) sends neither: absent keeps the stored value.
			AutoNext   *bool `json:"autoNext"`
			Verifiable *bool `json:"verifiable"`
		} `json:"wheel"`
		Bids *dto.BidsSettings `json:"bids"`
	}
	if err := httpx.DecodeJSON(r, &body); err != nil {
		httpx.WriteDecodeError(w, err) // 413 for an over-limit body, else 400
		return
	}
	in := body.Settings
	if body.Wheel == nil || body.Bids == nil || body.Wheel.AutoNext == nil || body.Wheel.Verifiable == nil {
		cur, err := h.Store.Get(r.Context(), u.ID)
		if err != nil {
			h.unavailable(w, r, "put", err)
			return
		}
		in.Wheel, in.Bids = cur.Wheel, cur.Bids
	}
	if body.Wheel != nil {
		w := body.Wheel.WheelSettings
		w.AutoNext, w.Verifiable = in.Wheel.AutoNext, in.Wheel.Verifiable
		if body.Wheel.AutoNext != nil {
			w.AutoNext = *body.Wheel.AutoNext
		}
		if body.Wheel.Verifiable != nil {
			w.Verifiable = *body.Wheel.Verifiable
		}
		in.Wheel = w
	}
	if body.Bids != nil {
		in.Bids = *body.Bids
	}
	out, err := h.Store.Put(r.Context(), u.ID, in)
	var (
		invalid  *InvalidError
		conflict *ConflictError
	)
	switch {
	case errors.As(err, &invalid):
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, strings.Join(invalid.Problems, "; "))
		return
	case errors.As(err, &conflict):
		seq := int64(conflict.Current)
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeConflict, Message: "settings changed elsewhere; reload them", Seq: &seq})
		return
	case errors.Is(err, ErrHandleRequired):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeHandleRequired, "pick a handle first")
		return
	case err != nil:
		h.unavailable(w, r, "put", err)
		return
	}
	if h.OnChange != nil {
		h.OnChange(u.ID, out)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
