package dashboard

import (
	"fmt"
	"reflect"
	"testing"
	"time"
	_ "time/tzdata" // embedded zone data: the tests do not depend on the host

	"auc/backend/internal/auction"
)

// Hand-built ended snapshots (they need not pass auction.Check: Reference reads only the
// fields it documents). Times are UTC; the figures below are worked out by hand.

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func bid(id, pid string, amount int64, src auction.Source, created string) auction.Bid {
	return auction.Bid{ID: id, ParticipantID: pid, Amount: amount, Source: src, CreatedAt: at(created)}
}

func lot(id string, number int, name, typ string, bids ...auction.Bid) auction.Lot {
	l := auction.Lot{ID: id, Number: number, Name: name, Type: typ, Bids: bids}
	l.Total = l.Sum()
	return l
}

func ended(id, typ, name, endedAt string, winner *auction.Winner, lots ...auction.Lot) auction.Auction {
	a := auction.New(id, "s-1", typ)
	a.Name, a.Status, a.EndedAt, a.Lots = name, auction.StatusEnded, at(endedAt), lots
	a.CreatedAt = a.EndedAt.Add(-3 * time.Hour)
	if winner == nil {
		winner = &auction.Winner{Method: auction.EndNone}
	}
	a.Winner = winner
	return a
}

func top(l auction.Lot, pool int64) *auction.Winner {
	return &auction.Winner{LotID: l.ID, LotName: l.Name, Total: l.Total, Effective: l.Total, Method: auction.EndTopBid, PoolTotal: pool, AtOrBelow: pool}
}

func split(group, pid string, amount int64, created string, part int) auction.Bid {
	b := bid(fmt.Sprintf("%s-p%d", group, part), pid, amount, auction.SourceTwitch, created)
	b.SplitGroupID = group
	return b
}

const steamElden = "https://store.steampowered.com/app/1245620/ELDEN_RING/"

func fixture() []auction.Auction {
	b2 := bid("b2", "v2", 50, auction.SourceDonationAlerts, "2026-11-02T21:00:00Z")
	b2.OriginalAmount, b2.Currency = ptr(int64(500)), "RUB"

	a1l1 := lot("a1l1", 1, "Elden Ring", "",
		bid("b1", "v1", 100, auction.SourceTwitch, "2026-11-02T20:00:00Z"),
		b2,
		bid("b3", "staff", 30, auction.SourceManual, "2026-11-02T21:10:00Z"),
		split("g1", "v1", 60, "2026-11-02T20:30:00Z", 2),
	)
	a1l1.Links = []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1245620"}}
	a1l2 := lot("a1l2", 2, "Silksong", "", split("g1", "v1", 40, "2026-11-02T20:30:00Z", 1))
	a1 := ended("a1", "games", "Games night", "2026-11-02T21:30:00Z", top(a1l1, 280), a1l1, a1l2)

	a2l1 := lot("a2l1", 1, "Dune", "",
		bid("b4", "v2", 200, auction.SourceTwitch, "2026-11-10T10:00:00Z"),
		bid("b5", "staff", 50, auction.SourceManual, "2026-11-10T10:05:00Z"),
		bid("b6", "staff", -20, auction.SourceManual, "2026-11-10T10:06:00Z"),
	)
	a2l2 := lot("a2l2", 2, "Elden Ring", "games", bid("b7", "v3", 70, auction.SourceTwitch, "2026-11-10T10:10:00Z"))
	a2l2.Links = []auction.Link{{Kind: "steam", URL: steamElden}}
	a2 := ended("a2", "movies", "Movie night", "2026-11-10T12:00:00Z", top(a2l1, 300), a2l1, a2l2)

	a3 := ended("a3", "games", "Games again", "2026-11-30T20:00:00Z", nil,
		lot("a3l1", 1, "elden ring!!", "", bid("b8", "v1", 10, auction.SourceTwitch, "2026-11-30T19:00:00Z")))

	// outside the range, and a live auction inside it: both left out
	a4 := ended("a4", "games", "Late", "2026-12-01T01:00:00Z", nil,
		lot("a4l1", 1, "x", "", bid("b9", "v3", 5, auction.SourceTwitch, "2026-12-01T00:30:00Z")))
	a5 := auction.New("a5", "s-1", "games")
	a5.Lots = []auction.Lot{lot("a5l1", 1, "y", "", bid("b10", "v3", 5, auction.SourceTwitch, "2026-11-20T00:30:00Z"))}

	return []auction.Auction{a3, a5, a1, a4, a2}
}

