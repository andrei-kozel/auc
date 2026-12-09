package dashboard

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

// Reconciliation (m5-design §12.1, "Done when" 2): 40 auctions over 120 days played through
// the engine with random commands (Twitch and donation bids, typed names, the streamer's own
// bids, splits, merges, removals, locks, undo, rollback, type changes; ended by top bid,
// wheel and without a winner), one erased viewer and one hidden auction, projected into the
// read models. For random filters every figure of §5.2 from the endpoints must equal
// dashboard.Reference over the final snapshots exactly.

// serve calls a dashboard handler as user with the query and decodes the 200 body.
func serve[T any](t *testing.T, h http.HandlerFunc, user string, path string, q url.Values) T {
	t.Helper()
	status, body := call(h, user, path, q)
	if status != http.StatusOK {
		t.Fatalf("%s?%s: %d %s", path, q.Encode(), status, body)
	}
	var out T
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return out
}

func call(h http.HandlerFunc, user, path string, q url.Values) (int, []byte) {
	r := httptest.NewRequest(http.MethodGet, path+"?"+q.Encode(), nil)
	if user != "" {
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: user, Role: "user"}))
	}
	w := httptest.NewRecorder()
	h(w, r)
	return w.Code, w.Body.Bytes()
}

type recFilter struct {
	from, to time.Time
	typ, tz  string
	bucket   Bucket
	lotType  string
}

func (f recFilter) String() string {
	return fmt.Sprintf("[%s, %s) type=%q tz=%s bucket=%s lotType=%s", f.from.Format(time.RFC3339), f.to.Format(time.RFC3339), f.typ, f.tz, f.bucket, f.lotType)
}

func (f recFilter) values() url.Values {
	v := url.Values{"from": {f.from.Format(time.RFC3339)}, "to": {f.to.Format(time.RFC3339)}}
	if f.typ != "" {
		v.Set("type", f.typ)
	}
	return v
}

func TestReconcile(t *testing.T) {
	pool := dbtest.New(t)
	end := time.Now().UTC().Truncate(24 * time.Hour).Add(-24 * time.Hour)
	g, snaps := genFixture(t, pool, 20261209, 40, 120, 30, end)
	checkCoverage(t, pool, g.streamer, snaps)

	h := NewHandler(Options{Pool: pool, Plans: DefaultPlan("pro"), Now: time.Now})
	h.store.page = 7 // several pages of winners
	staff := staffOf(t, pool, g.streamer)
	names := participantNames(t, pool, g.streamer)
	rnd := rand.New(rand.NewPCG(7, 11))
	zones := []string{"UTC", "Europe/Moscow", "America/Los_Angeles", "Asia/Tokyo"}
	first := end.Add(-121 * 24 * time.Hour)

	filters := []recFilter{
		{from: first, to: end.Add(24 * time.Hour), tz: "Europe/Moscow", bucket: BucketWeek, lotType: "games"},
		{from: first, to: end.Add(24 * time.Hour), tz: "America/Los_Angeles", bucket: BucketMonth, lotType: "anime"},
	}
	for len(filters) < 10 {
		// Instants at arbitrary hours, so auction ends and bids fall on both sides.
		from := first.Add(time.Duration(rnd.IntN(100*24)) * time.Hour)
		to := from.Add(time.Duration(24+rnd.IntN(90*24)) * time.Hour)
		f := recFilter{from: from, to: to, tz: zones[rnd.IntN(len(zones))], bucket: []Bucket{BucketWeek, BucketMonth}[rnd.IntN(2)],
			lotType: genTypes[rnd.IntN(len(genTypes))]}
		if rnd.IntN(2) == 0 {
			f.typ = genTypes[rnd.IntN(len(genTypes))]
		}
		filters = append(filters, f)
	}

	for i, f := range filters {
		t.Run(fmt.Sprintf("filter%d", i), func(t *testing.T) {
			loc, err := time.LoadLocation(f.tz)
			if err != nil {
				t.Fatal(err)
			}
			ref, err := Reference(snaps, staff, Filter{From: f.from, To: f.to, Type: f.typ, Loc: loc, Bucket: f.bucket, LotType: f.lotType})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %d auctions, %d viewers, %d lot groups, %d winners", f, ref.Auctions.Total, len(ref.Viewers), len(ref.Lots), len(ref.Winners))

			// summary
			v := f.values()
			v.Set("tz", f.tz)
			v.Set("bucket", string(f.bucket))
			got := serve[dto.DashboardSummary](t, h.Summary, g.streamer, "/api/v1/dashboard/summary", v)
			want := summaryDTO(ref, f)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("summary:\n got %+v\nwant %+v", got, want)
			}
			if s := got.Totals; s.ChannelPoints+s.Donations+s.Manual != s.Points {
				t.Errorf("channel points + donations + manual = %d, points %d", s.ChannelPoints+s.Donations+s.Manual, s.Points)
			}
			if sum := sumAuctionTotals(t, pool, g.streamer, f); sum != got.Totals.Points {
				t.Errorf("points %d, Σ auctions.total %d", got.Totals.Points, sum)
			}

			// viewers, every sort
			for _, sort := range []string{dto.ViewerSortAmount, dto.ViewerSortBids, dto.ViewerSortAuctions, dto.ViewerSortWins} {
				v := f.values()
				v.Set("sort", sort)
				got := serve[dto.DashboardViewers](t, h.Viewers, g.streamer, "/api/v1/dashboard/viewers", v)
				want := viewersDTO(ref.Viewers, sort, names)
				if !reflect.DeepEqual(got.Items, want) {
					t.Errorf("viewers sort=%s:\n got %+v\nwant %+v", sort, got.Items, want)
				}
			}

			// popular lots, every sort
			for _, sort := range []string{dto.LotSortAuctions, dto.LotSortBidders, dto.LotSortAmount, dto.LotSortWins} {
				v := url.Values{"from": {f.from.Format(time.RFC3339)}, "to": {f.to.Format(time.RFC3339)}, "lotType": {f.lotType}, "sort": {sort}}
				got := serve[dto.DashboardLots](t, h.Lots, g.streamer, "/api/v1/dashboard/lots", v)
				lots := ref.Lots
				if f.typ != "" { // the route takes no type: compare with the reference over every type
					all, err := Reference(snaps, staff, Filter{From: f.from, To: f.to, Loc: loc, LotType: f.lotType})
					if err != nil {
						t.Fatal(err)
					}
					lots = all.Lots
				}
				want := lotsDTO(lots, sort)
				if !reflect.DeepEqual(got.Items, want) {
					t.Errorf("lots sort=%s:\n got %+v\nwant %+v", sort, got.Items, want)
				}
			}

			// winners, every page
			var all []dto.WinnerRow
			cursor := ""
			for page := 0; ; page++ {
				v := f.values()
				if cursor != "" {
					v.Set("cursor", cursor)
				}
				got := serve[dto.DashboardWinners](t, h.Winners, g.streamer, "/api/v1/dashboard/winners", v)
				all = append(all, got.Items...)
				if cursor = got.NextCursor; cursor == "" || page > 10 {
					break
				}
			}
			if want := winnersDTO(ref.Winners); !reflect.DeepEqual(all, want) {
				t.Errorf("winners:\n got %+v\nwant %+v", all, want)
			}
		})
	}
}

