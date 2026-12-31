package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/history"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/publicpage"
)

func TestCanonicalQuery(t *testing.T) {
	bad := []string{
		"bogus=1", "type=games&type=movies", "from=2026-01-01&type=games", "type=", "type",
		"type=Games", "type=custom:", "from=2026-13-01", "from=2026-01-01&to=2025-12-31",
		"from=2025-01-01&to=2026-01-03", "nickname=" + strings.Repeat("x", 65), "cursor=%%%",
		"cursor=" + strings.Repeat("a", 129), "cursor=bm90LWEtY3Vyc29y", "nickname=%FF",
	}
	for _, q := range bad {
		if _, err := parseAuctionsQuery(q); err == nil {
			t.Errorf("%q accepted", q)
		}
	}
	good := []string{
		"", "type=games", "type=custom:my-type", "from=2026-01-01", "to=2026-01-01",
		"from=2025-01-01&to=2026-01-02", "type=anime&from=2026-01-01&to=2026-02-01&nickname=Some%20One",
		"nickname=" + strings.Repeat("я", 64), "cursor=" + history.EncodeCursor(time.Now(), uuid.NewString()),
	}
	for _, q := range good {
		if _, err := parseAuctionsQuery(q); err != nil {
			t.Errorf("%q refused: %v", q, err)
		}
	}
	f, _ := parseAuctionsQuery("from=2026-03-01&to=2026-03-01&nickname=A%2BB")
	if !f.from.Equal(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)) || !f.to.Equal(time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)) || f.nickname != "A+B" {
		t.Errorf("parsed %+v", f)
	}
	if _, err := typeQuery("", lotsQuery, true); err == nil {
		t.Error("lots without type accepted")
	}
	if typ, err := typeQuery("", participantsQuery, false); err != nil || typ != "" {
		t.Errorf("participants without type: %q %v", typ, err)
	}
}

// historyFixture is the router with real public history handlers on a test database: a
// streamer with a Twitch viewer, a typed viewer, a viewer later erased, a viewer the
// streamer hid, and the streamer's own manual bids (staff).
type historyFixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	h        http.Handler
	pages    *publicpage.Resolver
	proj     *history.Projector
	streamer string
	handle   string
	p        map[string]string // role → participant id
}

