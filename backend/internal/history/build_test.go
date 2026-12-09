package history

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"

	"auc/backend/internal/auction"
)

const (
	tw = auction.SourceTwitch
	mn = auction.SourceManual
	da = auction.SourceDonationAlerts
)

// lotSummary is the part of a LotRow the golden tables compare.
type lotSummary struct {
	LotID                 string
	Place                 int
	Total, Effective      int64
	Won                   bool
	BidCount, BidderCount int
}

type partSummary struct {
	ParticipantID string
	Bids          int
	Amount        int64
	Lots          int
	Won, Staff    bool
}

func summarize(r Rows) ([]lotSummary, []partSummary) {
	var ls []lotSummary
	for _, l := range r.Lots {
		ls = append(ls, lotSummary{l.LotID, l.Place, l.Total, l.Effective, l.Won, l.BidCount, l.BidderCount})
	}
	var ps []partSummary
	for _, p := range r.Participants {
		ps = append(ps, partSummary{p.ParticipantID, p.Bids, p.Amount, p.Lots, p.Won, p.Staff})
	}
	return ls, ps
}

func TestBuildGolden(t *testing.T) {
	split := bfSplit("g1", "v2", tw, 5, 200, 100) // one original bid of 300, split over B and A

	tests := []struct {
		name      string
		snap      auction.Auction
		staff     func(string) bool
		lots      []lotSummary
		parts     []partSummary
		count     int
		bidCount  int
		wantStaff map[string]bool // bid id → staff
	}{
		{
			name: "top bid with a split bid, staff bids and a negative correction",
			snap: bfNew("a1", "games").
				lot("A", "Alpha", bfBid("b1", "v1", 100, tw, 1), bfBid("b2", "v2", 50, da, 2), split[1], bfBid("b3", "staff", 20, mn, 3)).
				lot("B", "Beta", split[0], bfBid("b4", "v1", 150, tw, 6)).
				lot("C", "Gamma", bfBid("b5", "staff", 50, mn, 7), bfBid("b6", "staff", -50, mn, 8)).
				endTop("B"),
			staff: bfStaff("staff"),
			lots: []lotSummary{
				{"B", 1, 350, 350, true, 2, 2},
				{"A", 2, 270, 270, false, 4, 2},
				{"C", 3, 0, 0, false, 2, 0},
			},
			parts: []partSummary{
				{"staff", 3, 20, 2, false, true},
				{"v1", 2, 250, 2, true, false},
				{"v2", 2, 350, 2, true, false},
			},
			count: 2, bidCount: 8,
			wantStaff: map[string]bool{"b3": true, "b5": true, "b6": true, "b1": false},
		},
		{
			name: "locked lot: place by effective, not total",
			snap: bfNew("a2", "movies").
				lot("A", "Big", bfBid("b1", "v1", 1000, tw, 1)).
				lot("B", "Locked", bfBid("b2", "v2", 10, tw, 2)).with(func(l *auction.Lot) { l.LockedBP = bfPtr(6000) }).
				lot("C", "Small", bfBid("b3", "v3", 500, tw, 3)).
				endTop("B"),
			lots: []lotSummary{
				{"B", 1, 10, 2250, true, 1, 1}, // 1500 × 6000 / 4000
				{"A", 2, 1000, 1000, false, 1, 1},
				{"C", 3, 500, 500, false, 1, 1},
			},
			parts: []partSummary{
				{"v1", 1, 1000, 1, false, false},
				{"v2", 1, 10, 1, true, false},
				{"v3", 1, 500, 1, false, false},
			},
			count: 3, bidCount: 3,
		},
		{
			name: "ties in place by number; ended without a winner",
			snap: bfNew("a3", "games").
				lot("A", "One", bfBid("b1", "v1", 100, tw, 1)).
				lot("B", "Two", bfBid("b2", "v2", 300, tw, 2)).
				lot("C", "Three", bfBid("b3", "v1", 100, tw, 3)).
				lot("D", "Four").
				endTop(""),
			lots: []lotSummary{
				{"B", 1, 300, 300, false, 1, 1},
				{"A", 2, 100, 100, false, 1, 1},
				{"C", 3, 100, 100, false, 1, 1},
				{"D", 4, 0, 0, false, 0, 0},
			},
			parts: []partSummary{
				{"v1", 2, 200, 2, false, false},
				{"v2", 1, 300, 1, false, false},
			},
			count: 2, bidCount: 3,
		},
		{
			name: "wheel: the spin's winner wins, not the top lot",
			snap: bfNew("a4", "anime").
				lot("A", "Top", bfBid("b1", "v1", 900, tw, 1)).
				lot("B", "Lucky", bfBid("b2", "v2", 100, tw, 2), bfBid("b3", "v1", 5, tw, 3)).
				endWheel("B"),
			lots: []lotSummary{
				{"A", 1, 900, 900, false, 1, 1},
				{"B", 2, 105, 105, true, 2, 2},
			},
			parts: []partSummary{
				{"v1", 2, 905, 2, true, false},
				{"v2", 1, 100, 1, true, false},
			},
			count: 2, bidCount: 3,
		},
		{
			name: "only staff bids: no participants counted",
			snap: bfNew("a5", "other").
				lot("A", "Solo", bfBid("b1", "staff", 40, mn, 1)).
				endTop("A"),
			staff: bfStaff("staff"),
			lots:  []lotSummary{{"A", 1, 40, 40, true, 1, 0}},
			parts: []partSummary{{"staff", 1, 40, 1, true, true}},
			count: 0, bidCount: 1,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			before := tc.snap.Clone()
			rows, err := Build(tc.snap, tc.staff)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(before, tc.snap) {
				t.Fatal("Build changed its input")
			}
			ls, ps := summarize(rows)
			if !reflect.DeepEqual(ls, tc.lots) {
				t.Errorf("lots:\n got %+v\nwant %+v", ls, tc.lots)
			}
			if !reflect.DeepEqual(ps, tc.parts) {
				t.Errorf("participants:\n got %+v\nwant %+v", ps, tc.parts)
			}
			if rows.ParticipantCount != tc.count {
				t.Errorf("participant count = %d, want %d", rows.ParticipantCount, tc.count)
			}
			if len(rows.Bids) != tc.bidCount {
				t.Errorf("bid rows = %d, want %d", len(rows.Bids), tc.bidCount)
			}
			for _, b := range rows.Bids {
				if want, ok := tc.wantStaff[b.BidID]; ok && b.Staff != want {
					t.Errorf("bid %s staff = %v, want %v", b.BidID, b.Staff, want)
				}
			}
			checkRows(t, tc.snap, rows)
		})
	}
}

