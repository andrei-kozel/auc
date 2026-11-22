package auction

import "testing"

// Tests the M2/M3 code review asked for (docs/reviews/m3-code-review.md, Test Gaps, track A).

// Paid bids and the auction wheel: a paid bid in the queue blocks spinning and confirming
// (queue_not_empty) without making the spin stale; one that reaches a lot (auto-add) makes
// it stale; a cancellation on Twitch that restores the weights makes it current again.
func TestWheelWithPaidBids(t *testing.T) {
	h, lots := wheelHarness(t)
	h.do(streamer, WheelSpin{})
	sp := *h.state.Spin

	h.receive(incoming("r1", 50, ""))
	if _, err := h.try(streamer, WheelConfirm{SpinSeq: sp.Seq}); CodeOf(err) != CodeQueueNotEmpty {
		t.Fatalf("confirm with a paid bid queued: err = %v, want queue_not_empty", err)
	}
	h.now = sp.EndsAt()
	if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeQueueNotEmpty {
		t.Fatalf("spin with a paid bid queued: err = %v, want queue_not_empty", err)
	}
	if !SpinCurrent(h.state) {
		t.Fatal("a queued paid bid made the spin stale")
	}
	h.do(streamer, DeletePendingBid{BidID: "r1", PaidBids: PaidRefund})
	if !SpinCurrent(h.state) {
		t.Fatal("refunding a queued paid bid made the spin stale")
	}

	h.intake = IntakeRules{AutoAdd: AutoAddWhenMatches, NameFrom: NameFromMessage}
	h.receive(incoming("r2", 30, "B")) // auto-added to B
	if RedemptionCount(h.state, "r2") != 1 || len(h.state.Pending) != 0 {
		t.Fatalf("r2 not auto-added: pending %+v", h.state.Pending)
	}
	if SpinCurrent(h.state) {
		t.Fatal("a paid bid added to a lot left the spin current")
	}
	if _, err := h.try(streamer, WheelConfirm{SpinSeq: sp.Seq}); CodeOf(err) != CodeSpinStale {
		t.Fatalf("confirm after a paid bid reached a lot: err = %v, want spin_stale", err)
	}
	h.do(twitch, CanceledOnTwitchCommand("r2"))
	if h.lotByName("B").Total != lots[1].Total || !SpinCurrent(h.state) {
		t.Fatalf("after the cancellation: B = %d, current %v; want the spun weights back", h.lotByName("B").Total, SpinCurrent(h.state))
	}
	h.do(streamer, WheelConfirm{SpinSeq: sp.Seq})
	if h.state.Status != StatusEnded || h.state.Winner == nil || h.state.Winner.SpinSeq != sp.Seq {
		t.Fatalf("after confirm: %s %+v", h.state.Status, h.state.Winner)
	}
}

// A redemption split across two lots that were then merged: both parts sit in one lot, and a
// cancellation on Twitch removes only what keeps that lot from going negative.
func TestTwitchCanceledAfterMergeLeavesWhatHoldsTheLot(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 0)
	h.receive(incoming("r1", 100, ""))
	h.do(streamer, SplitBid{BidID: "r1", Parts: []SplitPart{{LotID: a.ID, Amount: 60}, {LotID: b.ID, Amount: 40}}})
	h.do(streamer, MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{b.ID}})
	if n := len(h.lotByName("A").Bids); n != 2 || RedemptionCount(h.state, "r1") != 2 {
		t.Fatalf("after the merge: %d bids in A, %d records", n, RedemptionCount(h.state, "r1"))
	}
	h.do(streamer, SetLotAmount{LotID: a.ID, Amount: 50}) // a -50 correction holds A up

	ev := h.do(twitch, CanceledOnTwitchCommand("r1"))
	wantTypes(t, ev, EventPaidBidsRemoved)
	p := ev[0].Payload.(PaidBidsRemoved)
	if p.Outcome != PaidOutcomeTwitch || len(p.Redemptions) != 1 || len(p.Redemptions[0].Removed) != 1 {
		t.Fatalf("payload = %+v, want one part removed", p)
	}
	after := h.lotByName("A")
	if RedemptionCount(h.state, "r1") != 1 || after.Total < 0 || after.Total != 50-p.Redemptions[0].Removed[0].Bid.Amount {
		t.Fatalf("A = %d with %d records left", after.Total, RedemptionCount(h.state, "r1"))
	}
	if err := Check(h.state); err != nil {
		t.Fatal(err)
	}
	// A second cancellation removes nothing more: the rest still holds the lot up.
	if ev := h.do(twitch, CanceledOnTwitchCommand("r1")); len(ev) != 0 {
		t.Fatalf("second cancellation: %v", eventTypes(ev))
	}
}
