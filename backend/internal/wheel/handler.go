package wheel

import (
	"context"
	"crypto/rand"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/settings"
)

var (
	clientSpinIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	defaultRandom       = auction.RandomFrom(rand.Reader)
)

// Spin rate limit per user (m2-design §5): SpinBurst at once, then one per SpinEvery.
const (
	SpinBurst = 3
	SpinEvery = 2 * time.Second
)

// Handler serves GET/PUT /api/v1/wheel and POST /api/v1/wheel/spin (m2-design §6). Routes
// are mounted behind auth.RequireUser; every query is scoped to the logged-in user.
type Handler struct {
	logger   *slog.Logger
	store    *Store
	settings *settings.Store
	// publish tells every socket of the user about a new list version and/or spin (the
	// realtime `wheel` message); nil in tests that do not need it.
	publish func(userID string, version int, spin *dto.Spin, game *dto.WheelGame)
	limit   *httpx.KeyLimiter // per user, in memory (Stage 2 moves it to Valkey)
}

// NewHandler returns a Handler. publish may be nil.
func NewHandler(logger *slog.Logger, store *Store, sett *settings.Store, publish func(userID string, version int, spin *dto.Spin, game *dto.WheelGame)) *Handler {
	return &Handler{logger: logger, store: store, settings: sett, publish: publish, limit: httpx.NewKeyLimiter(SpinEvery, SpinBurst)}
}

// Run evicts idle rate-limit buckets until ctx is done.
func (h *Handler) Run(ctx context.Context) { h.limit.Run(ctx) }

// Get handles GET /api/v1/wheel.
func (h *Handler) Get(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	out, err := h.store.Get(r.Context(), uid)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// Put handles PUT /api/v1/wheel.
func (h *Handler) Put(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	var in dto.OwnWheelWrite
	if err := httpx.DecodeJSON(r, &in); err != nil {
		httpx.WriteDecodeError(w, err) // 413 for an over-limit body, else 400
		return
	}
	out, err := h.store.Put(r.Context(), uid, in)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if h.publish != nil {
		h.publish(uid, out.Version, nil, nil)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// Spin handles POST /api/v1/wheel/spin.
func (h *Handler) Spin(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	var req dto.OwnSpinRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err) // 413 for an over-limit body, else 400
		return
	}
	if ok, wait := h.limit.Allow(uid, time.Now()); !ok {
		httpx.Shed(r)
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
		httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "too many spins; wait a moment")
		return
	}
	sett, err := h.settings.Get(r.Context(), uid)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	res, err := h.store.Spin(r.Context(), uid, req, settings.WheelRules(sett))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if h.publish != nil {
		// Also on a retry: clients play a spin whose id they do not have yet, so a repeat is
		// harmless, and it covers a first attempt that committed but never got to publish.
		sp := res.Spin
		h.publish(uid, res.Version, &sp, res.Game)
	}
	httpx.WriteJSON(w, http.StatusOK, dto.OwnSpinResult{Spin: res.Spin, Game: res.Game})
}

// CancelGame handles DELETE /api/v1/wheel/game: it gives up the game on the own list.
func (h *Handler) CancelGame(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	out, err := h.store.CancelGame(r.Context(), uid)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if h.publish != nil {
		h.publish(uid, out.Version, nil, nil)
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// userID is the logged-in user's id; without one (a route mounted without
// auth.RequireUser) it answers 401 and returns false.
func userID(w http.ResponseWriter, r *http.Request) (string, bool) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
	}
	return u.ID, ok
}

// writeError maps the store's errors (m2-design §6); unexpected ones are logged.
func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var (
		conflict *ConflictError
		de       *auction.Error
	)
	switch {
	case errors.As(err, &conflict):
		seq := int64(conflict.Current)
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeConflict, Message: "the wheel list changed elsewhere; reload it", Seq: &seq})
	case errors.Is(err, ErrBadRequest):
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "bad request")
	case errors.Is(err, ErrHandleRequired):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeHandleRequired, "pick a handle first")
	case errors.As(err, &de) && de.Code == auction.CodeInvalid:
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, de.Msg)
	case errors.As(err, &de) && de.Code == auction.CodeWheelEmpty:
		httpx.WriteError(w, http.StatusConflict, dto.CodeWheelEmpty, "the wheel list is empty")
	case errors.As(err, &de) && de.Code == auction.CodeSpinInProgress:
		httpx.WriteError(w, http.StatusConflict, dto.CodeSpinInProgress, "the previous spin has not stopped yet")
	case errors.As(err, &de) && de.Code == auction.CodeGameRunning:
		httpx.WriteError(w, http.StatusConflict, dto.CodeGameRunning, "the wheel game is not over")
	case errors.As(err, &de) && de.Code == auction.CodeSpinStale:
		httpx.WriteError(w, http.StatusConflict, dto.CodeSpinStale, "this spin was replaced by a newer one")
	default:
		h.logger.ErrorContext(r.Context(), "wheel request failed", "err", err, "route", r.Pattern, "request_id", httpx.RequestID(r.Context()))
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
	}
}
