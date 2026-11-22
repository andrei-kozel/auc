package auction

import (
	"math"
	"strings"
	"testing"
)

// nearMax puts a lot "Big" with a paid bid of max-50 (built directly: no command makes one;
// totals are ≤ ~1e13 in practice) next to "A" (100) and "Mix" (+100, -100), with a pending
// paid bid of 100. It returns the harness at a state that Check accepts.
func nearMax(t *testing.T) *harness {
	h := newHarness(t)
	h.addLot("A", 100)
	mix := h.addLot("Mix", 100)
	h.do(streamer, SetLotAmount{LotID: mix.ID, Amount: 0}) // a -100 correction
	h.addLot("Big", 0)
	s := h.state.Clone()
	big := &s.Lots[2]
	big.Bids = []Bid{{ID: "huge", ParticipantID: "v", Amount: math.MaxInt64 - 50, Source: SourceTwitch, CreatedAt: t0, PlacedBy: "auto"}}
	big.Total = math.MaxInt64 - 50
	s.Pending = append(s.Pending, Bid{ID: "q", ParticipantID: "w", Amount: 100, Source: SourceTwitch, CreatedAt: t0})
	s.BidCount += 2
	if err := Check(s); err != nil {
		t.Fatal(err)
	}
	h.state = s
	return h
}

// TestDecideRefusesOverflowBeforeApply covers M1 review M1: the M1 commands check the target
// lot's total like Apply does, so Decide never returns an event that Apply refuses.
func TestDecideRefusesOverflowBeforeApply(t *testing.T) {
	h := nearMax(t)
	big, a, mix := h.lotByName("Big"), h.lotByName("A"), h.lotByName("Mix")
	for name, cmd := range map[string]Command{
		"queue.place":      PlacePendingBid{BidID: "q", LotID: big.ID},
		"queue.split":      SplitBid{BidID: "q", Parts: []SplitPart{{big.ID, 60}, {a.ID, 40}}},
		"lot.merge":        MergeLots{TargetLotID: big.ID, SourceLotIDs: []string{a.ID}},
		"lot.merge (into)": MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{big.ID}},
		"lot.addCost":      AddCost{LotID: big.ID, Amount: 100},
	} {
		if _, err := Decide(h.state, cmd, h.ctx(streamer)); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: err = %v, want invalid (overflow)", name, err)
		}
	}
	// Totals that fit are fine, even when a bid on the way would not: merging Mix (+100,
	// -100) into Big leaves Big's total unchanged, and so does undoing it (the old Apply
	// added and subtracted bid by bid and overflowed in between).
	merged := h.do(streamer, MergeLots{TargetLotID: big.ID, SourceLotIDs: []string{mix.ID}})
	if got := h.lotByName("Big").Total; got != math.MaxInt64-50 {
		t.Fatalf("Big after merge = %d", got)
	}
	if _, err := h.undo(streamer, merged[0].Seq); err != nil {
		t.Fatalf("undo of the merge: %v", err)
	}
	if got := h.lotByName("Mix"); got.Total != 0 || len(got.Bids) != 2 || h.lotByName("Big").Total != math.MaxInt64-50 {
		t.Fatalf("after unmerge: Mix %+v, Big %d", got, h.lotByName("Big").Total)
	}
}

