package auction

import (
	"math"
	"testing"
	"time"
)

// Tests for the M1 review lows and nits of the domain (L20, L22–L25, nits).

func TestBidChunks(t *testing.T) {
	for amount, want := range map[int64]int{
		-5: 0, 0: 0, 1: 1, MaxBidAmount: 1, MaxBidAmount + 1: 2, 3 * MaxBidAmount: 3,
		math.MaxInt64:                    int(math.MaxInt64/MaxBidAmount) + 1, // the old (a+M-1)/M overflowed here
		math.MaxInt64 - MaxBidAmount + 2: int(math.MaxInt64 / MaxBidAmount),
	} {
		if got := bidChunks(amount); got != want {
			t.Errorf("bidChunks(%d) = %d, want %d", amount, got, want)
		}
	}
	// At the largest cap maxLotAmount saturates, and a lot of that amount still counts.
	ent := Entitlements{MaxBids: math.MaxInt}
	if n := bidChunks(maxLotAmount(ent)); n <= 0 {
		t.Errorf("bidChunks(maxLotAmount) = %d", n)
	}
}

// TestUndoPayloadsDoNotAliasTheLog covers L22: SplitReverted and MergeReverted are copies of
// the BidSplit/LotsMerged in the log, not views into it.
func TestUndoPayloadsDoNotAliasTheLog(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 3)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 10})
	split := h.do(streamer, SplitBid{BidID: h.state.Pending[0].ID, Parts: []SplitPart{{a.ID, 4}, {b.ID, 6}}})[0]
	sp := split.Payload.(BidSplit)
	sp.Source.OriginalAmount = ptr(int64(10))
	split.Payload = sp
	got, err := decideUnsplit(&h.state, unsplit{Split: sp})
	if err != nil {
		t.Fatal(err)
	}
	rev := got[0].(SplitReverted)
	if &rev.Parts[0] == &sp.Parts[0] || rev.Source.OriginalAmount == sp.Source.OriginalAmount {
		t.Error("SplitReverted shares memory with the BidSplit")
	}

	merged := h.do(streamer, MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{b.ID}})[0].Payload.(LotsMerged)
	got, err = decideUnmerge(&h.state, unmerge{Merge: merged}, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	mr := got[0].(MergeReverted)
	if &mr.Sources[0] == &merged.Sources[0] || &mr.Sources[0].Lot.Bids[0] == &merged.Sources[0].Lot.Bids[0] ||
		&mr.MovedBidIDs[0] == &merged.MovedBidIDs[0] {
		t.Error("MergeReverted shares memory with the LotsMerged")
	}
}

// TestAutoExtendClampsRules covers L23: absurd rules do not overflow time.Duration.
func TestAutoExtendClampsRules(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, StartTimer{})
	from := h.state.Timer.EndsAt
	h.rules = TimerRules{InitialMs: 60_000, ExtendOnBidMs: math.MaxInt64, SkipAboveMs: math.MaxInt64}
	events := h.do(streamer, AddPendingBid{Nickname: "v", Amount: 1})
	ext := events[len(events)-1].Payload.(TimerChanged)
	if ext.Reason != TimerReasonExtend || !ext.To.EndsAt.After(from) || ext.To.EndsAt.After(h.now.Add(24*time.Hour)) {
		t.Fatalf("extension = %+v, want a deadline after %v and at most 24 h ahead", ext, from)
	}
}

// TestReplaceBelowDowngradedBidCap covers L24: above a lowered cap, a load that does not add
// bids is still allowed.
func TestReplaceBelowDowngradedBidCap(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 0)
	for range 4 {
		h.do(streamer, AddPendingBid{Nickname: "v", Amount: 2})
		h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	}
	h.do(streamer, AddCost{LotID: a.ID, Amount: 1}) // 5 bids: 4 queue entries return, 1 is discarded
	// The harness refuses states above the cap, so decide and apply directly.
	ctx := h.ctx(streamer)
	ctx.Entitlements = Entitlements{MaxBids: 3}
	load := ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "S", Amount: 0}}}
	events, err := Decide(h.state, load, ctx)
	if err != nil {
		t.Fatalf("a load that leaves 4 of 5 bids above a cap of 3: %v", err)
	}
	after, err := Apply(h.state, events[0])
	if err != nil || after.BidCount != 4 {
		t.Fatalf("after the load: BidCount = %d, err = %v; want 4", after.BidCount, err)
	}
	more := ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "T", Amount: 2 * MaxBidAmount}}}
	if _, err := Decide(h.state, more, ctx); CodeOf(err) != CodeLimit {
		t.Fatalf("a load that adds bids above the cap (5 -> 6): err = %v, want limit", err)
	}
}

func TestUndoChecksStatusFirst(t *testing.T) {
	s := New("a", "s", "games")
	s.Status = StatusEnded
	ctx := DecideContext{Now: t0, Actor: streamer}
	if _, err := DecideCommand(s, Undo{}, ctx); CodeOf(err) != CodeEnded {
		t.Errorf("undo of nothing on an ended auction: err = %v, want ended (L25)", err)
	}
	if _, err := DecideCommand(s, Undo{Seqs: make([]int64, MaxUndoTargets+1)}, ctx); CodeOf(err) != CodeEnded {
		t.Errorf("oversized undo on an ended auction: err = %v, want ended", err)
	}
}

func TestDomainNits(t *testing.T) {
	ev := Event{Seq: 0, Type: EventAuctionRenamed, Payload: AuctionRenamed{From: "a", To: "b"}}
	if _, err := Dependents([]Event{ev}, []int64{0}); CodeOf(err) != CodeInvalid {
		t.Errorf("log starting at seq 0: err = %v, want invalid", err)
	}
	h := newHarness(t)
	ctx := h.ctx(streamer)
	ctx.Now = time.Time{}
	for _, cmd := range []Command{StartTimer{}, EndAuction{}, AddLot{Name: "x"}} {
		if _, err := DecideCommand(h.state, cmd, ctx); CodeOf(err) != CodeInvalid {
			t.Errorf("%T with a zero clock: err = %v, want invalid", cmd, err)
		}
	}
	if _, err := Invert(Event{Type: EventLotRestored, Payload: LotRestored{}}); CodeOf(err) != CodeNotInvertible {
		t.Errorf("Invert(LotRestored): err = %v, want not_invertible (undo-only)", err)
	}
}
