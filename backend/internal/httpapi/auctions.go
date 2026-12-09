package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/saves"
)

// auctionHandlers serve /api/v1/auctions and /api/v1/saves (docs/architecture/m1-design.md §5).
type auctionHandlers struct {
	logger *slog.Logger
	engine *engine.Engine
	saves  *saves.Store
	ent    auction.Entitlements // the bounds a save is checked against (those of lots.replace)
	// hidden reads auctions.public_hidden for GET …/{id} (nil: never hidden).
	hidden func(ctx context.Context, auctionID string) (bool, error)

	verifyMu    sync.Mutex
	verifyLast  map[string]time.Time // user → last verify, for the 1 per 10 s limit
	verifySwept time.Time            // last sweep of verifyLast
}

const verifyEvery = 10 * time.Second

// withUser passes the logged-in user's id to f; without one (a route mounted without
// auth.RequireUser) it answers 401.
func withUser(f func(w http.ResponseWriter, r *http.Request, uid string)) http.Handler {
	return auth.RequireUser(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := auth.UserFrom(r.Context())
		if !ok {
			httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
			return
		}
		f(w, r, u.ID)
	}))
}

// writeEngineError writes the §4.9 status and body; internal errors are logged.
func (h *auctionHandlers) writeEngineError(w http.ResponseWriter, r *http.Request, err error) {
	status, body := engine.ErrorResponse(err)
	if secs, ok := engine.RetryAfterSeconds(err); ok && status == http.StatusTooManyRequests {
		w.Header().Set("Retry-After", strconv.Itoa(secs))
	}
	if status >= 500 {
		level := slog.LevelWarn
		if status == http.StatusInternalServerError {
			level = slog.LevelError
		}
		h.logger.Log(r.Context(), level, "auction request failed", "err", err, "route", r.Pattern, "request_id", httpx.RequestID(r.Context()))
		if status == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "1")
		}
	}
	httpx.WriteJSON(w, status, body)
}

func (h *auctionHandlers) create(w http.ResponseWriter, r *http.Request, uid string) {
	var req dto.CreateAuctionRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err) // 413 for an over-limit body, else 400
		return
	}
	sum, err := h.engine.Create(r.Context(), uid, req)
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, sum)
}

func (h *auctionHandlers) current(w http.ResponseWriter, r *http.Request, uid string) {
	sum, err := h.engine.Current(r.Context(), uid)
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto.CurrentAuction{Auction: sum})
}

func (h *auctionHandlers) list(w http.ResponseWriter, r *http.Request, uid string) {
	q := r.URL.Query()
	if q.Get("status") != "ended" {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "status=ended is required")
		return
	}
	limit := 20
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 50 {
			httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "limit must be 1 to 50")
			return
		}
		limit = n
	}
	list, err := h.engine.List(r.Context(), uid, q.Get("cursor"), limit)
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (h *auctionHandlers) get(w http.ResponseWriter, r *http.Request, uid string) {
	st, err := h.engine.State(r.Context(), uid, r.PathValue("id"))
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	if h.hidden != nil {
		// After State, which checked the user's access. A wrong "not hidden" could make a
		// streamer think a hidden auction is public: no guess, 503.
		if st.Hidden, err = h.hidden(r.Context(), st.Auction.ID); err != nil {
			h.logger.ErrorContext(r.Context(), "auction hidden flag", "auction", st.Auction.ID, "err", err)
			httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
			return
		}
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (h *auctionHandlers) command(w http.ResponseWriter, r *http.Request, uid string) {
	var req dto.CommandRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err) // 413 for an over-limit body, else 400
		return
	}
	res, err := h.engine.Submit(r.Context(), uid, r.PathValue("id"), req)
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *auctionHandlers) verify(w http.ResponseWriter, r *http.Request, uid string) {
	h.verifyMu.Lock()
	now := time.Now()
	if last, ok := h.verifyLast[uid]; ok && now.Sub(last) < verifyEvery {
		h.verifyMu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil((verifyEvery-now.Sub(last)).Seconds())))))
		httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "verify at most once every 10 seconds")
		return
	}
	h.verifyLast[uid] = now
	// Keep the map small, but sweep it at most once per window rather than on every call
	// under the global lock (M1 review L18).
	if now.Sub(h.verifySwept) >= verifyEvery {
		h.verifySwept = now
		for k, t := range h.verifyLast {
			if now.Sub(t) >= verifyEvery {
				delete(h.verifyLast, k)
			}
		}
	}
	h.verifyMu.Unlock()
	res, err := h.engine.Verify(r.Context(), uid, r.PathValue("id"))
	if err != nil {
		if errors.Is(err, engine.ErrNotFound) || errors.Is(err, engine.ErrForbidden) {
			// Nothing was replayed: a mistyped id does not cost the user their quota.
			h.verifyMu.Lock()
			if h.verifyLast[uid].Equal(now) {
				delete(h.verifyLast, uid)
			}
			h.verifyMu.Unlock()
		}
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// --- saves (§8.2) -------------------------------------------------------------------------

func (h *auctionHandlers) writeSaveError(w http.ResponseWriter, r *http.Request, err error) {
	var (
		inv *saves.InvalidError
		de  *auction.Error
	)
	switch {
	case errors.As(err, &de):
		// The domain's checks of the table (auction.ValidateSavedLots): 400 invalid, or 409
		// limit with "lots"/"bids", as lots.replace answers.
		h.writeEngineError(w, r, err)
	case errors.As(err, &inv):
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, inv.Msg)
	case errors.Is(err, saves.ErrNotFound):
		httpx.WriteError(w, http.StatusNotFound, dto.CodeNotFound, "no such save")
	case errors.Is(err, saves.ErrNameTaken):
		httpx.WriteError(w, http.StatusConflict, dto.CodeSaveNameTaken, "a save with this name exists")
	case errors.Is(err, saves.ErrReadonly):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeSaveReadonly, "autosave and safety slots are read-only")
	case errors.Is(err, saves.ErrLimit):
		httpx.WriteJSON(w, http.StatusConflict, dto.ErrorBody{Code: dto.CodeLimit, Message: "at most 50 named saves", Limit: dto.LimitSaves})
	case errors.Is(err, saves.ErrHandleRequired):
		httpx.WriteError(w, http.StatusForbidden, dto.CodeHandleRequired, "pick a handle first")
	default:
		h.logger.ErrorContext(r.Context(), "saves request failed", "err", err, "request_id", httpx.RequestID(r.Context()))
		w.Header().Set("Retry-After", "1")
		httpx.WriteError(w, http.StatusServiceUnavailable, dto.CodeUnavailable, "try again")
	}
}