func newHistoryFixture(t *testing.T) *historyFixture {
	t.Helper()
	pool := dbtest.New(t)
	pages := publicpage.NewResolver(pool)
	f := &historyFixture{t: t, pool: pool, pages: pages, streamer: uuid.NewString(), handle: "history_one",
		proj: &history.Projector{Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))},
		p:    map[string]string{}}
	f.h = newRouterFixture(t, func(d *Deps) {
		d.Pool = pool
		d.PublicPages = pages
		d.Public = NewPublicHistory(&PublicResolve{Logger: d.Logger, Pages: pages}, &history.PublicQueries{Pool: pool}, nil)
	}).handler
	f.exec(`INSERT INTO users (id) VALUES ($1)`, f.streamer)
	f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, f.streamer, f.handle)
	for _, p := range []struct{ role, source, key, nick string }{
		{"viewer", "twitch", "1001", "Viewer"},
		{"typed", "manual", "name:typed fuck", "Typed fuck"},
		{"erased", "twitch", "1002", "Erased"},
		{"hidden", "twitch", "1003", "HiddenOne"},
		{"staff", "manual", "user:" + f.streamer, "TheStreamer"},
	} {
		id := uuid.NewString()
		f.p[p.role] = id
		f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, $3, $4, $5)`,
			id, f.streamer, p.source, p.key, p.nick)
	}
	return f
}

func (f *historyFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	f.pages.Invalidate(f.handle) // settings written behind the resolver's back
}

// ended stores and projects an ended auction. Every participant bids on the first lot (the
// winner, linked to Steam); lot names are given, the first one wins.
func (f *historyFixture) ended(name string, endedAt time.Time, lotNames ...string) auction.Auction {
	f.t.Helper()
	a := auction.New(uuid.NewString(), f.streamer, "games")
	a.Name = name
	a.CreatedAt = endedAt.Add(-time.Hour)
	for i, ln := range lotNames {
		l := auction.Lot{ID: uuid.NewString(), Number: i + 1, Name: ln, Bids: []auction.Bid{}}
		if i == 0 {
			l.Links = []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1030300/Hollow_Knight_Silksong/"}}
			for j, role := range []string{"viewer", "typed", "erased", "hidden", "staff"} {
				src := auction.SourceTwitch
				if role == "typed" || role == "staff" {
					src = auction.SourceManual
				}
				l.Bids = append(l.Bids, auction.Bid{ID: uuid.NewString(), ParticipantID: f.p[role], Amount: int64(100 * (j + 1)),
					Source: src, CreatedAt: a.CreatedAt.Add(time.Duration(j) * time.Minute), PlacedBy: "auto"})
			}
		} else if i == 1 {
			l.Bids = []auction.Bid{{ID: uuid.NewString(), ParticipantID: f.p["viewer"], Amount: 100, Source: auction.SourceTwitch,
				CreatedAt: a.CreatedAt, PlacedBy: "auto"}}
		}
		l.Total = l.Sum()
		a.BidCount += len(l.Bids)
		a.Lots = append(a.Lots, l)
		a.NextLotNumber++
	}
	eff := auction.Effective(a.Lots)
	var pool int64
	for _, e := range eff {
		pool += e
	}
	a.Status, a.EndedAt, a.Seq = auction.StatusEnded, endedAt, 50
	a.Winner = &auction.Winner{LotID: a.Lots[0].ID, LotName: a.Lots[0].Name, Total: a.Lots[0].Total, Effective: eff[0],
		Method: auction.EndTopBid, PoolTotal: pool, AtOrBelow: pool}
	raw, err := json.Marshal(a)
	if err != nil {
		f.t.Fatal(err)
	}
	var total int64
	for _, l := range a.Lots {
		total += l.Total
	}
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at, status, ended_at, end_method, final_seq,
	                              winner_lot_id, winner_effective, winner_pool, lot_count, bid_count, total)
		VALUES ($1, $2, $3, 'games', $4, 'ended', $5, 'topBid', 50, $6, $7, $8, $9, $10, $11)`,
		a.ID, f.streamer, name, a.CreatedAt, endedAt, a.Lots[0].ID, eff[0], pool, len(a.Lots), a.BidCount, total)
	f.exec(`INSERT INTO auction_snapshots (auction_id, seq, v, state) VALUES ($1, 50, 1, $2)`, a.ID, raw)
	if _, err := f.proj.Project(context.Background(), a.ID); err != nil {
		f.t.Fatal(err)
	}
	return a
}

func (f *historyFixture) get(path string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	r.RemoteAddr = "203.0.113.9:4444"
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, r)
	if rec.Header().Get("Set-Cookie") != "" {
		f.t.Fatalf("%s set a cookie", path)
	}
	return rec
}

func getJSON[T any](t *testing.T, f *historyFixture, path string) T {
	t.Helper()
	rec := f.get(path)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	if h := rec.Header(); h.Get("Cache-Control") != historyBrowser || h.Get("Cloudflare-CDN-Cache-Control") != historyEdge || h.Get("Cache-Tag") != "s:history_one" {
		t.Fatalf("%s headers %v", path, h)
	}
	var v T
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func wantError(t *testing.T, f *historyFixture, path string, status int, code string) {
	t.Helper()
	rec := f.get(path)
	var body dto.ErrorBody
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != status || body.Code != code {
		t.Fatalf("%s: %d %q, want %d %q", path, rec.Code, body.Code, status, code)
	}
	if !strings.HasPrefix(rec.Header().Get("Cache-Control"), "public") {
		t.Fatalf("%s: error not cacheable: %v", path, rec.Header())
	}
}

// bannedKeys may never appear in a public response (V1).
var bannedKeys = []string{"amount", "message", "participantId", "bidId", "externalId", "currency", "userId"}

func walkKeys(t *testing.T, path string, v any) {
	t.Helper()
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			if slices.Contains(bannedKeys, k) {
				t.Errorf("%s carries %q", path, k)
			}
			walkKeys(t, path+"."+k, c)
		}
	case []any:
		for _, c := range x {
			walkKeys(t, path+"[]", c)
		}
	}
}

