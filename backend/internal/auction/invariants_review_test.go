package auction

import "testing"

// TestApplyAndCheckDefensiveGaps covers M1 review M4.
func TestApplyAndCheckDefensiveGaps(t *testing.T) {
	t.Run("no event after the end", func(t *testing.T) {
		h := newHarness(t)
		h.do(streamer, EndAuction{})
		e := Event{Seq: h.state.Seq + 1, Type: EventAuctionRenamed, V: 1, At: h.now, Actor: streamer.recorded(),
			Payload: AuctionRenamed{From: "Test", To: "Late"}}
		if _, err := Apply(h.state, e); CodeOf(err) != CodeEnded {
			t.Fatalf("Apply after AuctionEnded: err = %v, want ended", err)
		}
	})

	t.Run("BidPlaced never takes a lot below zero", func(t *testing.T) {
		h := newHarness(t)
		lot := h.addLot("A", 10)
		neg := Bid{ID: "neg", ParticipantID: "p", Amount: -11, Source: SourceManual, CreatedAt: t0, PlacedBy: "x"}
		e := Event{Seq: h.state.Seq + 1, Type: EventBidPlaced, V: 1, At: h.now, Payload: BidPlaced{LotID: lot.ID, Bid: neg}}
		if _, err := Apply(h.state, e); CodeOf(err) != CodeConflict {
			t.Fatalf("Apply of a bid taking the lot to -1: err = %v, want conflict", err)
		}
		if _, err := decide(h.state, placeBidAt{LotID: lot.ID, Bid: neg}, h.ctx(streamer), false); CodeOf(err) != CodeConflict {
			t.Fatalf("placeBidAt taking the lot to -1: err = %v, want conflict", err)
		}
		if _, err := decide(h.state, placeBidAt{LotID: "gone", Bid: neg}, h.ctx(streamer), false); CodeOf(err) != CodeConflict {
			t.Fatalf("placeBidAt into a missing lot: err = %v, want conflict (an inverse)", err)
		}
	})

	t.Run("unmerge moves exactly the sources' bids", func(t *testing.T) {
		h := newHarness(t)
		a, b := h.addLot("A", 5), h.addLot("B", 7)
		merged := h.do(streamer, MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{b.ID}})[0].Payload.(LotsMerged)
		ghost := []MergeSource{{Lot: merged.Sources[0].Lot.clone(), Index: merged.Sources[0].Index}}
		ghost[0].Lot.Bids[0].ID = "ghost"
		bad := map[string]LotsMerged{
			"moved bid missing from the target": {TargetLotID: a.ID, Sources: ghost, MovedBidIDs: []string{"ghost"}},
			"moved ids are not the sources'":    {TargetLotID: a.ID, Sources: merged.Sources, MovedBidIDs: []string{"nope"}},
			"source bid not listed as moved":    {TargetLotID: a.ID, Sources: merged.Sources, MovedBidIDs: []string{}},
			"moved bid listed twice":            {TargetLotID: a.ID, Sources: merged.Sources, MovedBidIDs: append(merged.MovedBidIDs, merged.MovedBidIDs...)},
			"moved bid of no source": {TargetLotID: a.ID, Sources: merged.Sources,
				MovedBidIDs: append(merged.MovedBidIDs, a.Bids[0].ID)},
		}
		for name, p := range bad {
			e := Event{Seq: h.state.Seq + 1, Type: EventMergeReverted, V: 1, At: h.now, Causation: 1, Payload: MergeReverted(p)}
			if _, err := Apply(h.state, e); CodeOf(err) != CodeConflict {
				t.Errorf("%s: err = %v, want conflict", name, err)
			}
		}
	})

	t.Run("Check refuses zero bids and unknown status", func(t *testing.T) {
		s := New("a", "s", "games")
		s.Lots = []Lot{{ID: "l", Number: 1, Name: "L", Bids: []Bid{{ID: "z", Amount: 0, Source: SourceManual}}}}
		s.NextLotNumber, s.BidCount = 2, 1
		if err := Check(s); err == nil {
			t.Error("Check accepted a zero bid")
		}
		s = New("a", "s", "games")
		s.Status = "paused"
		if err := Check(s); err == nil {
			t.Error("Check accepted an unknown status")
		}
	})
}
