package publicpage

import (
	"errors"
	"log/slog"
	"net/http"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// Handler serves the streamer's public-page settings, auction visibility and hidden
// nicknames (m5-design §3.2) under /api/v1, behind auth.RequireUser. It implements
// httpapi.PublicPageHandlers.
type Handler struct {
	Logger   *slog.Logger
	Store    *Store
	Resolver *Resolver // its cache entry for the handle is dropped after each write; may be nil
}

// changed runs after a committed write: the purge tag is queued already; this process stops
// serving the old resolution at once.
func (h *Handler) changed(handle string) {
	h.Resolver.Invalidate(handle)
}

func user(w http.ResponseWriter, r *http.Request) (auth.User, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
	}
	return u, ok
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, op string, err error) {
	switch {
	case errors.Is(err, ErrHandleRequired):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeHandleRequired, "pick a handle first")
	case errors.Is(err, ErrAuctionMissing):
		httpx.WriteError(w, http.StatusNotFound, dto.CodeAuctionNotFound, "no such auction")
	case errors.Is(err, ErrRedactMissing):
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "not found")
	case errors.Is(err, ErrRedactExists):
		httpx.WriteError(w, http.StatusConflict, dto.CodeConflict, "this nickname is hidden already")
	case errors.Is(err, ErrByAdmin):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeForbidden, "an admin hid this; it cannot be shown again here")
	default:
		h.Logger.ErrorContext(r.Context(), "publicpage: "+op, "err", err, "request_id", httpx.RequestID(r.Context()))
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
	}
}

// GetSettings handles GET /api/v1/public-settings.
func (h *Handler) GetSettings(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	s, err := h.Store.Settings(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, "get settings", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

// PutSettings handles PUT /api/v1/public-settings (409 conflict with the current version in
// seq when the version sent is stale).
func (h *Handler) PutSettings(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	var in dto.PublicSettings
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	if in.Version < 0 {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "version must not be negative")
		return
	}
	out, handle, err := h.Store.PutSettings(r.Context(), u.ID, in)
	var conflict *ConflictError
	if errors.As(err, &conflict) {
		seq := int64(conflict.Current)
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeConflict, Message: "settings changed elsewhere; reload them", Seq: &seq})
		return
	}
	if err != nil {
		h.fail(w, r, "put settings", err)
		return
	}
	h.changed(handle)
	httpx.WriteJSON(w, http.StatusOK, out)
}

// PutVisibility handles PUT /api/v1/auctions/{id}/visibility.
func (h *Handler) PutVisibility(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	var in dto.AuctionVisibility
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	handle, err := h.Store.SetHidden(r.Context(), u.ID, r.PathValue("id"), in.Hidden)
	if err != nil {
		h.fail(w, r, "set visibility", err)
		return
	}
	h.changed(handle)
	w.WriteHeader(http.StatusNoContent)
}

// ListRedactions handles GET /api/v1/public-redactions.
func (h *Handler) ListRedactions(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	items, err := h.Store.Redactions(r.Context(), u.ID)
	if err != nil {
		h.fail(w, r, "list redactions", err)
		return
	}
	if items == nil {
		items = []dto.PublicRedaction{}
	}
	httpx.WriteJSON(w, http.StatusOK, dto.PublicRedactionList{Items: items})
}

// CreateRedaction handles POST /api/v1/public-redactions.
func (h *Handler) CreateRedaction(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	var in dto.PublicRedactionCreate
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteDecodeError(w, err)
		return
	}
	out, handle, err := h.Store.HideParticipant(r.Context(), u.ID, u.ID, in.ParticipantID)
	if err != nil {
		h.fail(w, r, "create redaction", err)
		return
	}
	h.changed(handle)
	httpx.WriteJSON(w, http.StatusCreated, out)
}

// DeleteRedaction handles DELETE /api/v1/public-redactions/{id}.
func (h *Handler) DeleteRedaction(w http.ResponseWriter, r *http.Request) {
	u, ok := user(w, r)
	if !ok {
		return
	}
	handle, err := h.Store.DeleteRedaction(r.Context(), u.ID, r.PathValue("id"))
	if err != nil {
		h.fail(w, r, "delete redaction", err)
		return
	}
	h.changed(handle)
	w.WriteHeader(http.StatusNoContent)
}
