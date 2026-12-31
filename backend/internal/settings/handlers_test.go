package settings

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

type handlerFixture struct {
	h       *Handler
	user    string
	changed []dto.Settings
}

func (f *handlerFixture) do(t *testing.T, method string, body any, withUser bool) (*httptest.ResponseRecorder, dto.ErrorBody) {
	t.Helper()
	var raw string
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		raw = string(b)
	}
	ctx := context.Background()
	if withUser {
		ctx = auth.WithUser(ctx, auth.User{ID: f.user})
	}
	req := httptest.NewRequestWithContext(ctx, method, "/api/v1/settings", strings.NewReader(raw))
	rec := httptest.NewRecorder()
	if method == http.MethodGet {
		f.h.Get(rec, req)
	} else {
		f.h.Put(rec, req)
	}
	var eb dto.ErrorBody
	if rec.Code >= 400 {
		if err := json.Unmarshal(rec.Body.Bytes(), &eb); err != nil {
			t.Fatalf("error body %q: %v", rec.Body, err)
		}
	}
	return rec, eb
}

func newHandlerFixture(t *testing.T, st *Store) *handlerFixture {
	f := &handlerFixture{user: uuid.Must(uuid.NewV7()).String()}
	f.h = &Handler{Logger: slog.New(slog.DiscardHandler), Store: st, OnChange: func(_ string, s dto.Settings) { f.changed = append(f.changed, s) }}
	return f
}

// Validation runs before the database is touched, so these need no Postgres.
func TestHandlerRejectsBadInputWith400(t *testing.T) {
	f := newHandlerFixture(t, NewStore(nil))
	for name, mod := range map[string]func(*dto.Settings){
		// M1 review M16: streamer_settings.version is int4; this was a 503 from pgx.
		"version above int4": func(s *dto.Settings) { s.Version = math.MaxInt32 + 1 },
		"no room for +1":     func(s *dto.Settings) { s.Version = math.MaxInt32 },
		"negative version":   func(s *dto.Settings) { s.Version = -1 },
		// M1 review H7.2/H7.3: the auction refuses these type labels, so settings must too.
		"NUL in type name":    func(s *dto.Settings) { s.AuctionTypes = []dto.CustomAuctionType{{ID: "a", Name: "a\x00b"}} },
		"C1 in type name":     func(s *dto.Settings) { s.AuctionTypes = []dto.CustomAuctionType{{ID: "a", Name: "a\u009fb"}} },
		"bidi in type name":   func(s *dto.Settings) { s.AuctionTypes = []dto.CustomAuctionType{{ID: "a", Name: "a‮b"}} },
		"isolate in name":     func(s *dto.Settings) { s.AuctionTypes = []dto.CustomAuctionType{{ID: "a", Name: "⁦a"}} },
		"invisible-only name": func(s *dto.Settings) { s.AuctionTypes = []dto.CustomAuctionType{{ID: "a", Name: "​"}} },
	} {
		s := Defaults()
		mod(&s)
		rec, eb := f.do(t, http.MethodPut, s, true)
		if rec.Code != http.StatusBadRequest || eb.Code != dto.CodeInvalid {
			t.Errorf("%s: %d %+v", name, rec.Code, eb)
		}
	}
	if len(f.changed) != 0 {
		t.Errorf("OnChange ran for rejected input: %+v", f.changed)
	}
	if rec, _ := f.do(t, http.MethodPut, "{", true); rec.Code != http.StatusBadRequest {
		t.Errorf("malformed body: %d", rec.Code)
	}
}

func TestHandlerWithoutUserIs401(t *testing.T) {
	f := newHandlerFixture(t, NewStore(nil))
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		if rec, eb := f.do(t, m, Defaults(), false); rec.Code != http.StatusUnauthorized || eb.Code != dto.CodeUnauthorized {
			t.Errorf("%s without a user: %d %+v", m, rec.Code, eb)
		}
	}
}

func TestHandlerStoresAndConflicts(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	f := newHandlerFixture(t, NewStore(pool))
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, f.user); err != nil {
		t.Fatal(err)
	}
	// M1 review L17: without a handle, any version is handle_required (was 409 for version > 0).
	for _, v := range []int{0, 1, 7} {
		s := Defaults()
		s.Version = v
		if rec, eb := f.do(t, http.MethodPut, s, true); rec.Code != http.StatusForbidden || eb.Code != dto.CodeHandleRequired {
			t.Errorf("handle-less put version %d: %d %+v", v, rec.Code, eb)
		}
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'handler_user')`, f.user); err != nil {
		t.Fatal(err)
	}
	// With a handle but nothing stored, a made-up version is a conflict at version 0.
	s := Defaults()
	s.Version = 3
	rec, eb := f.do(t, http.MethodPut, s, true)
	if rec.Code != http.StatusConflict || eb.Code != dto.CodeConflict || eb.Seq == nil || *eb.Seq != 0 {
		t.Fatalf("unknown version: %d %+v", rec.Code, eb)
	}
	s.Version = 0
	s.AuctionTypes = []dto.CustomAuctionType{{ID: "board", Name: " Board   games "}}
	rec, _ = f.do(t, http.MethodPut, s, true)
	if rec.Code != http.StatusOK || len(f.changed) != 1 || f.changed[0].Version != 1 || f.changed[0].AuctionTypes[0].Name != "Board games" {
		t.Fatalf("first put: %d %s; changed %+v", rec.Code, rec.Body, f.changed)
	}
	if rec, eb := f.do(t, http.MethodPut, s, true); rec.Code != http.StatusConflict || eb.Seq == nil || *eb.Seq != 1 {
		t.Fatalf("stale put: %d %+v", rec.Code, eb)
	}
	rec, _ = f.do(t, http.MethodGet, nil, true)
	var got dto.Settings
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || got.Version != 1 {
		t.Fatalf("get: %d %s %v", rec.Code, rec.Body, err)
	}

	// A tab from before the wheel games keeps the switches it does not know.
	got.Wheel.Verifiable = true
	if rec, _ := f.do(t, http.MethodPut, got, true); rec.Code != http.StatusOK {
		t.Fatalf("put: %d %s", rec.Code, rec.Body)
	}
	raw, _ := json.Marshal(got)
	var old map[string]any
	_ = json.Unmarshal(raw, &old)
	old["version"] = 2
	wheel := old["wheel"].(map[string]any)
	for _, k := range []string{"format", "group", "show", "roundMs", "autoNext", "hideOut", "verifiable"} {
		delete(wheel, k)
	}
	if rec, _ := f.do(t, http.MethodPut, old, true); rec.Code != http.StatusOK {
		t.Fatalf("old tab: %d %s", rec.Code, rec.Body)
	}
	if last := f.changed[len(f.changed)-1].Wheel; !last.AutoNext || !last.Verifiable || last.Format != "normal" {
		t.Fatalf("after the old tab saved: %+v", last)
	}

	// M1 review L17: a database failure is 503 with Retry-After, like the engine routes.
	pool.Close()
	for _, m := range []string{http.MethodGet, http.MethodPut} {
		body := Defaults()
		rec, eb := f.do(t, m, body, true)
		if rec.Code != http.StatusServiceUnavailable || eb.Code != dto.CodeUnavailable || rec.Header().Get("Retry-After") != "1" {
			t.Errorf("%s with the database gone: %d %+v %v", m, rec.Code, eb, rec.Header())
		}
	}
}
