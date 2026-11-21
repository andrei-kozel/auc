package httpapi

import (
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"auc/backend/internal/auth"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/saves"
)

// auctionHandlers serve /api/v1/auctions and /api/v1/saves (docs/architecture/m1-design.md §5).
type auctionHandlers struct {
	logger  *slog.Logger
	engine  *engine.Engine
	saves   *saves.Store
	maxLots int

	verifyMu   sync.Mutex
	verifyLast map[string]time.Time // user → last verify, for the 1 per 10 s limit
}

const verifyEvery = 10 * time.Second

func userID(r *http.Request) string {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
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

func (h *auctionHandlers) create(w http.ResponseWriter, r *http.Request) {
	var req dto.CreateAuctionRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "invalid JSON body")
		return
	}
	sum, err := h.engine.Create(r.Context(), userID(r), req)
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, sum)
}

func (h *auctionHandlers) current(w http.ResponseWriter, r *http.Request) {
	sum, err := h.engine.Current(r.Context(), userID(r))
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, dto.CurrentAuction{Auction: sum})
}

func (h *auctionHandlers) list(w http.ResponseWriter, r *http.Request) {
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
	list, err := h.engine.List(r.Context(), userID(r), q.Get("cursor"), limit)
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (h *auctionHandlers) get(w http.ResponseWriter, r *http.Request) {
	st, err := h.engine.State(r.Context(), userID(r), r.PathValue("id"))
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, st)
}

func (h *auctionHandlers) command(w http.ResponseWriter, r *http.Request) {
	var req dto.CommandRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "invalid JSON body")
		return
	}
	res, err := h.engine.Submit(r.Context(), userID(r), r.PathValue("id"), req)
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (h *auctionHandlers) verify(w http.ResponseWriter, r *http.Request) {
	uid := userID(r)
	h.verifyMu.Lock()
	now := time.Now()
	if last, ok := h.verifyLast[uid]; ok && now.Sub(last) < verifyEvery {
		h.verifyMu.Unlock()
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil((verifyEvery-now.Sub(last)).Seconds())))))
		httpx.WriteError(w, http.StatusTooManyRequests, dto.CodeRateLimited, "verify at most once every 10 seconds")
		return
	}
	h.verifyLast[uid] = now
	for k, t := range h.verifyLast { // keep the map small
		if now.Sub(t) >= verifyEvery {
			delete(h.verifyLast, k)
		}
	}
	h.verifyMu.Unlock()
	res, err := h.engine.Verify(r.Context(), uid, r.PathValue("id"))
	if err != nil {
		h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// --- saves (§8.2) -------------------------------------------------------------------------

func (h *auctionHandlers) writeSaveError(w http.ResponseWriter, r *http.Request, err error) {
	var inv *saves.InvalidError
	switch {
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

func (h *auctionHandlers) listSaves(w http.ResponseWriter, r *http.Request) {
	list, err := h.saves.List(r.Context(), userID(r))
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, list)
}

func (h *auctionHandlers) getSave(w http.ResponseWriter, r *http.Request) {
	s, err := h.saves.Get(r.Context(), userID(r), r.PathValue("id"))
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

// saveContent reads a SaveWriteRequest: a valid name and exactly one source.
func (h *auctionHandlers) saveContent(w http.ResponseWriter, r *http.Request) (string, saves.Content, bool) {
	var req dto.SaveWriteRequest
	if err := httpx.DecodeJSON(r, &req); err != nil {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, "invalid JSON body")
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
	if req.FromAuctionID != "" {
		sum, table, err := h.engine.Table(r.Context(), userID(r), req.FromAuctionID)
		if err != nil {
			h.writeEngineError(w, r, err)
			return "", saves.Content{}, false
		}
		c = saves.Content{AuctionType: sum.Type, TypeLabel: sum.TypeLabel, Lots: table}
	}
	if err := saves.ValidateLots(c.Lots, h.maxLots); err != nil {
		h.writeSaveError(w, r, err)
		return "", saves.Content{}, false
	}
	return name, c, true
}

func (h *auctionHandlers) createSave(w http.ResponseWriter, r *http.Request) {
	name, c, ok := h.saveContent(w, r)
	if !ok {
		return
	}
	s, err := h.saves.Create(r.Context(), userID(r), name, c)
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, s)
}

func (h *auctionHandlers) overwriteSave(w http.ResponseWriter, r *http.Request) {
	name, c, ok := h.saveContent(w, r)
	if !ok {
		return
	}
	s, err := h.saves.Overwrite(r.Context(), userID(r), r.PathValue("id"), name, c)
	if err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

func (h *auctionHandlers) deleteSave(w http.ResponseWriter, r *http.Request) {
	if err := h.saves.Delete(r.Context(), userID(r), r.PathValue("id")); err != nil {
		h.writeSaveError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