// TestSubtractionOverflowIsAConflict: removing a negative correction whose lot would then
// pass MaxInt64 is refused as a conflict, never wrapped into a "negative total" or accepted.
func TestSubtractionOverflowIsAConflict(t *testing.T) {
	s := New("a", "s", "games")
	s.Lots = []Lot{{ID: "l", Number: 1, Name: "L", Total: math.MaxInt64 - 1, Bids: []Bid{
		{ID: "p", Amount: math.MaxInt64, Source: SourceTwitch, PlacedBy: "auto"},
		{ID: "one", Amount: 1, Source: SourceTwitch, PlacedBy: "auto"},
		{ID: "m", Amount: -2, Source: SourceManual},
	}}}
	s.NextLotNumber, s.BidCount = 2, 3
	if err := Check(s); err != nil {
		t.Fatalf("a total that fits, with an intermediate sum that does not: %v", err)
	}
	ctx := DecideContext{Now: t0, Actor: streamer, NewID: func() string { return "x" }}
	if _, err := Decide(s, RemoveBid{LotID: "l", BidID: "m"}, ctx); CodeOf(err) != CodeConflict {
		t.Errorf("removing -2 from MaxInt64-1: err = %v, want conflict", err)
	}
	if _, err := Decide(s, RemoveBid{LotID: "l", BidID: "one", PaidBids: PaidAccept}, ctx); err != nil {
		t.Errorf("removing +1 fits: %v", err)
	}
	if v, ok := subAmount(math.MaxInt64, -1); ok {
		t.Errorf("subAmount(MaxInt64, -1) = %d, want overflow", v)
	}
	if _, ok := subAmount(0, math.MinInt64); ok {
		t.Error("subAmount(0, MinInt64) must overflow")
	}
	if v, ok := subAmount(5, 7); !ok || v != -2 {
		t.Errorf("subAmount(5, 7) = %d, %v", v, ok)
	}
	if v, ok := sumBids([]Bid{{Amount: math.MaxInt64}, {Amount: math.MaxInt64}, {Amount: -math.MaxInt64}}); !ok || v != math.MaxInt64 {
		t.Errorf("sumBids through 2·MaxInt64 back to MaxInt64 = %d, %v", v, ok)
	}
	if _, ok := sumBids([]Bid{{Amount: math.MinInt64}, {Amount: -1}}); ok {
		t.Error("sumBids below MinInt64 must overflow")
	}
}

func TestSummaryTotalSaturates(t *testing.T) {
	s := New("a", "s", "games")
	s.Status, s.EndedAt, s.Winner = StatusEnded, t0, &Winner{Method: EndNone}
	s.Lots = []Lot{{ID: "x", Total: math.MaxInt64 - 1}, {ID: "y", Total: 5}}
	if got := SummaryOf(s).Stats.Total; got != math.MaxInt64 {
		t.Fatalf("Stats.Total = %d, want MaxInt64 (saturated)", got)
	}
}

// TestInverseOverflowChecks covers the two checks the fix review's mutation run found
// untested: moveBid into a lot whose total would overflow, and unmerge whose moved bids sum
// past MaxInt64 (both conflicts that say so, not a wrapped "negative" message).
func TestInverseOverflowChecks(t *testing.T) {
	h := nearMax(t)
	a, big := h.lotByName("A"), h.lotByName("Big")
	_, err := decide(h.state, moveBid{BidID: a.Bids[0].ID, To: BidLocation{LotID: big.ID}}, h.ctx(streamer), false)
	if de, ok := err.(*Error); !ok || de.Code != CodeConflict || !strings.Contains(de.Msg, "overflow") {
		t.Errorf("moveBid into a full lot: err = %v, want a conflict about overflow", err)
	}

	s := New("a", "s", "games")
	p1 := Bid{ID: "p1", Amount: math.MaxInt64, Source: SourceTwitch, PlacedBy: "auto"}
	p2 := Bid{ID: "p2", Amount: 1, Source: SourceTwitch, PlacedBy: "auto"}
	s.Lots = []Lot{{ID: "t", Number: 1, Name: "T", Total: math.MaxInt64 - 1,
		Bids: []Bid{p1, p2, {ID: "m", Amount: -2, Source: SourceManual}}}}
	s.NextLotNumber, s.BidCount = 4, 3
	if err := Check(s); err != nil {
		t.Fatal(err)
	}
	merge := LotsMerged{TargetLotID: "t", MovedBidIDs: []string{"p1", "p2"}, Sources: []MergeSource{
		{Lot: Lot{ID: "s1", Number: 2, Name: "S1", Bids: []Bid{p1}}, Index: 1},
		{Lot: Lot{ID: "s2", Number: 3, Name: "S2", Bids: []Bid{p2}}, Index: 2},
	}}
	_, err = decideUnmerge(&s, unmerge{Merge: merge}, DecideContext{Now: t0})
	if de, ok := err.(*Error); !ok || de.Code != CodeConflict || !strings.Contains(de.Msg, "overflow") {
		t.Errorf("unmerge of bids summing past MaxInt64: err = %v, want a conflict about overflow", err)
	}
}
