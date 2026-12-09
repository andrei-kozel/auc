package publicpage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	h        *Handler
	resolver *Resolver
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	pool := dbtest.New(t)
	res := NewResolver(pool)
	return &fixture{t: t, pool: pool, resolver: res,
		h: &Handler{Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Store: NewStore(pool, nil), Resolver: res}}
}

func (f *fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

// streamer creates a user with a Twitch login and, with a handle, a streamer row.
func (f *fixture) streamer(handle string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.exec(`INSERT INTO users (id) VALUES ($1)`, id)
	f.exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1, $2, $3)`,
		uuid.NewString(), id, "Name_"+handle)
	if handle != "" {
		f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle)
	}
	return id
}

func (f *fixture) participant(streamerID, nickname string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', $3, $4)`,
		id, streamerID, uuid.NewString(), nickname)
	return id
}

func (f *fixture) auction(streamerID string, live bool) string {
	f.t.Helper()
	id := uuid.NewString()
	if live {
		f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Live one', 'games', now())`, id, streamerID)
	} else {
		f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at, status, ended_at, end_method, final_seq)
			VALUES ($1, $2, 'Ended one', 'games', now() - interval '1 hour', 'ended', now(), 'none', 1)`, id, streamerID)
	}
	return id
}

func (f *fixture) tags() []string {
	f.t.Helper()
	rows, err := f.pool.Query(context.Background(), `SELECT tag FROM cdn_purges ORDER BY tag`)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		out = append(out, s)
	}
	f.exec(`DELETE FROM cdn_purges`)
	return out
}

func (f *fixture) call(h http.HandlerFunc, userID, method, path string, body any, pathValues ...string) *httptest.ResponseRecorder {
	f.t.Helper()
	var rd io.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, path, rd)
	for i := 0; i+1 < len(pathValues); i += 2 {
		r.SetPathValue(pathValues[i], pathValues[i+1])
	}
	if userID != "" {
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: userID, Role: "user"}))
	}
	rec := httptest.NewRecorder()
	h(rec, r)
	return rec
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	return v
}

func wantCode(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (%s)", rec.Code, status, rec.Body.String())
	}
	if code != "" {
		if got := decode[dto.ErrorBody](t, rec).Code; got != code {
			t.Fatalf("code = %q, want %q", got, code)
		}
	}
}

func TestPublicSettings(t *testing.T) {
	f := newFixture(t)
	s := f.streamer("page_owner")
	noHandle := f.streamer("")

	wantCode(t, f.call(f.h.GetSettings, "", "GET", "/", nil), http.StatusUnauthorized, dto.CodeUnauthorized)
	wantCode(t, f.call(f.h.GetSettings, noHandle, "GET", "/", nil), http.StatusForbidden, dto.CodeHandleRequired)
	wantCode(t, f.call(f.h.PutSettings, noHandle, "PUT", "/", dto.DefaultPublicSettings()), http.StatusForbidden, dto.CodeHandleRequired)

	rec := f.call(f.h.GetSettings, s, "GET", "/", nil)
	wantCode(t, rec, http.StatusOK, "")
	if got := decode[dto.PublicSettings](t, rec); got != dto.DefaultPublicSettings() || got.Version != 0 {
		t.Fatalf("defaults = %+v", got)
	}

	// Resolve before the change, so the cache holds the defaults.
	if p, err := f.resolver.Resolve(context.Background(), "page_owner"); err != nil || p.Settings.Private {
		t.Fatalf("resolve = %+v, %v", p, err)
	}

	in := dto.PublicSettings{Private: true, ShowNicknames: true, ShowLiveTotals: false, ShowHistoryTotals: true, ProfanityFilter: false}
	rec = f.call(f.h.PutSettings, s, "PUT", "/", in)
	wantCode(t, rec, http.StatusOK, "")
	out := decode[dto.PublicSettings](t, rec)
	in.Version = 1
	if out != in {
		t.Fatalf("put = %+v", out)
	}
	if tags := f.tags(); !slices.Equal(tags, []string{"s:page_owner"}) {
		t.Fatalf("tags = %v", tags)
	}
	if p, err := f.resolver.Resolve(context.Background(), "page_owner"); err != nil || p.Settings != in {
		t.Fatalf("resolve after put (cache dropped) = %+v, %v", p.Settings, err)
	}

	// Stale versions: 0 again, and 5.
	for _, v := range []int{0, 5} {
		stale := in
		stale.Version = v
		rec = f.call(f.h.PutSettings, s, "PUT", "/", stale)
		wantCode(t, rec, http.StatusConflict, dto.CodeConflict)
		if seq := decode[dto.ErrorBody](t, rec).Seq; seq == nil || *seq != 1 {
			t.Fatalf("conflict seq = %v", seq)
		}
	}
	if tags := f.tags(); len(tags) != 0 {
		t.Fatalf("a refused write queued %v", tags)
	}
	in.Private = false
	rec = f.call(f.h.PutSettings, s, "PUT", "/", in)
	wantCode(t, rec, http.StatusOK, "")
	if got := decode[dto.PublicSettings](t, rec); got.Version != 2 || got.Private {
		t.Fatalf("second put = %+v", got)
	}
	rec = f.call(f.h.GetSettings, s, "GET", "/", nil)
	if got := decode[dto.PublicSettings](t, rec); got.Version != 2 || !got.ShowNicknames {
		t.Fatalf("get after put = %+v", got)
	}
	wantCode(t, f.call(f.h.PutSettings, s, "PUT", "/", map[string]any{"version": 2, "bogus": true}), http.StatusBadRequest, dto.CodeBadRequest)
	wantCode(t, f.call(f.h.PutSettings, s, "PUT", "/", map[string]any{"version": -1}), http.StatusBadRequest, dto.CodeInvalid)
}

func TestVisibility(t *testing.T) {
	f := newFixture(t)
	s := f.streamer("vis_owner")
	other := f.streamer("vis_other")
	ended := f.auction(s, false)
	live := f.auction(s, true)
	foreign := f.auction(other, false)

	put := func(user, id string, hidden bool) *httptest.ResponseRecorder {
		return f.call(f.h.PutVisibility, user, "PUT", "/", dto.AuctionVisibility{Hidden: hidden}, "id", id)
	}
	if rec := put(s, ended, true); rec.Code != http.StatusNoContent {
		t.Fatalf("hide ended: %d %s", rec.Code, rec.Body)
	}
	if rec := put(s, live, true); rec.Code != http.StatusNoContent {
		t.Fatalf("hide live: %d", rec.Code)
	}
	var hidden int
	_ = f.pool.QueryRow(context.Background(), `SELECT count(*) FROM auctions WHERE public_hidden`).Scan(&hidden)
	if hidden != 2 {
		t.Fatalf("hidden auctions = %d", hidden)
	}
	if tags := f.tags(); !slices.Equal(tags, []string{"s:vis_owner"}) {
		t.Fatalf("tags = %v", tags)
	}
	if p, err := f.resolver.Resolve(context.Background(), "vis_owner"); err != nil || p.LiveAuctionID != live || !p.LiveHidden {
		t.Fatalf("resolve = %+v %v", p, err)
	}
	wantCode(t, put(s, foreign, true), http.StatusNotFound, dto.CodeAuctionNotFound)
	wantCode(t, put(s, "not-a-uuid", true), http.StatusNotFound, dto.CodeAuctionNotFound)
	wantCode(t, put(s, uuid.NewString(), true), http.StatusNotFound, dto.CodeAuctionNotFound)
	if tags := f.tags(); len(tags) != 0 {
		t.Fatalf("refused writes queued %v", tags)
	}
	if rec := put(s, ended, false); rec.Code != http.StatusNoContent {
		t.Fatalf("show: %d", rec.Code)
	}
}

func TestRedactions(t *testing.T) {
	f := newFixture(t)
	s := f.streamer("red_owner")
	other := f.streamer("red_other")
	p := f.participant(s, "LoudViewer")
	foreign := f.participant(other, "Elsewhere")

	create := func(pid string) *httptest.ResponseRecorder {
		return f.call(f.h.CreateRedaction, s, "POST", "/", dto.PublicRedactionCreate{ParticipantID: pid})
	}
	rec := create(p)
	wantCode(t, rec, http.StatusCreated, "")
	red := decode[dto.PublicRedaction](t, rec)
	if red.Kind != dto.RedactionParticipant || red.ParticipantID != p || red.Nickname != "LoudViewer" || red.ByAdmin || red.CreatedAt.IsZero() {
		t.Fatalf("created = %+v", red)
	}
	if tags := f.tags(); !slices.Equal(tags, []string{"s:red_owner"}) {
		t.Fatalf("tags = %v", tags)
	}
	wantCode(t, create(p), http.StatusConflict, dto.CodeConflict)
	wantCode(t, create(foreign), http.StatusNotFound, dto.CodeNotFound)
	wantCode(t, create("x"), http.StatusNotFound, dto.CodeNotFound)

	// An admin's lot redaction is listed with names and cannot be lifted by the streamer.
	a := f.auction(s, false)
	lot := uuid.NewString()
	f.exec(`INSERT INTO history_lots (auction_id, lot_id, streamer_id, ended_at, number, name, type, lot_key, total, effective, place, won, bid_count, bidder_count)
		VALUES ($1, $2, $3, now(), 1, 'Bad lot', 'games', 'name:bad lot', 0, 0, 1, false, 0, 0)`, a, lot, s)
	adminRed := uuid.NewString()
	f.exec(`INSERT INTO public_redactions (id, streamer_id, kind, auction_id, lot_id, by_admin, created_at)
		VALUES ($1, $2, 'lot', $3, $4, true, now() + interval '1 second')`, adminRed, s, a, lot)

	rec = f.call(f.h.ListRedactions, s, "GET", "/", nil)
	wantCode(t, rec, http.StatusOK, "")
	list := decode[dto.PublicRedactionList](t, rec).Items
	if len(list) != 2 || list[0].ID != adminRed || list[0].LotName != "Bad lot" || list[0].AuctionName != "Ended one" || !list[0].ByAdmin ||
		list[1].ID != red.ID || list[1].Nickname != "LoudViewer" {
		t.Fatalf("list = %+v", list)
	}
	rec = f.call(f.h.ListRedactions, other, "GET", "/", nil)
	if got := decode[dto.PublicRedactionList](t, rec).Items; got == nil || len(got) != 0 {
		t.Fatalf("other's list = %#v", got)
	}

	del := func(user, id string) *httptest.ResponseRecorder {
		return f.call(f.h.DeleteRedaction, user, "DELETE", "/", nil, "id", id)
	}
	f.tags()
	wantCode(t, del(s, adminRed), http.StatusForbidden, dto.CodeForbidden)
	wantCode(t, del(other, red.ID), http.StatusNotFound, dto.CodeNotFound)
	wantCode(t, del(s, "nope"), http.StatusNotFound, dto.CodeNotFound)
	if tags := f.tags(); len(tags) != 0 {
		t.Fatalf("refused deletes queued %v", tags)
	}
	if rec := del(s, red.ID); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if tags := f.tags(); !slices.Equal(tags, []string{"s:red_owner"}) {
		t.Fatalf("tags after delete = %v", tags)
	}
	wantCode(t, del(s, red.ID), http.StatusNotFound, dto.CodeNotFound)
}

func TestResolver(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.streamer("res_owner")
	clock := time.Now()
	f.resolver.now = func() time.Time { return clock }

	p, err := f.resolver.Resolve(ctx, "res_owner")
	if err != nil {
		t.Fatal(err)
	}
	want := Page{StreamerID: s, Handle: "res_owner", DisplayName: "Name_res_owner", Settings: dto.DefaultPublicSettings(), ShowChances: true}
	if p != want {
		t.Fatalf("page = %+v", p)
	}
	if _, err := f.resolver.Resolve(ctx, "nobody_here"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}

	// Changes behind the resolver's back show after the TTL.
	f.exec(`UPDATE users SET blocked_at = now() WHERE id = $1`, s)
	f.exec(`INSERT INTO streamer_settings (streamer_id, version, settings) VALUES ($1, 4, '{"display":{"hideAmounts":true,"showChances":false}}')`, s)
	live := f.auction(s, true)
	if p, _ := f.resolver.Resolve(ctx, "res_owner"); p.Blocked {
		t.Fatal("cache not used within the TTL")
	}
	clock = clock.Add(resolveTTL)
	p, err = f.resolver.Resolve(ctx, "res_owner")
	if err != nil || !p.Blocked || p.SettingsVersion != 4 || !p.HideAmounts || p.ShowChances || p.LiveAuctionID != live || p.LiveHidden {
		t.Fatalf("after TTL = %+v %v", p, err)
	}
}
