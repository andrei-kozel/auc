package dashboard

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

// smallFixture is six engine-made auctions over 12 days ending two days ago.
func smallFixture(t *testing.T) (*pgxpool.Pool, *generator, []auction.Auction) {
	t.Helper()
	pool := dbtest.New(t)
	end := time.Now().UTC().Truncate(time.Hour).Add(-48 * time.Hour)
	g, snaps := genFixture(t, pool, 42, 6, 12, 20, end)
	return pool, g, snaps
}

func addGrant(t *testing.T, pool *pgxpool.Pool, streamerID, userID string, perms auction.Permission) {
	t.Helper()
	if _, err := pool.Exec(context.Background(), `INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status, activated_at)
		VALUES ($1, $2, $3, 'invite', 'custom', $4, 'active', now())`, uuid.Must(uuid.NewV7()).String(), streamerID, userID, int64(perms)); err != nil {
		t.Fatal(err)
	}
}

func handleOf(t *testing.T, pool *pgxpool.Pool, userID string) string {
	t.Helper()
	var h string
	if err := pool.QueryRow(context.Background(), `SELECT handle FROM streamers WHERE user_id = $1`, userID).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

func errCode(t *testing.T, body []byte) string {
	t.Helper()
	var e struct{ Code string }
	if err := json.Unmarshal(body, &e); err != nil {
		t.Fatalf("error body %s: %v", body, err)
	}
	return e.Code
}

func TestAccess(t *testing.T) {
	pool, g, _ := smallFixture(t)
	streamer := g.streamer
	handle := handleOf(t, pool, streamer)
	viewer := g.twitch[1]

	mod := fxUser(t, pool, "")
	addGrant(t, pool, streamer, mod, auction.PermViewAmounts|auction.PermPlaceBids)
	modNoAmounts := fxUser(t, pool, "")
	addGrant(t, pool, streamer, modNoAmounts, auction.PermPlaceBids|auction.PermTimer)
	other := fxUser(t, pool, "other_"+uuid.NewString()[:6])
	otherMod := fxUser(t, pool, "")
	addGrant(t, pool, other, otherMod, auction.AllPermissions&^auction.PermRollback)
	noHandle := fxUser(t, pool, "")

	pro := NewHandler(Options{Pool: pool, Plans: DefaultPlan("pro")})
	free := NewHandler(Options{Pool: pool, Plans: DefaultPlan("free")})
	granted := NewHandler(Options{Pool: pool, Plans: PlansFunc(func(_ context.Context, id string) (bool, error) {
		return id == streamer, nil // an admin grant for this streamer only
	})})

	type route struct {
		name string
		h    func(*Handler) http.HandlerFunc
		path string
		q    url.Values
		own  bool // streamer only
	}
	routes := []route{
		{"summary", func(h *Handler) http.HandlerFunc { return h.Summary }, "/api/v1/dashboard/summary", url.Values{}, false},
		{"viewers", func(h *Handler) http.HandlerFunc { return h.Viewers }, "/api/v1/dashboard/viewers", url.Values{}, false},
		{"lots", func(h *Handler) http.HandlerFunc { return h.Lots }, "/api/v1/dashboard/lots", url.Values{"lotType": {"games"}}, false},
		{"winners", func(h *Handler) http.HandlerFunc { return h.Winners }, "/api/v1/dashboard/winners", url.Values{}, false},
		{"search", func(h *Handler) http.HandlerFunc { return h.SearchViewers }, "/api/v1/dashboard/viewers/search", url.Values{"q": {"view"}}, true},
		{"profile", func(h *Handler) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) { r.SetPathValue("participantId", viewer); h.Viewer(w, r) }
		}, "/api/v1/dashboard/viewers/" + viewer, url.Values{}, true},
	}
	with := func(q url.Values, k, v string) url.Values {
		out := url.Values{}
		for key, vals := range q {
			out[key] = slices.Clone(vals)
		}
		out.Set(k, v)
		return out
	}
	for _, rt := range routes {
		t.Run(rt.name, func(t *testing.T) {
			expect := func(name string, h *Handler, user string, q url.Values, status int, code string) {
				t.Helper()
				got, body := call(rt.h(h), user, rt.path, q)
				if got != status || (code != "" && errCode(t, body) != code) {
					t.Errorf("%s: %d %s, want %d %s", name, got, body, status, code)
				}
			}
			expect("no session", pro, "", rt.q, 401, dto.CodeUnauthorized)
			expect("no handle", pro, noHandle, rt.q, 403, dto.CodeHandleRequired)
			expect("unknown handle", pro, mod, with(rt.q, "streamer", "nobody_here"), 404, dto.CodeNotFound)
			expect("streamer", pro, streamer, rt.q, 200, "")
			expect("streamer by own handle", pro, streamer, with(rt.q, "streamer", strings.ToUpper(handle)), 200, "")
			expect("free plan", free, streamer, rt.q, 403, dto.CodePlanRequired)
			expect("granted", granted, streamer, rt.q, 200, "")
			expect("plan before params", free, streamer, with(rt.q, "from", "yesterday"), 403, dto.CodePlanRequired)
			if rt.own {
				expect("moderator with view amounts", pro, mod, with(rt.q, "streamer", handle), 403, dto.CodeForbidden)
			} else {
				expect("moderator with view amounts", pro, mod, with(rt.q, "streamer", handle), 200, "")
				expect("moderator, free plan", free, mod, with(rt.q, "streamer", handle), 403, dto.CodePlanRequired)
			}
			expect("moderator without view amounts", pro, modNoAmounts, with(rt.q, "streamer", handle), 403, dto.CodeForbidden)
			expect("other streamer's moderator", pro, otherMod, with(rt.q, "streamer", handle), 403, dto.CodeForbidden)
			expect("other streamer's plan", granted, other, rt.q, 403, dto.CodePlanRequired)
			expect("moderator without streamer", pro, mod, rt.q, 403, dto.CodeHandleRequired)
		})
	}

	// Moderators get no participant ids (no profiles, PD5-6).
	got := serve[dto.DashboardViewers](t, pro.Viewers, mod, "/api/v1/dashboard/viewers", url.Values{"streamer": {handle}})
	if len(got.Items) == 0 {
		t.Fatal("no viewers")
	}
	for _, v := range got.Items {
		if v.ParticipantID != "" || v.Nickname == "" {
			t.Fatalf("moderator's viewer row %+v", v)
		}
	}
	own := serve[dto.DashboardViewers](t, pro.Viewers, streamer, "/api/v1/dashboard/viewers", url.Values{})
	if own.Items[0].ParticipantID == "" {
		t.Fatal("the streamer gets no participant ids")
	}

	// A blocked streamer's dashboard is closed to moderators.
	if _, err := pool.Exec(context.Background(), `UPDATE users SET blocked_at = now() WHERE id = $1`, other); err != nil {
		t.Fatal(err)
	}
	if code, body := call(pro.Summary, otherMod, "/x", url.Values{"streamer": {handleOf(t, pool, other)}}); code != 403 || errCode(t, body) != dto.CodeBlocked {
		t.Errorf("blocked: %d %s", code, body)
	}
}