// checkCoverage fails when the random fixture misses a case the reconciliation must cover.
func checkCoverage(t *testing.T, pool *pgxpool.Pool, streamerID string, snaps []auction.Auction) {
	t.Helper()
	staff := staffOf(t, pool, streamerID)
	seen := map[string]bool{}
	labels := map[string]bool{}
	for _, a := range snaps {
		seen["end:"+string(a.Winner.Method)] = true
		if a.Status == auction.StatusEnded && a.TypeLabel != "" {
			labels[a.TypeLabel] = true
			if a.Winner.Method != auction.EndNone {
				seen["custom type winner"] = true
			}
		}
		for _, l := range a.Lots {
			if l.Type != a.Type {
				seen["lot type differs"] = true
			}
			if l.LockedBP != nil {
				seen["locked lot"] = true
			}
			for _, b := range l.Bids {
				switch {
				case b.SplitGroupID != "":
					seen["split bid"] = true
				case b.Amount < 0:
					seen["negative correction"] = true
				}
				if staff(b.ParticipantID) {
					seen["staff bid"] = true
				}
				if b.Currency != "" {
					seen["currency"] = true
				}
				seen["source:"+string(b.Source)] = true
			}
		}
	}
	seen["custom type with two labels"] = len(labels) >= 2
	for _, k := range []string{"end:topBid", "end:wheel", "end:none", "lot type differs", "locked lot", "split bid",
		"negative correction", "staff bid", "currency", "source:twitch", "source:manual", "source:donationalerts",
		"custom type winner", "custom type with two labels"} {
		if !seen[k] {
			t.Errorf("the fixture has no %s", k)
		}
	}
	var keys int
	if err := pool.QueryRow(context.Background(), `SELECT count(DISTINCT auction_id) FROM history_lots
		WHERE streamer_id = $1 AND lot_key = 'steam:1030300'`, streamerID).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	if keys < 2 {
		t.Errorf("the Steam-linked lot is in %d auctions, want ≥ 2", keys)
	}
}

type nameRow struct {
	nickname, source string
}

