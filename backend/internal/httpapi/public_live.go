package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/publicpage"
)

// PublicLiveSource builds public live boards (engine.Engine).
type PublicLiveSource interface {
	PublicLive(ctx context.Context, auctionID string, r engine.PublicRules) (engine.PublicSnapshot, error)
}

// PublicLive handles GET /api/public/s/{handle}/live (m5-design §3.3): the live board of
// the streamer's running auction from the engine's cache, or `state: "none"`.
type PublicLive struct {
	resolve *PublicResolve
	source  PublicLiveSource
	now     func() time.Time
}

// NewPublicLive returns the live board handler (Deps.PublicLive).
func NewPublicLive(logger *slog.Logger, pages *publicpage.Resolver, source PublicLiveSource) *PublicLive {
	return &PublicLive{resolve: &PublicResolve{Logger: logger, Pages: pages}, source: source, now: time.Now}
}

// PublicRulesOf are the live board's rules for a resolved page: totals need the Live totals
// switch and the board's Hide amounts off, chances also Show chances (§3.2, PD5-2).
func PublicRulesOf(p publicpage.Page) engine.PublicRules {
	totals := p.Settings.ShowLiveTotals && !p.HideAmounts
	return engine.PublicRules{
		ShowTotals:    totals,
		ShowChances:   totals && p.ShowChances,
		ShowNicknames: p.Settings.ShowNicknames,
		Profanity:     p.Settings.ProfanityFilter,
		Version:       int64(p.Settings.Version)<<20 + int64(p.SettingsVersion),
	}
}

func (h *PublicLive) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, err := canonicalQuery(r.URL.RawQuery, nil); err != nil {
		badQuery(w, r, err) // every spelling would be its own cache entry
		return
	}
	page, ok := h.resolve.Page(w, r, httpx.CacheLive, false)
	if !ok {
		return
	}
	if page.LiveAuctionID == "" || page.LiveHidden {
		h.none(w, page.Handle)
		return
	}
	snap, err := h.source.PublicLive(r.Context(), page.LiveAuctionID, PublicRulesOf(page))
	switch {
	case errors.Is(err, engine.ErrNotFound):
		h.none(w, page.Handle) // ended since the handle was resolved
		return
	case errors.Is(err, engine.ErrBlocked):
		// Blocked since the handle was resolved (the resolution is cached 5 s).
		httpx.PublicCache(w, httpx.CacheLive, page.Handle)
		httpx.WriteError(w, http.StatusNotFound, dto.CodeStreamerUnavailable, "this page is unavailable")
		return
	case err != nil:
		h.resolve.unavailable(w, r, "live", err)
		return
	}
	httpx.PublicCache(w, httpx.CacheLive, page.Handle)
	hd := w.Header()
	if snap.ETag != "" {
		hd.Set("ETag", snap.ETag)
		if etagMatch(r.Header.Get("If-None-Match"), snap.ETag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	hd.Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(snap.Body)
}

// none answers "no live auction" (none running, or the streamer hid it), cached 5 s.
func (h *PublicLive) none(w http.ResponseWriter, handle string) {
	httpx.PublicCache(w, httpx.CacheLiveNone, handle)
	httpx.WriteJSON(w, http.StatusOK, dto.PublicLive{
		State: dto.PublicLiveNone, ServerTimeMs: h.now().UnixMilli(), Lots: []dto.PublicLot{},
	})
}

// etagMatch is the weak comparison of If-None-Match (RFC 9110 §13.1.2) against etag.
// Entity-tags may contain commas inside the opaque quoted string, so splitting happens only
// at commas outside double quotes.
func etagMatch(header, etag string) bool {
	if header == "" {
		return false
	}
	want := strings.TrimPrefix(etag, "W/")
	start := 0
	inQuotes := false
	for i := 0; i <= len(header); i++ {
		if i < len(header) {
			switch header[i] {
			case '"':
				inQuotes = !inQuotes
			case ',':
				if inQuotes {
					continue
				}
			default:
				continue
			}
		}
		if i < len(header) && header[i] != ',' {
			continue
		}
		t := strings.TrimSpace(header[start:i])
		if t == "*" || strings.TrimPrefix(t, "W/") == want {
			return true
		}
		start = i + 1
	}
	return false
}