// TestPublicHistoryVisibility: the visibility matrix of m5-design §3.2 and §12.2 over the
// list, detail, participants and popular lots.
func TestPublicHistoryVisibility(t *testing.T) {
	f := newHistoryFixture(t)
	now := time.Now().UTC()
	older := f.ended("Older auction", now.Add(-48*time.Hour), "Silksong", "Hades fuck", "Celeste")
	newer := f.ended("Newer auction", now.Add(-2*time.Hour), "Hollow Knight: Silksong", "Tunic")
	hidden := f.ended("Hidden auction", now.Add(-time.Hour), "Secret")
	f.exec(`UPDATE auctions SET public_hidden = true WHERE id = $1`, hidden.ID)
	f.exec(`UPDATE participants SET nickname = 'Anonymous', erased_at = now() WHERE id = $1`, f.p["erased"])
	f.exec(`INSERT INTO public_redactions (id, streamer_id, kind, participant_id) VALUES ($1, $2, 'participant', $3)`,
		uuid.NewString(), f.streamer, f.p["hidden"])
	base := "/api/public/s/history_one"

	// Defaults: nicknames off, history totals off, profanity on.
	list := getJSON[dto.PublicAuctionList](t, f, base+"/auctions")
	if len(list.Items) != 2 || list.Items[0].ID != newer.ID || list.Items[1].ID != older.ID || list.NextCursor != "" {
		t.Fatalf("list = %+v", list)
	}
	s := list.Items[1]
	if s.LotCount != 3 || s.ParticipantCount != 4 || s.DurationMs != time.Hour.Milliseconds() || s.Winner == nil ||
		s.Winner.LotNumber != 1 || s.Winner.Name != "Silksong" || s.Winner.Method != "topBid" || s.Winner.ChanceBp != nil {
		t.Fatalf("summary = %+v winner %+v", s, s.Winner)
	}
	d := getJSON[dto.PublicAuctionDetail](t, f, base+"/auctions/"+older.ID)
	if !d.TotalsHidden || !d.NicknamesHidden || len(d.Lots) != 3 || d.Lots[0].Place != 1 || !d.Lots[0].Won ||
		d.Lots[0].BidderCount != 4 || d.Lots[0].Total != nil || d.Lots[0].ChanceBp != nil || d.Lots[0].Contributors != nil ||
		len(d.Lots[0].Links) != 1 {
		t.Fatalf("detail = %+v", d)
	}
	if d.Lots[1].Name != "Hades f***" {
		t.Fatalf("profanity not masked: %q", d.Lots[1].Name)
	}
	wantError(t, f, base+"/auctions/"+hidden.ID, http.StatusNotFound, dto.CodeAuctionNotFound)
	wantError(t, f, base+"/auctions/not-a-uuid", http.StatusNotFound, dto.CodeAuctionNotFound)
	wantError(t, f, base+"/auctions?nickname=Viewer", http.StatusNotFound, dto.CodeNicknamesHidden)
	if p := getJSON[dto.PublicParticipantList](t, f, base+"/participants"); !p.Hidden || p.Items == nil || len(p.Items) != 0 {
		t.Fatalf("participants with nicknames off = %+v", p)
	}
	lots := getJSON[dto.PublicPopularLots](t, f, base+"/lots?type=games")
	if lots.Type != "games" || len(lots.Items) == 0 || lots.Items[0].Name != "Hollow Knight: Silksong" ||
		lots.Items[0].Auctions != 2 || lots.Items[0].Bidders != 4 || lots.Items[0].Wins != 2 {
		t.Fatalf("popular lots = %+v", lots)
	}

	// Everything on, profanity off.
	f.exec(`INSERT INTO public_settings (streamer_id, version, show_nicknames, show_history_totals, profanity_filter)
		VALUES ($1, 1, true, true, false)`, f.streamer)
	d = getJSON[dto.PublicAuctionDetail](t, f, base+"/auctions/"+older.ID)
	if d.TotalsHidden || d.NicknamesHidden || d.Lots[0].Total == nil || *d.Lots[0].Total != 1500 || d.Lots[0].ChanceBp == nil ||
		d.Winner.ChanceBp == nil || *d.Winner.ChanceBp != *d.Lots[0].ChanceBp {
		t.Fatalf("detail with totals = %+v", d)
	}
	if got := d.Lots[0].Contributors; !slices.Equal(got, []string{"Viewer", "Typed fuck"}) {
		t.Fatalf("contributors = %v (erased, hidden and staff left out; raw with the filter off)", got)
	}
	p := getJSON[dto.PublicParticipantList](t, f, base+"/participants")
	if p.Hidden || len(p.Items) != 2 || p.Items[0].Nickname != "Viewer" || p.Items[0].Bids != 4 || p.Items[0].Auctions != 2 || p.Items[0].Wins != 2 {
		t.Fatalf("participants = %+v", p)
	}
	if got := getJSON[dto.PublicAuctionList](t, f, base+"/auctions?nickname=viewer"); len(got.Items) != 2 {
		t.Fatalf("nickname filter = %+v", got)
	}
	for _, nick := range []string{"HiddenOne", "Anonymous", "TheStreamer", "Nobody"} {
		if got := getJSON[dto.PublicAuctionList](t, f, base+"/auctions?nickname="+nick); len(got.Items) != 0 {
			t.Fatalf("nickname %s found %+v", nick, got)
		}
	}
	if got := getJSON[dto.PublicParticipantList](t, f, base+"/participants?type=movies"); len(got.Items) != 0 {
		t.Fatalf("participants of another type = %+v", got)
	}

	// V1: no banned key anywhere, with every switch on.
	for _, path := range []string{"", "/auctions", "/auctions/" + older.ID, "/participants", "/lots?type=games"} {
		var v any
		_ = json.Unmarshal(f.get(base+path).Body.Bytes(), &v)
		walkKeys(t, path, v)
	}

	// An admin hides the winning lot's name (report action).
	f.exec(`INSERT INTO public_redactions (id, streamer_id, kind, auction_id, lot_id, by_admin) VALUES ($1, $2, 'lot', $3, $4, true)`,
		uuid.NewString(), f.streamer, older.ID, older.Lots[0].ID)
	d = getJSON[dto.PublicAuctionDetail](t, f, base+"/auctions/"+older.ID)
	if !d.Lots[0].NameHidden || d.Lots[0].Name != "" || !d.Winner.NameHidden || d.Winner.Name != "" {
		t.Fatalf("hidden lot name = %+v / %+v", d.Lots[0], d.Winner)
	}
	lots = getJSON[dto.PublicPopularLots](t, f, base+"/lots?type=games")
	if lots.Items[0].Name != "Hollow Knight: Silksong" || lots.Items[0].Auctions != 2 {
		t.Fatalf("popular lots with one name hidden = %+v", lots.Items[0])
	}

	// Private: every endpoint but the profile answers 404 private.
	f.exec(`UPDATE public_settings SET private = true WHERE streamer_id = $1`, f.streamer)
	for _, path := range []string{"/auctions", "/auctions/" + older.ID, "/participants", "/lots?type=games"} {
		wantError(t, f, base+path, http.StatusNotFound, dto.CodePrivate)
	}
}