func TestBuildRowFields(t *testing.T) {
	b := bfBid("b1", "v1", 100, da, 1)
	b.OriginalAmount, b.Currency = bfPtr(int64(250)), "RUB"
	snap := bfNew("a1", "custom:quiz").
		lot("A", "Hollow Knight: Silksong", b).with(func(l *auction.Lot) {
		l.Links = []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1030300/Hollow_Knight_Silksong/"}}
	}).
		lot("B", "Typed").with(func(l *auction.Lot) { l.Type = "games" }).
		endTop("A")
	snap.TypeLabel = "Quiz"
	rows, err := Build(snap, nil)
	if err != nil {
		t.Fatal(err)
	}
	l := rows.Lots[0]
	want := LotRow{
		AuctionID: "a1", LotID: "A", StreamerID: "s-1", EndedAt: snap.EndedAt, Number: 1,
		Name: "Hollow Knight: Silksong", Type: "custom:quiz", Links: snap.Lots[0].Links, LotKey: "steam:1030300",
		Total: 100, Effective: 100, Place: 1, Won: true, BidCount: 1, BidderCount: 1,
	}
	if !reflect.DeepEqual(l, want) {
		t.Errorf("lot row:\n got %+v\nwant %+v", l, want)
	}
	if rows.Lots[1].Type != "games" || rows.Lots[1].LotKey != "name:typed" {
		t.Errorf("second lot row = %+v", rows.Lots[1])
	}
	gotBid := rows.Bids[0]
	wantBid := BidRow{
		AuctionID: "a1", BidID: "b1", StreamerID: "s-1", LotID: "A", ParticipantID: "v1", TextKey: "b1",
		Source: da, Amount: 100, OriginalAmount: bfPtr(int64(250)), Currency: "RUB",
		CreatedAt: b.CreatedAt, EndedAt: snap.EndedAt,
	}
	if !reflect.DeepEqual(gotBid, wantBid) {
		t.Errorf("bid row:\n got %+v\nwant %+v", gotBid, wantBid)
	}
	*snap.Lots[0].Bids[0].OriginalAmount = 1
	snap.Lots[0].Links[0].URL = "changed"
	if *gotBid.OriginalAmount != 250 || rows.Lots[0].Links[0].URL == "changed" {
		t.Error("rows share memory with the snapshot")
	}
	p := rows.Participants[0]
	if p.AuctionType != "custom:quiz" || !p.EndedAt.Equal(snap.EndedAt) || p.StreamerID != "s-1" || p.AuctionID != "a1" {
		t.Errorf("participant row = %+v", p)
	}
}