func participantNames(t *testing.T, pool *pgxpool.Pool, streamerID string) map[string]nameRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT id::text, CASE WHEN erased_at IS NULL THEN nickname ELSE 'Anonymous' END, source
		FROM participants WHERE streamer_id = $1`, streamerID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]nameRow{}
	var id string
	var n nameRow
	if _, err := pgx.ForEachRow(rows, []any{&id, &n.nickname, &n.source}, func() error { out[id] = n; return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

func sumAuctionTotals(t *testing.T, pool *pgxpool.Pool, streamerID string, f recFilter) int64 {
	t.Helper()
	var sum int64
	if err := pool.QueryRow(context.Background(), `SELECT coalesce(sum(total), 0)::bigint FROM auctions
		WHERE streamer_id = $1 AND status = 'ended' AND ended_at >= $2 AND ended_at < $3 AND ($4 = '' OR type = $4)`,
		streamerID, f.from, f.to, f.typ).Scan(&sum); err != nil {
		t.Fatal(err)
	}
	return sum
}

// --- the reference figures as the endpoints answer them -----------------------------------

func summaryDTO(ref Figures, f recFilter) dto.DashboardSummary {
	out := dto.DashboardSummary{
		Range: dto.DashboardRange{From: f.from, To: f.to, TZ: f.tz, Type: f.typ, Bucket: string(f.bucket)},
		Auctions: dto.DashboardAuctions{Total: ref.Auctions.Total, ByType: typeCounts(ref.Auctions.ByType, ref.Auctions.TypeLabels),
			Series: []dto.DashboardBucket{}},
		Totals: dto.DashboardTotals{Points: ref.Totals.Points, ChannelPoints: ref.Totals.ChannelPoints,
			Donations: ref.Totals.Donations, Manual: ref.Totals.Manual, Money: []dto.MoneyTotal{}},
		ActiveViewers: ref.ActiveViewers,
		Activity:      dto.DashboardActivity{Days: []dto.DayCount{}, Weekdays: ref.Activity.Weekdays[:]},
	}
	for _, b := range ref.Auctions.Series {
		out.Auctions.Series = append(out.Auctions.Series, dto.DashboardBucket{Start: b.Start, Count: b.Count, ByType: typeCounts(b.ByType, ref.Auctions.TypeLabels)})
	}
	for _, c := range sortedKeys(ref.Totals.Money) {
		out.Totals.Money = append(out.Totals.Money, dto.MoneyTotal{Currency: c, Amount: ref.Totals.Money[c]})
	}
	for _, d := range ref.Activity.Days {
		out.Activity.Days = append(out.Activity.Days, dto.DayCount{Date: d.Date, Bids: d.Bids})
	}
	return out
}

// viewersDTO sorts like viewerOrders: the figure descending, amount descending, id.
func viewersDTO(ref []ViewerStat, sort string, names map[string]nameRow) []dto.ViewerStat {
	key := map[string]func(ViewerStat) int64{
		dto.ViewerSortAmount:   func(v ViewerStat) int64 { return v.Amount },
		dto.ViewerSortBids:     func(v ViewerStat) int64 { return int64(v.Bids) },
		dto.ViewerSortAuctions: func(v ViewerStat) int64 { return int64(v.Auctions) },
		dto.ViewerSortWins:     func(v ViewerStat) int64 { return int64(v.Wins) },
	}[sort]
	vs := slices.Clone(ref)
	slices.SortFunc(vs, func(x, y ViewerStat) int {
		return cmp.Or(cmp.Compare(key(y), key(x)), cmp.Compare(y.Amount, x.Amount), cmp.Compare(x.ParticipantID, y.ParticipantID))
	})
	out := []dto.ViewerStat{}
	for _, v := range vs[:min(len(vs), 100)] {
		n := names[v.ParticipantID]
		out = append(out, dto.ViewerStat{ParticipantID: v.ParticipantID, Nickname: n.nickname, Source: n.source,
			Amount: v.Amount, Bids: v.Bids, Auctions: v.Auctions, Wins: v.Wins,
			LongestStreak: v.LongestStreak, CurrentStreak: v.CurrentStreak})
	}
	return out
}

// lotsDTO sorts like lotOrders: the figure descending, auctions descending, key.
func lotsDTO(ref []LotStat, sort string) []dto.LotStat {
	key := map[string]func(LotStat) int64{
		dto.LotSortAuctions: func(l LotStat) int64 { return int64(l.Auctions) },
		dto.LotSortBidders:  func(l LotStat) int64 { return int64(l.Bidders) },
		dto.LotSortAmount:   func(l LotStat) int64 { return l.Amount },
		dto.LotSortWins:     func(l LotStat) int64 { return int64(l.Wins) },
	}[sort]
	ls := slices.Clone(ref)
	slices.SortFunc(ls, func(x, y LotStat) int {
		return cmp.Or(cmp.Compare(key(y), key(x)), cmp.Compare(y.Auctions, x.Auctions), cmp.Compare(x.Key, y.Key))
	})
	out := []dto.LotStat{}
	for _, l := range ls[:min(len(ls), 50)] {
		links := []dto.Link{}
		for _, k := range l.Links {
			links = append(links, dto.Link{Kind: string(k.Kind), URL: k.URL})
		}
		out = append(out, dto.LotStat{Key: l.Key, Name: l.Name, Type: l.Type, Links: links,
			Auctions: l.Auctions, Bidders: l.Bidders, Amount: l.Amount, Wins: l.Wins})
	}
	return out
}

func winnersDTO(ref []WinnerRow) []dto.WinnerRow {
	var out []dto.WinnerRow
	for _, w := range ref {
		out = append(out, dto.WinnerRow{AuctionID: w.AuctionID, AuctionName: w.AuctionName, Type: w.Type, TypeLabel: w.TypeLabel,
			LotName: w.LotName, Method: string(w.Method), ChanceBp: w.ChanceBp, Total: w.Total, EndedAt: w.EndedAt.UTC()})
	}
	return out
}