func ptr[T any](v T) *T { return &v }

func isStaff(id string) bool { return id == "staff" }

func TestReferenceFixture(t *testing.T) {
	msk, err := time.LoadLocation("Europe/Moscow")
	if err != nil {
		t.Fatal(err)
	}
	f := Filter{From: at("2026-11-01T00:00:00Z"), To: at("2026-12-01T00:00:00Z"), Loc: msk, Bucket: BucketWeek, LotType: "games"}
	got, err := Reference(fixture(), isStaff, f)
	if err != nil {
		t.Fatal(err)
	}
	want := Figures{
		Auctions: AuctionCounts{
			Total:      3,
			ByType:     map[string]int{"games": 2, "movies": 1},
			TypeLabels: map[string]string{},
			Series: []SeriesBucket{
				{Start: "2026-11-02", Count: 1, ByType: map[string]int{"games": 1}},  // a1: Tue 3 Nov 00:30 MSK
				{Start: "2026-11-09", Count: 1, ByType: map[string]int{"movies": 1}}, // a2: Tue 10 Nov
				{Start: "2026-11-30", Count: 1, ByType: map[string]int{"games": 1}},  // a3: Mon 30 Nov 23:00
			},
		},
		Totals: Totals{
			Points:        590, // 280 + 300 + 10, = Σ lot totals
			ChannelPoints: 480, // b1 100, g1 60+40, b4 200, b7 70, b8 10
			Donations:     50,  // b2
			Manual:        60,  // b3 30, b5 50, b6 −20
			Money:         map[string]int64{"RUB": 500},
		},
		ActiveViewers: 3,
		Activity: Activity{
			Days: []DayCount{
				{"2026-11-02", 2}, // b1, g1 (two parts, one bid)
				{"2026-11-03", 2}, // b2 at 00:00 MSK, b3
				{"2026-11-10", 4}, // b4, b5, b6, b7
				{"2026-11-30", 1}, // b8
			},
			Weekdays: [7]int{3, 6, 0, 0, 0, 0, 0},
		},
		Viewers: []ViewerStat{
			{ParticipantID: "v1", Amount: 210, Bids: 3, Auctions: 2, Wins: 1, LongestStreak: 1, CurrentStreak: 1},
			{ParticipantID: "v2", Amount: 250, Bids: 2, Auctions: 2, Wins: 2, LongestStreak: 2, CurrentStreak: 0},
			{ParticipantID: "v3", Amount: 70, Bids: 1, Auctions: 1, Wins: 0, LongestStreak: 1, CurrentStreak: 0},
		},
		Lots: []LotStat{
			{Key: "name:elden ring", Name: "elden ring!!", Type: "games", Auctions: 1, Bidders: 1, Amount: 10},
			{Key: "name:silksong", Name: "Silksong", Type: "games", Auctions: 1, Bidders: 1, Amount: 40},
			{Key: "steam:1245620", Name: "Elden Ring", Type: "games", Links: []auction.Link{{Kind: "steam", URL: steamElden}},
				Auctions: 2, Bidders: 3, Amount: 310, Wins: 1},
		},
		Winners: []WinnerRow{
			{AuctionID: "a2", AuctionName: "Movie night", Type: "movies", LotName: "Dune", Method: auction.EndTopBid,
				ChanceBp: ptr(7667), Total: 230, EndedAt: at("2026-11-10T12:00:00Z")},
			{AuctionID: "a1", AuctionName: "Games night", Type: "games", LotName: "Elden Ring", Method: auction.EndTopBid,
				ChanceBp: ptr(8571), Total: 240, EndedAt: at("2026-11-02T21:30:00Z")},
		},
	}
	compare(t, got, want)
	if got.Totals.ChannelPoints+got.Totals.Donations+got.Totals.Manual != got.Totals.Points {
		t.Error("channel points + donations + manual != points")
	}
}