func TestBuildRefuses(t *testing.T) {
	live := bfNew("a1", "games").lot("A", "x", bfBid("b1", "v1", 10, tw, 1)).a
	pending := bfNew("a2", "games").endTop("")
	pending.Pending = []auction.Bid{bfBid("q1", "v1", 10, tw, 1)}
	broken := bfNew("a3", "games").lot("A", "x", bfBid("b1", "v1", 10, tw, 1)).endTop("A")
	broken.Lots[0].Total = 11
	for name, snap := range map[string]auction.Auction{"live": live, "pending": pending, "broken total": broken} {
		if _, err := Build(snap, nil); !errors.Is(err, ErrNotProjectable) {
			t.Errorf("%s: err = %v, want ErrNotProjectable", name, err)
		}
	}
}

func TestBuildDeterministic(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	snap := randomEnded(r, 0)
	a, err := Build(snap, bfStaff("p0"))
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		b, err := Build(snap, bfStaff("p0"))
		if err != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("Build is not deterministic (err %v)", err)
		}
	}
}

// TestBuildProperty checks the projection invariants of m5-design §12.1 on random ended
// snapshots: per lot Σ bid rows = lot total, Σ lot totals = Summary total, one bid row per
// bid record, every participant row's bids = its distinct text keys. The engine-driven
// variant (random commands through the actor) is the reconciliation test of PR 9.
func TestBuildProperty(t *testing.T) {
	seed := rand.Uint64()
	t.Logf("seed %d", seed)
	r := rand.New(rand.NewPCG(seed, 7))
	for i := range 300 {
		snap := randomEnded(r, i)
		staff := bfStaff("p0")
		rows, err := Build(snap, staff)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		checkRows(t, snap, rows)
	}
}

// checkRows asserts the invariants every Build result must satisfy.
func checkRows(t *testing.T, snap auction.Auction, rows Rows) {
	t.Helper()
	sum := auction.SummaryOf(snap)
	if len(rows.Bids) != snap.BidCount {
		t.Fatalf("%d bid rows, %d bid records", len(rows.Bids), snap.BidCount)
	}
	if len(rows.Lots) != len(snap.Lots) {
		t.Fatalf("%d lot rows, %d lots", len(rows.Lots), len(snap.Lots))
	}
	perLot := map[string]int64{}
	textsOf := map[string]map[string]bool{}
	for _, b := range rows.Bids {
		perLot[b.LotID] += b.Amount
		if textsOf[b.ParticipantID] == nil {
			textsOf[b.ParticipantID] = map[string]bool{}
		}
		textsOf[b.ParticipantID][b.TextKey] = true
	}
	var total int64
	places := make([]int, 0, len(rows.Lots))
	won := 0
	for _, l := range rows.Lots {
		if perLot[l.LotID] != l.Total {
			t.Fatalf("lot %s: Σ bid rows %d != total %d", l.LotID, perLot[l.LotID], l.Total)
		}
		orig, _ := snap.Lot(l.LotID)
		if orig.Total != l.Total {
			t.Fatalf("lot %s: row total %d != snapshot %d", l.LotID, l.Total, orig.Total)
		}
		total += l.Total
		places = append(places, l.Place)
		if l.Won {
			won++
		}
	}
	if total != sum.Stats.Total {
		t.Fatalf("Σ lot totals %d != summary total %d", total, sum.Stats.Total)
	}
	for i, p := range places {
		if p != i+1 {
			t.Fatalf("places %v are not 1..n in row order", places)
		}
	}
	for i := 1; i < len(rows.Lots); i++ {
		a, b := rows.Lots[i-1], rows.Lots[i]
		if a.Effective < b.Effective || (a.Effective == b.Effective && a.Number > b.Number) {
			t.Fatalf("lots %d and %d are out of place order", a.Number, b.Number)
		}
	}
	wantWon := 0
	if snap.Winner != nil && snap.Winner.Method != auction.EndNone {
		wantWon = 1
	}
	if won != wantWon {
		t.Fatalf("%d lots won, want %d", won, wantWon)
	}
	nonStaff := 0
	var partAmount int64
	for _, p := range rows.Participants {
		if p.Bids != len(textsOf[p.ParticipantID]) {
			t.Fatalf("participant %s: bids %d != distinct text keys %d", p.ParticipantID, p.Bids, len(textsOf[p.ParticipantID]))
		}
		if !p.Staff {
			nonStaff++
		}
		partAmount += p.Amount
	}
	if nonStaff != rows.ParticipantCount {
		t.Fatalf("participant count %d != non-staff rows %d", rows.ParticipantCount, nonStaff)
	}
	if partAmount != total {
		t.Fatalf("Σ participant amounts %d != Σ lot totals %d", partAmount, total)
	}
	if len(rows.Participants) != len(textsOf) {
		t.Fatalf("%d participant rows, %d participants with bids", len(rows.Participants), len(textsOf))
	}
	if !slices.IsSortedFunc(rows.Participants, func(a, b ParticipantRow) int {
		return compareStrings(a.ParticipantID, b.ParticipantID)
	}) {
		t.Fatal("participant rows are not sorted by id")
	}
}

