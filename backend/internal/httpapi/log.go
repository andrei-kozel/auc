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

// auctionLog serves the event log from the engine (M4-04, m4-design §7.1). The rollback
// preview and the state at a seq answer 501 until M4-06.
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

func (auctionLog) RollbackPreview(w http.ResponseWriter, r *http.Request) { notImplemented(w, r) }
func (auctionLog) StateAt(w http.ResponseWriter, r *http.Request)         { notImplemented(w, r) }
