package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/publicpage"
)

// publicFixture is the router with real handle resolution on a test database.
type publicFixture struct {
	t    *testing.T
	pool *pgxpool.Pool
	h    http.Handler
}

func newPublicFixture(t *testing.T) *publicFixture {
	t.Helper()
	pool := dbtest.New(t)
	f := newRouterFixture(t, func(d *Deps) {
		d.Pool = pool
		d.PublicPages = publicpage.NewResolver(pool)
	})
	return &publicFixture{t: t, pool: pool, h: f.handler}
}

func (f *publicFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *publicFixture) streamer(handle string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.exec(`INSERT INTO users (id) VALUES ($1)`, id)
	f.exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1, $2, $3)`,
		uuid.NewString(), id, "Shown "+handle)
	f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle)
	return id
}

// get requests path anonymously, but with a session cookie, which public routes ignore.
func (f *publicFixture) get(path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.RemoteAddr = "203.0.113.9:4444"
	r.AddCookie(&http.Cookie{Name: "__Host-auc_session", Value: "whatever"})
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	return rec
}

func wantPublic(t *testing.T, rec *httptest.ResponseRecorder, status int, code, browser, edge, tag string) {
	t.Helper()
	h := rec.Header()
	if rec.Code != status || h.Get("Cache-Control") != browser || h.Get("Cloudflare-CDN-Cache-Control") != edge || h.Get("Cache-Tag") != tag {
		t.Fatalf("got %d %v %s; want %d %q %q %q", rec.Code, h, rec.Body, status, browser, edge, tag)
	}
	if h.Get("Set-Cookie") != "" {
		t.Fatalf("public response sets a cookie: %v", h)
	}
	if code != "" {
		var body dto.ErrorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Code != code {
			t.Fatalf("code = %q, want %q", body.Code, code)
		}
	}
}

const (
	historyBrowser = "public, max-age=30"
	historyEdge    = "max-age=3600, stale-if-error=86400"
)

// TestPublicProfile: GET /api/public/s/{handle} with the M5 headers and tags (m5-design §3.1,
// §4.2): canonical handles only, private pages answer 200 private, blocked streamers 404
// streamer_unavailable, unknown handles a short edge TTL.
func TestPublicProfile(t *testing.T) {
	f := newPublicFixture(t)
	s := f.streamer("profile_one")
	f.exec(`INSERT INTO public_settings (streamer_id, version, show_nicknames, show_history_totals) VALUES ($1, 1, true, true)`, s)

	rec := f.get("/api/public/s/profile_one")
	wantPublic(t, rec, http.StatusOK, "", historyBrowser, historyEdge, "s:profile_one")
	var p dto.PublicStreamer
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if p != (dto.PublicStreamer{Handle: "profile_one", DisplayName: "Shown profile_one", ShowNicknames: true, ShowTotals: true}) {
		t.Fatalf("profile = %+v", p)
	}

	wantPublic(t, f.get("/api/public/s/Profile_One"), http.StatusNotFound, dto.CodeNotFound, historyBrowser, historyEdge, "")
	wantPublic(t, f.get("/api/public/s/ab"), http.StatusNotFound, dto.CodeNotFound, historyBrowser, historyEdge, "")
	wantPublic(t, f.get("/api/public/s/nobody_here"), http.StatusNotFound, dto.CodeNotFound, historyBrowser, "max-age=60", "")

	priv := f.streamer("profile_private")
	f.exec(`INSERT INTO public_settings (streamer_id, version, private, show_nicknames, show_history_totals) VALUES ($1, 1, true, true, true)`, priv)
	rec = f.get("/api/public/s/profile_private")
	wantPublic(t, rec, http.StatusOK, "", historyBrowser, historyEdge, "s:profile_private")
	p = dto.PublicStreamer{}
	_ = json.Unmarshal(rec.Body.Bytes(), &p)
	if !p.Private || p.ShowNicknames || p.ShowTotals {
		t.Fatalf("private profile = %+v", p)
	}

	blocked := f.streamer("profile_blocked")
	f.exec(`UPDATE users SET blocked_at = now() WHERE id = $1`, blocked)
	wantPublic(t, f.get("/api/public/s/profile_blocked"), http.StatusNotFound, dto.CodeStreamerUnavailable, historyBrowser, historyEdge, "s:profile_blocked")
}

// TestPublicProfileRefusesWithoutQuery: non-canonical spellings (case, "@", spaces) and
// reserved handles are answered 404 with cache headers and never reach the resolver (M0 L3,
// M1 review L2; these moved here with the profile from auth.Handler.PublicStreamer).
func TestPublicProfileRefusesWithoutQuery(t *testing.T) {
	p := &PublicResolve{} // no resolver: a lookup would panic
	for _, raw := range []string{"Cool_Streamer", "@cool_streamer", " cool_streamer", "cool_streamer%20", "admin", "webhooks", "settings"} {
		r := httptest.NewRequest("GET", "/api/public/s/x", nil)
		r.SetPathValue("handle", raw)
		rec := httptest.NewRecorder()
		p.Profile(rec, r)
		if rec.Code != http.StatusNotFound || rec.Header().Get("Cache-Control") != historyBrowser {
			t.Errorf("handle %q → %d %v", raw, rec.Code, rec.Header())
		}
	}
}