func (h *auctionHandlers) listSaves(w http.ResponseWriter, r *http.Request, uid string) {
	list, err := h.saves.List(r.Context(), uid)
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (h *auctionHandlers) getSave(w http.ResponseWriter, r *http.Request, uid string) {
	s, err := h.saves.Get(r.Context(), uid, r.PathValue("id"))
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

// saveContent reads a SaveWriteRequest: a valid name and exactly one source.
func (h *auctionHandlers) saveContent(w http.ResponseWriter, r *http.Request, uid string) (string, saves.Content, bool) {
	var req dto.SaveWriteRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteDecodeError(w, err) // 413 for an over-limit body, else 400
		return "", saves.Content{}, false
	}
	name, err := saves.CleanName(req.Name)
	if err != nil {
		h.writeSaveError(w, r, err)
		return "", saves.Content{}, false
	}
	if (req.Lots == nil) == (req.FromAuctionID == "") {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "send exactly one of lots and fromAuctionId")
		return "", saves.Content{}, false
	}
	c := saves.Content{AuctionType: "other", Lots: req.Lots}
	if req.FromAuctionID != "" && h.engine == nil {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeInvalid, "fromAuctionId is not available")
		return "", saves.Content{}, false
	}
	if req.FromAuctionID != "" {
		sum, table, err := h.engine.Table(r.Context(), uid, req.FromAuctionID)
		if err != nil {
			h.writeEngineError(w, r, err)
			return "", saves.Content{}, false
		}
		c = saves.Content{AuctionType: sum.Type, TypeLabel: sum.TypeLabel, Lots: table}
	}
	lots, err := saves.ValidateLots(c.Lots, h.ent)
	if err != nil {
		h.writeSaveError(w, r, err)
		return "", saves.Content{}, false
	}
	c.Lots = lots
	return name, c, true
}

func (h *auctionHandlers) createSave(w http.ResponseWriter, r *http.Request, uid string) {
	name, c, ok := h.saveContent(w, r, uid)
	if !ok {
		return
	}
	s, err := h.saves.Create(r.Context(), uid, name, c)
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, s)
}

func (h *auctionHandlers) overwriteSave(w http.ResponseWriter, r *http.Request, uid string) {
	name, c, ok := h.saveContent(w, r, uid)
	if !ok {
		return
	}
	s, err := h.saves.Overwrite(r.Context(), uid, r.PathValue("id"), name, c)
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

func (h *auctionHandlers) deleteSave(w http.ResponseWriter, r *http.Request, uid string) {
	if err := h.saves.Delete(r.Context(), uid, r.PathValue("id")); err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
