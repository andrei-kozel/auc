package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/publicpage"
)

// fakeLive is the engine's side of the live board.
type fakeLive struct {
	snap  engine.PublicSnapshot
	err   error
	calls int
	id    string
	rules engine.PublicRules
}

func (f *fakeLive) PublicLive(_ context.Context, id string, r engine.PublicRules) (engine.PublicSnapshot, error) {
	f.calls++
	f.id, f.rules = id, r
	return f.snap, f.err
}

const (
	liveBrowser = "public, max-age=1"
	liveEdge    = "max-age=1, stale-if-error=60"
	noneBrowser = "public, max-age=5"
	noneEdge    = "max-age=5"
)

// TestPublicLiveHandler: GET /api/public/s/{handle}/live (m5-design §3.1, §3.3, §4.2).
func TestPublicLiveHandler(t *testing.T) {
	pool := dbtest.New(t)
	pages := publicpage.NewResolver(pool)
	src := &fakeLive{snap: engine.PublicSnapshot{Body: []byte(`{"state":"live","serverTimeMs":1,"lots":[]}`), ETag: `W/"x-3-1-ab"`, Seq: 3}}
	f := &publicFixture{t: t, pool: pool, h: newRouterFixture(t, func(d *Deps) {
		d.Pool = pool
		d.PublicPages = pages
		d.PublicLive = NewPublicLive(slog.Default(), pages, src)
	}).handler}

	none := func(rec *httptest.ResponseRecorder, tag string) {
		t.Helper()
		wantPublic(t, rec, http.StatusOK, "", noneBrowser, noneEdge, tag)
		var b dto.PublicLive
		if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil || b.State != dto.PublicLiveNone || b.ServerTimeMs == 0 || b.Lots == nil {
			t.Fatalf("none body %s", rec.Body)
		}
	}

	// No live auction: none, cached 5 s, the engine not asked.
	s := f.streamer("live_one")
	none(f.get("/api/public/s/live_one/live"), "s:live_one,live")
	if src.calls != 0 {
		t.Fatal("engine asked without a live auction")
	}

	if rec := f.get("/api/public/s/live_one/live?x=1"); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown parameter: %d", rec.Code)
	}

	// A live auction with stored settings and board switches: the rules.
	auctionID := uuid.NewString()
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Live', 'games', now())`, auctionID, s)
	f.exec(`INSERT INTO public_settings (streamer_id, version, show_nicknames, show_live_totals, profanity_filter) VALUES ($1, 3, true, true, false)`, s)
	f.exec(`INSERT INTO streamer_settings (streamer_id, version, settings) VALUES ($1, 7, '{"display":{"hideAmounts":false,"showChances":false}}')`, s)
	pages.Invalidate("live_one")
	rec := f.get("/api/public/s/live_one/live")
	wantPublic(t, rec, http.StatusOK, "", liveBrowser, liveEdge, "s:live_one,live")
	if rec.Body.String() != string(src.snap.Body) || rec.Header().Get("ETag") != src.snap.ETag || rec.Header().Get("Content-Type") != "application/json; charset=utf-8" {
		t.Fatalf("live %v %s", rec.Header(), rec.Body)
	}
	want := engine.PublicRules{ShowTotals: true, ShowChances: false, ShowNicknames: true, Profanity: false, Version: 3<<20 + 7}
	if src.id != auctionID || src.rules != want {
		t.Fatalf("asked %s %+v, want %+v", src.id, src.rules, want)
	}

	// If-None-Match: 304 with the cache headers; a list, weak or strong, matches.
	for _, inm := range []string{src.snap.ETag, `"x-3-1-ab"`, `"other", W/"x-3-1-ab"`, "*"} {
		r := httptest.NewRequest("GET", "/api/public/s/live_one/live", nil)
		r.Header.Set("If-None-Match", inm)
		rec := httptest.NewRecorder()
		f.h.ServeHTTP(rec, r)
		wantPublic(t, rec, http.StatusNotModified, "", liveBrowser, liveEdge, "s:live_one,live")
		if rec.Body.Len() != 0 {
			t.Fatalf("304 with a body for %q", inm)
		}
	}
	r := httptest.NewRequest("GET", "/api/public/s/live_one/live", nil)
	r.Header.Set("If-None-Match", `"x-2-1-ab"`)
	rec = httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("stale etag: %d", rec.Code)
	}

	// No ETag (running timer): never 304.
	src.snap.ETag = ""
	r = httptest.NewRequest("GET", "/api/public/s/live_one/live", nil)
	r.Header.Set("If-None-Match", "*")
	rec = httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || rec.Header().Get("ETag") != "" {
		t.Fatalf("running: %d %v", rec.Code, rec.Header())
	}

	// The engine's answers: ended since the resolution → none; blocked → 404
	// streamer_unavailable; anything else → 503, not cached.
	src.err = engine.ErrNotFound
	none(f.get("/api/public/s/live_one/live"), "s:live_one,live")
	src.err = engine.ErrBlocked
	wantPublic(t, f.get("/api/public/s/live_one/live"), http.StatusNotFound, dto.CodeStreamerUnavailable, liveBrowser, liveEdge, "s:live_one,live")
	src.err = errors.New("database down")
	rec = f.get("/api/public/s/live_one/live")
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Cache-Tag") != "" {
		t.Fatalf("unavailable: %d %v", rec.Code, rec.Header())
	}
	src.err = nil

	// Board switches: Hide amounts hides totals and chances.
	f.exec(`UPDATE streamer_settings SET version = 8, settings = '{"display":{"hideAmounts":true,"showChances":true}}' WHERE streamer_id = $1`, s)
	pages.Invalidate("live_one")
	f.get("/api/public/s/live_one/live")
	if src.rules.ShowTotals || src.rules.ShowChances || src.rules.Version != 3<<20+8 {
		t.Fatalf("hide amounts: %+v", src.rules)
	}

	// The streamer hid the live auction: none, without asking the engine.
	f.exec(`UPDATE auctions SET public_hidden = true WHERE id = $1`, auctionID)
	pages.Invalidate("live_one")
	calls := src.calls
	none(f.get("/api/public/s/live_one/live"), "s:live_one,live")
	if src.calls != calls {
		t.Fatal("engine asked for a hidden auction")
	}

	// Private: 404 private with the none class; blocked: 404 streamer_unavailable.
	f.exec(`UPDATE public_settings SET private = true WHERE streamer_id = $1`, s)
	pages.Invalidate("live_one")
	wantPublic(t, f.get("/api/public/s/live_one/live"), http.StatusNotFound, dto.CodePrivate, noneBrowser, noneEdge, "s:live_one,live")
	f.exec(`UPDATE users SET blocked_at = now() WHERE id = $1`, s)
	pages.Invalidate("live_one")
	wantPublic(t, f.get("/api/public/s/live_one/live"), http.StatusNotFound, dto.CodeStreamerUnavailable, liveBrowser, liveEdge, "s:live_one,live")
	if src.calls != calls {
		t.Fatal("engine asked for a private or blocked page")
	}
}

func TestEtagMatchQuotedCommas(t *testing.T) {
	if etagMatch(`"a,*,b"`, `W/"other"`) {
		t.Fatal("comma-wrapped wildcard inside quoted tag must not match")
	}
	if !etagMatch(`"a,*,b", W/"target"`, `W/"target"`) {
		t.Fatal("second tag after quoted comma tag should match")
	}
	if !etagMatch(`*`, `W/"target"`) {
		t.Fatal("standalone wildcard should match")
	}
	if !etagMatch(`"a,b"`, `W/"a,b"`) {
		t.Fatal("weak comparison of tag containing comma should match")
	}
}