func TestParams(t *testing.T) {
	pool, g, _ := smallFixture(t)
	h := NewHandler(Options{Pool: pool, Plans: DefaultPlan("pro")})
	now := time.Now().UTC()
	rfc := func(t time.Time) string { return t.Format(time.RFC3339) }
	for _, c := range []struct {
		name string
		f    http.HandlerFunc
		q    url.Values
	}{
		{"bad from", h.Summary, url.Values{"from": {"2026-01-01"}}},
		{"bad to", h.Summary, url.Values{"to": {"soon"}}},
		{"from after to", h.Summary, url.Values{"from": {rfc(now)}, "to": {rfc(now.Add(-time.Hour))}}},
		{"range over 366 days", h.Viewers, url.Values{"from": {rfc(now.Add(-367 * 24 * time.Hour))}, "to": {rfc(now)}}},
		{"bad type", h.Winners, url.Values{"type": {"custom:BAD"}}},
		{"bad tz", h.Summary, url.Values{"tz": {"Mars/Olympus"}}},
		{"local tz", h.Summary, url.Values{"tz": {"Local"}}},
		{"bad bucket", h.Summary, url.Values{"bucket": {"day"}}},
		{"bad viewer sort", h.Viewers, url.Values{"sort": {"nickname"}}},
		{"lots without lotType", h.Lots, url.Values{}},
		{"bad lot sort", h.Lots, url.Values{"lotType": {"games"}, "sort": {"name"}}},
		{"bad cursor", h.Winners, url.Values{"cursor": {"!!"}}},
		{"empty search", h.SearchViewers, url.Values{"q": {""}}},
		{"long search", h.SearchViewers, url.Values{"q": {strings.Repeat("я", 65)}}},
	} {
		if code, body := call(c.f, g.streamer, "/x", c.q); code != 400 {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	// Exactly 366 days, a custom type and a month bucket are fine.
	q := url.Values{"from": {rfc(now.Add(-366 * 24 * time.Hour))}, "to": {rfc(now)}, "type": {"custom:my-type"}, "bucket": {"month"}, "tz": {"Europe/Moscow"}}
	if code, body := call(h.Summary, g.streamer, "/x", q); code != 200 {
		t.Errorf("366 days: %d %s", code, body)
	}
	// 366 local days are an hour longer when summer time ends twice in them.
	q = url.Values{"from": {"2025-10-25T22:00:00Z"}, "to": {"2026-10-26T23:00:00Z"}, "tz": {"Europe/Stockholm"}}
	if code, body := call(h.Summary, g.streamer, "/x", q); code != 200 {
		t.Errorf("366 local days over the end of summer time: %d %s", code, body)
	}
	// Defaults: the last 90 days, UTC, weekly buckets.
	s := serve[dto.DashboardSummary](t, h.Summary, g.streamer, "/x", url.Values{})
	if s.Range.TZ != "UTC" || s.Range.Bucket != "week" || s.Range.To.Sub(s.Range.From) != DefaultRange || s.Auctions.Total != 6 {
		t.Errorf("defaults: %+v, %d auctions", s.Range, s.Auctions.Total)
	}
}

func TestViewerProfile(t *testing.T) {
	pool, g, snaps := smallFixture(t)
	staff := staffOf(t, pool, g.streamer)
	ref, err := Reference(snaps, staff, Filter{From: time.Unix(0, 0), To: time.Now().Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	// every bid record per participant, newest first
	records := map[string][]auction.Bid{}
	for _, a := range snaps {
		for _, l := range a.Lots {
			for _, b := range l.Bids {
				records[b.ParticipantID] = append(records[b.ParticipantID], b)
			}
		}
	}
	h := NewHandler(Options{Pool: pool, Plans: DefaultPlan("pro")})
	h.store.page = 2 // several pages per viewer
	profile := func(h *Handler, pid, cursor string) (int, dto.ViewerProfile) {
		q := url.Values{}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		code, body := call(func(w http.ResponseWriter, r *http.Request) { r.SetPathValue("participantId", pid); h.Viewer(w, r) }, g.streamer, "/x", q)
		var p dto.ViewerProfile
		if code == 200 {
			if err := json.Unmarshal(body, &p); err != nil {
				t.Fatal(err)
			}
		}
		return code, p
	}
	pages := func(h *Handler, pid string) (dto.ViewerProfile, []dto.ViewerBid) {
		code, p := profile(h, pid, "")
		if code != 200 {
			t.Fatalf("profile %s: %d", pid, code)
		}
		items := p.Items
		for c := p.NextCursor; c != ""; {
			_, next := profile(h, pid, c)
			items = append(items, next.Items...)
			c = next.NextCursor
		}
		return p, items
	}
	checked := 0
	for _, v := range ref.Viewers {
		p, items := pages(h, v.ParticipantID)
		if p.Amount != v.Amount || p.Bids != v.Bids || p.Auctions != v.Auctions || p.Wins != v.Wins {
			t.Errorf("profile %s = %+v, reference %+v", v.ParticipantID, p, v)
		}
		if len(items) != len(records[v.ParticipantID]) {
			t.Errorf("profile %s has %d bids, %d records", v.ParticipantID, len(items), len(records[v.ParticipantID]))
		}
		var sum int64
		for i, b := range items {
			sum += b.Amount
			if i > 0 && b.CreatedAt.After(items[i-1].CreatedAt) {
				t.Fatalf("bids not newest first: %v after %v", b.CreatedAt, items[i-1].CreatedAt)
			}
			if b.MessageExpired {
				t.Errorf("a recent bid's message is expired: %+v", b)
			}
		}
		if sum != v.Amount {
			t.Errorf("profile %s: Σ bids %d, amount %d", v.ParticipantID, sum, v.Amount)
		}
		if v.ParticipantID == g.twitch[0] && (!p.Erased || p.Nickname != dto.Anonymous) {
			t.Errorf("erased viewer: %+v", p)
		}
		if len(items) > h.store.page {
			checked++
		}
	}
	if checked == 0 {
		t.Error("no viewer has more than one page of bids")
	}

	// Messages: shown while kept; after 12 months (the retention job deleted them, or the row
	// is past expires_at) the profile says expired.
	var withText string
	if err := pool.QueryRow(context.Background(), `SELECT hb.participant_id::text FROM history_bids hb
		JOIN bid_texts t ON t.bid_id = hb.text_key WHERE hb.streamer_id = $1 AND hb.participant_id <> $2 LIMIT 1`,
		g.streamer, g.twitch[0]).Scan(&withText); err != nil {
		t.Fatal(err)
	}
	_, items := pages(h, withText)
	if !slices.ContainsFunc(items, func(b dto.ViewerBid) bool { return b.Message != "" }) {
		t.Errorf("no message in %+v", items)
	}
	later := NewHandler(Options{Pool: pool, Plans: DefaultPlan("pro"), Now: func() time.Time { return time.Now().AddDate(1, 1, 0) }})
	_, items = pages(later, withText)
	for _, b := range items {
		if b.Message != "" || !b.MessageExpired {
			t.Errorf("13 months later: %+v", b)
		}
	}

	// Not this streamer's participant, malformed ids → 404.
	other := fxUser(t, pool, "x_"+uuid.NewString()[:6])
	pid := uuid.Must(uuid.NewV7()).String()
	if _, err := pool.Exec(context.Background(), `INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
		VALUES ($1, $2, 'twitch', 'tw-x', 'Elsewhere')`, pid, other); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{pid, "not-a-uuid", uuid.NewString()} {
		if code, _ := profile(h, id, ""); code != 404 {
			t.Errorf("profile %s: %d", id, code)
		}
	}
	if code, _ := profile(h, g.twitch[1], "bad"); code != 400 {
		t.Errorf("bad cursor: %d", code)
	}
}

func TestSearchViewers(t *testing.T) {
	pool, g, _ := smallFixture(t)
	ctx := context.Background()
	for _, p := range []struct{ key, nick string }{{"name:50%_off", "50%_off"}, {"name:500", "500 Club"}} {
		if _, err := pool.Exec(ctx, `INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
			VALUES ($1, $2, 'manual', $3, $4)`, uuid.Must(uuid.NewV7()).String(), g.streamer, p.key, p.nick); err != nil {
			t.Fatal(err)
		}
	}
	h := NewHandler(Options{Pool: pool, Plans: DefaultPlan("pro")})
	search := func(q string) []string {
		res := serve[dto.ViewerSearch](t, h.SearchViewers, g.streamer, "/x", url.Values{"q": {q}})
		var out []string
		for _, m := range res.Items {
			out = append(out, m.Nickname)
		}
		return out
	}
	if got := search("VIEWER_0"); len(got) != 9 || got[0] != "Viewer_01" { // Viewer_00 is erased
		t.Errorf("VIEWER_0 → %v", got)
	}
	if got := search("50%"); !slices.Equal(got, []string{"50%_off"}) {
		t.Errorf("50%% → %v", got)
	}
	if got := search("50_"); len(got) != 0 {
		t.Errorf("50_ → %v", got)
	}
	if got := search("anonym"); len(got) != 0 {
		t.Errorf("erased participants are listed: %v", got)
	}
	if got := search("name_"); len(got) != 0 { // the streamer's own participant is staff
		t.Errorf("staff listed: %v", got)
	}
	if got := search("typed_"); len(got) == 0 || len(got) > 10 {
		t.Errorf("typed_ → %v", got)
	}
}

func TestDecodeCursorCanonicalizesUUID(t *testing.T) {
	const canonical = "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"
	raw := "2026-12-01T10:00:00Z|urn:uuid:" + canonical
	enc := encodeCursor(Cursor{At: time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC), ID: "urn:uuid:" + canonical})
	c, err := decodeCursor(enc)
	if err != nil {
		t.Fatalf("decodeCursor(%q): %v", raw, err)
	}
	if c.ID != canonical {
		t.Fatalf("cursor ID = %q, want canonical %q", c.ID, canonical)
	}
}