// TestPublicHistoryPagingAndFilters: 20 per page with a cursor; type and date filters.
func TestPublicHistoryPagingAndFilters(t *testing.T) {
	f := newHistoryFixture(t)
	day := time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	var ids []string
	for i := range 23 {
		ids = append(ids, f.ended("A", day.AddDate(0, 0, i), "Lot").ID)
	}
	f.exec(`UPDATE auctions SET type = 'movies' WHERE id = $1`, ids[0])
	base := "/api/public/s/history_one/auctions"
	p1 := getJSON[dto.PublicAuctionList](t, f, base)
	if len(p1.Items) != 20 || p1.NextCursor == "" || p1.Items[0].ID != ids[22] {
		t.Fatalf("page 1: %d items, cursor %q", len(p1.Items), p1.NextCursor)
	}
	p2 := getJSON[dto.PublicAuctionList](t, f, base+"?cursor="+p1.NextCursor)
	if len(p2.Items) != 3 || p2.NextCursor != "" || p2.Items[2].ID != ids[0] {
		t.Fatalf("page 2 = %+v", p2)
	}
	if got := getJSON[dto.PublicAuctionList](t, f, base+"?type=movies"); len(got.Items) != 1 || got.Items[0].ID != ids[0] {
		t.Fatalf("type filter = %+v", got)
	}
	got := getJSON[dto.PublicAuctionList](t, f, base+"?from=2026-11-03&to=2026-11-04")
	if len(got.Items) != 2 || got.Items[0].ID != ids[3] || got.Items[1].ID != ids[2] {
		t.Fatalf("date filter (to inclusive) = %+v", got)
	}
}

