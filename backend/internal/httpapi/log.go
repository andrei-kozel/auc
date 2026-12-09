package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"auc/backend/internal/auth"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// auctionLog serves the event log (M4-04), the rollback preview and the state at a seq
// (M4-06) from the engine (m4-design §7.1).
type auctionLog struct {
	h *auctionHandlers
}

// Events is GET /api/v1/auctions/{id}/events?before=&limit=&actor=&categories=: categories
// are comma-separated. The engine decides who may read it and validates the filter.
func (l auctionLog) Events(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
		return
	}
	q := r.URL.Query()
	var lq engine.LogQuery
	for _, p := range []struct {
		name string
		set  func(int64)
	}{
		{"before", func(v int64) { lq.Before = v }},
		{"limit", func(v int64) { lq.Limit = int(v) }},
	} {
		raw := q.Get(p.name)
		if raw == "" {
			continue
		}
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v <= 0 {
			httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, p.name+" must be a positive integer")
			return
		}
		p.set(v)
	}
	lq.Actor = q.Get("actor")
	if raw := q.Get("categories"); raw != "" {
		lq.Categories = strings.Split(raw, ",")
	}
	out, err := l.h.engine.Log(r.Context(), u.ID, r.PathValue("id"), lq)
	if err != nil {
		l.h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// seqParam reads the required positive integer query parameter name, or answers 400.
func seqParam(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	v, err := strconv.ParseInt(r.URL.Query().Get(name), 10, 64)
	if err != nil || v <= 0 {
		httpx.WriteError(w, http.StatusBadRequest, dto.CodeBadRequest, name+" must be a positive integer")
		return 0, false
	}
	return v, true
}

// RollbackPreview is GET /api/v1/auctions/{id}/rollback-preview?toSeq= (m4-design §6.4,
// §7.1): what rollback{toSeq} would do now, with the names of the people it reverts. The
// engine decides who may (Roll back with Undo others) and answers 409 ended, 429 and 503 busy.
func (l auctionLog) RollbackPreview(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
		return
	}
	toSeq, ok := seqParam(w, r, "toSeq")
	if !ok {
		return
	}
	out, err := l.h.engine.RollbackPreview(r.Context(), u.ID, r.PathValue("id"), toSeq)
	if err != nil {
		l.h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}

// StateAt is GET /api/v1/auctions/{id}/state?atSeq= (m4-design §6.6): the auction as it was
// right after event atSeq, in the caller's audience. The engine decides who may (Roll back).
func (l auctionLog) StateAt(w http.ResponseWriter, r *http.Request) {
	u, ok := auth.UserFrom(r.Context())
	if !ok {
		httpx.WriteError(w, http.StatusUnauthorized, dto.CodeUnauthorized, "log in first")
		return
	}
	atSeq, ok := seqParam(w, r, "atSeq")
	if !ok {
		return
	}
	out, err := l.h.engine.StateAt(r.Context(), u.ID, r.PathValue("id"), atSeq)
	if err != nil {
		l.h.writeEngineError(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, out)
}