func compareStrings(a, b string) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// randomEnded builds a random ended snapshot that passes auction.Check: up to 8 lots, some
// locked, bids from 6 participants ("p0" is staff and bids manually), split bids spanning
// lots, negative manual corrections that keep lot totals ≥ 0, ended by top bid, wheel or
// without a winner.
func randomEnded(r *rand.Rand, n int) auction.Auction {
	f := bfNew(fmt.Sprintf("a%d", n), auction.BuiltinTypes[r.IntN(len(auction.BuiltinTypes))])
	nLots := r.IntN(8)
	bidSeq, sumBP := 0, 0
	newBid := func(pid string, amount int64) auction.Bid {
		bidSeq++
		src := tw
		switch {
		case pid == "p0":
			src = mn
		case r.IntN(4) == 0:
			src = da
		}
		return bfBid(fmt.Sprintf("b%d", bidSeq), pid, amount, src, r.IntN(600))
	}
	for i := range nLots {
		var bids []auction.Bid
		var total int64
		for range r.IntN(6) {
			pid := fmt.Sprintf("p%d", r.IntN(6))
			b := newBid(pid, int64(1+r.IntN(500)))
			bids = append(bids, b)
			total += b.Amount
		}
		if total > 1 && r.IntN(4) == 0 { // a manual correction down, never below zero
			b := newBid("p0", -int64(1+r.IntN(int(total-1))))
			bids = append(bids, b)
		}
		f.lot(fmt.Sprintf("L%d", i), fmt.Sprintf("Lot %d", r.IntN(4)))
		f.a.Lots[i].Bids = append(f.a.Lots[i].Bids, bids...)
		if r.IntN(5) == 0 && sumBP < 8000 {
			bp := 1 + r.IntN(1999)
			sumBP += bp
			f.a.Lots[i].LockedBP = &bp
		}
	}
	// split bids: one original bid's parts spread over up to three lots
	for k := 0; nLots > 0 && k < r.IntN(3); k++ {
		pid := fmt.Sprintf("p%d", 1+r.IntN(5))
		group := fmt.Sprintf("g%d-%d", n, k)
		for j := range 1 + r.IntN(3) {
			part := bfBid(fmt.Sprintf("%s-p%d", group, j), pid, int64(1+r.IntN(100)), tw, r.IntN(600))
			part.SplitGroupID = group
			li := r.IntN(nLots)
			f.a.Lots[li].Bids = append(f.a.Lots[li].Bids, part)
		}
	}
	f.a.BidCount = 0
	for i := range f.a.Lots {
		l := &f.a.Lots[i]
		r.Shuffle(len(l.Bids), func(x, y int) { l.Bids[x], l.Bids[y] = l.Bids[y], l.Bids[x] })
		// a correction first would make a running total negative, which Check allows (only
		// the final total counts); keep the order random.
		l.Total = l.Sum()
		f.a.BidCount += len(l.Bids)
	}
	slots := auction.AuctionSlots(f.a)
	switch {
	case len(slots) > 0 && r.IntN(3) == 0:
		snap := f.endWheel(slots[r.IntN(len(slots))].Key)
		mustCheck(snap)
		return snap
	case nLots > 0 && r.IntN(4) != 0:
		snap := f.endTop(f.a.Lots[r.IntN(nLots)].ID)
		mustCheck(snap)
		return snap
	default:
		snap := f.endTop("")
		mustCheck(snap)
		return snap
	}
}

func mustCheck(a auction.Auction) {
	if err := auction.Check(a); err != nil {
		panic(fmt.Sprintf("fixture fails auction.Check: %v", err))
	}
}

func TestChanceBp(t *testing.T) {
	tests := []struct {
		e, pool int64
		want    *int
	}{
		{1, 3, intp(3333)},
		{2, 3, intp(6667)},
		{1, 8, intp(1250)},
		{1, 20_000, intp(1)}, // 0.5 bp rounds up
		{1, 40_000, intp(0)},
		{5, 5, intp(10_000)},
		{0, 5, intp(0)},
		{1, 0, nil},
		{10_000_000_000_000, 10_000_000_000_000, intp(10_000)},
		{999_900_000_000_000, 1_000_000_000_000_000, intp(9_999)},
		{1_000_000_000_000_000, 1_000_000_000_000_000, intp(10_000)},
	}
	for _, tc := range tests {
		got := ChanceBp(tc.e, tc.pool)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ChanceBp(%d, %d) = %v, want %v", tc.e, tc.pool, deref(got), deref(tc.want))
		}
	}
}

func deref(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func intp(v int) *int { return &v }