func compare(t *testing.T, got, want Figures) {
	t.Helper()
	check := func(name string, g, w any) {
		if !reflect.DeepEqual(g, w) {
			t.Errorf("%s:\n got %+v\nwant %+v", name, g, w)
		}
	}
	check("auctions", got.Auctions, want.Auctions)
	check("totals", got.Totals, want.Totals)
	check("active viewers", got.ActiveViewers, want.ActiveViewers)
	check("activity", got.Activity, want.Activity)
	check("viewers", got.Viewers, want.Viewers)
	check("lots", got.Lots, want.Lots)
	check("winners", got.Winners, want.Winners)
}

func TestReferenceTypeFilterAndUTC(t *testing.T) {
	f := Filter{From: at("2026-11-01T00:00:00Z"), To: at("2026-12-01T00:00:00Z"), Type: "movies", Bucket: BucketMonth}
	got, err := Reference(fixture(), isStaff, f)
	if err != nil {
		t.Fatal(err)
	}
	if got.Auctions.Total != 1 || got.Totals.Points != 300 || got.Totals.Manual != 30 || got.Lots != nil {
		t.Errorf("movies only: %+v", got)
	}
	wantSeries := []SeriesBucket{{Start: "2026-11-01", Count: 1, ByType: map[string]int{"movies": 1}}}
	if !reflect.DeepEqual(got.Auctions.Series, wantSeries) {
		t.Errorf("series = %+v", got.Auctions.Series)
	}
	wantViewers := []ViewerStat{
		{ParticipantID: "v2", Amount: 200, Bids: 1, Auctions: 1, Wins: 1, LongestStreak: 1, CurrentStreak: 1},
		{ParticipantID: "v3", Amount: 70, Bids: 1, Auctions: 1, Wins: 0, LongestStreak: 1, CurrentStreak: 1},
	}
	if !reflect.DeepEqual(got.Viewers, wantViewers) {
		t.Errorf("viewers = %+v", got.Viewers)
	}

	// UTC: a1's bids all fall on 2 Nov
	all, err := Reference(fixture(), isStaff, Filter{From: f.From, To: f.To})
	if err != nil {
		t.Fatal(err)
	}
	if d := all.Activity.Days[0]; d != (DayCount{"2026-11-02", 4}) {
		t.Errorf("UTC first day = %+v, want 4 bids on 2026-11-02", d)
	}
	if all.Auctions.Series[0].Start != "2026-11-02" {
		t.Errorf("default bucket is the ISO week: %+v", all.Auctions.Series)
	}
}