// TestPublicHistoryRejectsBeforeDatabase: a non-canonical query is a cacheable 400 and
// never acquires a database connection (V2).
func TestPublicHistoryRejectsBeforeDatabase(t *testing.T) {
	f := newHistoryFixture(t)
	before := f.pool.Stat().AcquireCount()
	for _, path := range []string{
		"/auctions?bogus=1", "/auctions?type=games&type=games", "/auctions?nickname=x&type=games",
		"/auctions?from=2020-01-01&to=2026-01-01", "/auctions/" + uuid.NewString() + "?x=1",
		"/participants?type=games&x=1", "/lots", "/lots?type=GAMES",
	} {
		rec := f.get("/api/public/s/history_one" + path)
		if rec.Code != http.StatusBadRequest || rec.Header().Get("Cache-Control") != historyBrowser ||
			rec.Header().Get("Cache-Tag") != "s:history_one" {
			t.Fatalf("%s: %d %v", path, rec.Code, rec.Header())
		}
	}
	if after := f.pool.Stat().AcquireCount(); after != before {
		t.Fatalf("bad queries acquired %d connections", after-before)
	}
}

// TestPublicHistorySwitchMatrix: every combination of the history switches decides alone what
// the detail, the lists and the rankings carry (m5-design §3.2, §12.2).
func TestPublicHistorySwitchMatrix(t *testing.T) {
	f := newHistoryFixture(t)
	a := f.ended("Fuck night", time.Now().UTC().Add(-time.Hour), "Silksong", "Hades fuck")
	base := "/api/public/s/history_one"
	f.exec(`INSERT INTO public_settings (streamer_id, version) VALUES ($1, 1)`, f.streamer)
	f.exec(`UPDATE participants SET nickname = 'Anonymous', erased_at = now() WHERE id = $1`, f.p["erased"])
	f.exec(`INSERT INTO public_redactions (id, streamer_id, kind, participant_id) VALUES ($1, $2, 'participant', $3)`,
		uuid.NewString(), f.streamer, f.p["hidden"])
	for i := range 8 {
		nick, totals, filter := i&1 != 0, i&2 != 0, i&4 != 0
		name := fmt.Sprintf("nicknames=%v totals=%v filter=%v", nick, totals, filter)
		f.exec(`UPDATE public_settings SET version = version + 1, show_nicknames = $2, show_history_totals = $3, profanity_filter = $4 WHERE streamer_id = $1`,
			f.streamer, nick, totals, filter)
		raw := ""
		for _, path := range []string{"/auctions", "/auctions/" + a.ID, "/participants", "/lots?type=games"} {
			raw += f.get(base + path).Body.String()
		}
		for _, never := range []string{"Erased", "Anonymous", "HiddenOne", "TheStreamer", f.p["viewer"], f.p["typed"]} {
			if strings.Contains(raw, never) {
				t.Errorf("%s: %q is public", name, never)
			}
		}
		if strings.Contains(raw, "Viewer") != nick || strings.Contains(raw, "Typed") != nick {
			t.Errorf("%s: nicknames: %s", name, raw)
		}
		if strings.Contains(strings.ToLower(raw), "fuck") == filter {
			t.Errorf("%s: profanity: %s", name, raw)
		}
		d := getJSON[dto.PublicAuctionDetail](t, f, base+"/auctions/"+a.ID)
		if d.TotalsHidden == totals || d.NicknamesHidden == nick || (d.Winner.ChanceBp != nil) != totals {
			t.Errorf("%s: detail %+v", name, d)
		}
		for _, l := range d.Lots {
			if (l.Total != nil) != totals || (l.ChanceBp != nil) != totals {
				t.Errorf("%s: lot %+v", name, l)
			}
		}
	}
}
