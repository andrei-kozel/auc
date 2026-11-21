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

// Get handles GET /api/v1/settings.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	s, err := h.Store.Get(r.Context(), u.ID)
	if err != nil {
		h.Logger.ErrorContext(r.Context(), "settings: get", "err", err, "request_id", httpx.RequestID(r.Context()))
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

// Put handles PUT /api/v1/settings.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	var in dto.Settings
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "invalid JSON body")
		return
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
		h.Logger.ErrorContext(r.Context(), "settings: put", "err", err, "request_id", httpx.RequestID(r.Context()))
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
		return
	}
	if h.OnChange != nil {
		h.OnChange(u.ID, out)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