func TestReferenceRange(t *testing.T) {
	snaps := fixture()
	// [From, To): an auction ending exactly at To is out, exactly at From is in
	f := Filter{From: at("2026-11-02T21:30:00Z"), To: at("2026-11-30T20:00:00Z")}
	got, err := Reference(snaps, isStaff, f)
	if err != nil {
		t.Fatal(err)
	}
	if got.Auctions.Total != 2 || got.Totals.Points != 580 {
		t.Errorf("range: %d auctions, %d points; want a1 and a2 (580)", got.Auctions.Total, got.Totals.Points)
	}
	empty, err := Reference(snaps, isStaff, Filter{From: at("2020-01-01T00:00:00Z"), To: at("2020-02-01T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	if empty.Auctions.Total != 0 || empty.ActiveViewers != 0 || empty.Viewers != nil || empty.Activity.Days != nil {
		t.Errorf("empty range: %+v", empty)
	}
	if _, err := Reference(snaps, isStaff, Filter{Bucket: "day"}); err == nil {
		t.Error("an unknown bucket must be refused")
	}
}

func TestReferenceStreaks(t *testing.T) {
	// one viewer, auctions a0..aN-1 one day apart; "x" = the viewer joined
	tests := []struct {
		pattern          string
		longest, current int
	}{
		{"x", 1, 1},
		{"-", 0, 0},
		{"xx-xxx", 3, 3},
		{"xxx--x", 3, 1},
		{"xxxx-", 4, 0},
		{"-x-x-x", 1, 1},
		{"x-xx-x", 2, 1},
	}
	for _, tc := range tests {
		var snaps []auction.Auction
		base := at("2026-10-01T12:00:00Z")
		for i, c := range tc.pattern {
			pid := "other"
			if c == 'x' {
				pid = "v"
			}
			end := base.AddDate(0, 0, i)
			snaps = append(snaps, ended(fmt.Sprintf("a%d", i), "games", "n", end.Format(time.RFC3339), nil,
				lot(fmt.Sprintf("l%d", i), 1, "l", "", bid(fmt.Sprintf("b%d", i), pid, 1, auction.SourceTwitch, end.Add(-time.Hour).Format(time.RFC3339)))))
		}
		got, err := Reference(snaps, nil, Filter{From: base.AddDate(0, 0, -1), To: base.AddDate(0, 1, 0)})
		if err != nil {
			t.Fatal(err)
		}
		var l, c int
		for _, v := range got.Viewers {
			if v.ParticipantID == "v" {
				l, c = v.LongestStreak, v.CurrentStreak
			}
		}
		if l != tc.longest || c != tc.current {
			t.Errorf("%s: streaks %d/%d, want %d/%d", tc.pattern, l, c, tc.longest, tc.current)
		}
	}
}

func TestReferenceWheelWinsAndSplitAcrossLots(t *testing.T) {
	// v1's split bid covers both lots; the wheel picks the smaller lot; v1 wins once, has
	// one bid, and both lots count the split as one bid each.
	l1 := lot("l1", 1, "Big", "", split("g", "v1", 90, "2026-11-05T10:00:00Z", 1), bid("b", "v2", 10, auction.SourceTwitch, "2026-11-05T10:01:00Z"))
	l2 := lot("l2", 2, "Small", "", split("g", "v1", 10, "2026-11-05T10:00:00Z", 2))
	w := &auction.Winner{LotID: "l2", LotName: "Small", Total: 10, Effective: 10, Method: auction.EndWheel, PoolTotal: 110, AtOrBelow: 10, SpinSeq: 9}
	a := ended("a", "games", "Wheel", "2026-11-05T12:00:00Z", w, l1, l2)
	got, err := Reference([]auction.Auction{a}, nil, Filter{From: at("2026-11-01T00:00:00Z"), To: at("2026-11-06T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	want := []ViewerStat{
		{ParticipantID: "v1", Amount: 100, Bids: 1, Auctions: 1, Wins: 1, LongestStreak: 1, CurrentStreak: 1},
		{ParticipantID: "v2", Amount: 10, Bids: 1, Auctions: 1, Wins: 0, LongestStreak: 1, CurrentStreak: 1},
	}
	if !reflect.DeepEqual(got.Viewers, want) {
		t.Errorf("viewers = %+v", got.Viewers)
	}
	if len(got.Winners) != 1 || got.Winners[0].Method != auction.EndWheel || *got.Winners[0].ChanceBp != 909 {
		t.Errorf("winners = %+v", got.Winners)
	}
	if got.Activity.Days[0].Bids != 2 {
		t.Errorf("activity = %+v, want 2 original bids", got.Activity.Days)
	}
}

func TestReferencePopularLotsLatestName(t *testing.T) {
	// same key in two lots of one auction and in a later auction: name and links come from
	// the latest auction; within one auction from the lowest lot number.
	l := func(id string, n int, name string) auction.Lot { return lot(id, n, name, "") }
	a := ended("a", "games", "n", "2026-11-05T12:00:00Z", nil, l("x2", 2, "Doom!"), l("x1", 1, "DOOM"))
	b := ended("b", "games", "n", "2026-11-06T12:00:00Z", nil, l("y2", 2, "doom."), l("y1", 1, "Doom"))
	got, err := Reference([]auction.Auction{a, b}, nil, Filter{From: at("2026-11-01T00:00:00Z"), To: at("2026-11-07T00:00:00Z"), LotType: "games"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Lots) != 1 || got.Lots[0].Name != "Doom" || got.Lots[0].Auctions != 2 || got.Lots[0].Key != "name:doom" {
		t.Errorf("lots = %+v", got.Lots)
	}
}

// TestReferenceTypeLabels: a custom type is named by the label of its latest auction in F;
// built-in types have no label; a winner row carries its auction's label.
func TestReferenceTypeLabels(t *testing.T) {
	custom := func(id, label, endedAt string, l auction.Lot) auction.Auction {
		a := ended(id, "custom:k1", "Custom "+id, endedAt, top(l, l.Total), l)
		a.TypeLabel = label
		return a
	}
	snaps := []auction.Auction{
		custom("c2", "Speed runs", "2026-11-20T20:00:00Z", lot("c2l1", 1, "B", "", bid("cb2", "v1", 20, auction.SourceTwitch, "2026-11-20T19:00:00Z"))),
		custom("c1", "Speedruns", "2026-11-03T20:00:00Z", lot("c1l1", 1, "A", "", bid("cb1", "v1", 10, auction.SourceTwitch, "2026-11-03T19:00:00Z"))),
		ended("g1", "games", "Games", "2026-11-10T20:00:00Z", nil),
	}
	got, err := Reference(snaps, nil, Filter{From: at("2026-11-01T00:00:00Z"), To: at("2026-12-01T00:00:00Z")})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]string{"custom:k1": "Speed runs"}; !reflect.DeepEqual(got.Auctions.TypeLabels, want) {
		t.Errorf("labels = %v, want %v", got.Auctions.TypeLabels, want)
	}
	if len(got.Winners) != 2 || got.Winners[0].TypeLabel != "Speed runs" || got.Winners[1].TypeLabel != "Speedruns" {
		t.Errorf("winners = %+v", got.Winners)
	}
	// Up to the first auction only: its label.
	got, _ = Reference(snaps, nil, Filter{From: at("2026-11-01T00:00:00Z"), To: at("2026-11-15T00:00:00Z")})
	if want := map[string]string{"custom:k1": "Speedruns"}; !reflect.DeepEqual(got.Auctions.TypeLabels, want) {
		t.Errorf("labels before the rename = %v, want %v", got.Auctions.TypeLabels, want)
	}
}

func TestBucketStart(t *testing.T) {
	msk, err1 := time.LoadLocation("Europe/Moscow")
	la, err2 := time.LoadLocation("America/Los_Angeles")
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	tests := []struct {
		ended  string
		loc    *time.Location
		bucket Bucket
		want   string
	}{
		{"2026-11-30T06:00:00Z", msk, BucketWeek, "2026-11-30"}, // Mon 09:00 MSK
		{"2026-11-30T06:00:00Z", la, BucketWeek, "2026-11-23"},  // Sun 22:00 PST
		{"2026-12-01T03:00:00Z", msk, BucketMonth, "2026-12-01"},
		{"2026-12-01T03:00:00Z", la, BucketMonth, "2026-11-01"},
		{"2026-11-08T12:00:00Z", time.UTC, BucketWeek, "2026-11-02"}, // Sunday → its Monday
		{"2026-03-08T10:30:00Z", la, BucketWeek, "2026-03-02"},       // the DST change day (Sunday)
		{"2027-01-01T00:00:00Z", time.UTC, BucketWeek, "2026-12-28"}, // ISO week across the year
	}
	for _, tc := range tests {
		if got := bucketStart(at(tc.ended).In(tc.loc), tc.bucket); got != tc.want {
			t.Errorf("bucketStart(%s, %s, %s) = %s, want %s", tc.ended, tc.loc, tc.bucket, got, tc.want)
		}
	}
}
