package auction

import (
	"errors"
	"reflect"
	"testing"
)

func wantLimit(t *testing.T, h *harness, cmd Command, limit string) {
	t.Helper()
	before := h.state.Clone()
	_, err := h.try(streamer, cmd)
	var de *Error
	if !errors.As(err, &de) || de.Code != CodeLimit || de.Limit != limit {
		t.Fatalf("%T: err = %#v, want limit %q", cmd, err, limit)
	}
	if !reflect.DeepEqual(before, h.state) {
		t.Fatalf("%T: partially applied at the limit", cmd)
	}
}

func TestBidCapCountsEveryRecord(t *testing.T) {
	h := newHarness(t)
	h.ent = Entitlements{MaxBids: 4}
	a, b := h.addLot("A", 1), h.addLot("B", 0)               // 1 bid
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 10}) // 2: pending bids count
	h.do(streamer, AddPendingBid{Nickname: "w", Amount: 10}) // 3
	h.do(streamer, AddCost{LotID: b.ID, Amount: 1})          // 4
	if h.state.BidCount != 4 {
		t.Fatalf("BidCount = %d", h.state.BidCount)
	}
	pending := h.state.Pending[0].ID
	for _, cmd := range []Command{
		AddLot{Name: "C", Amount: 5}, // the lot would fit, the bid does not: nothing is applied
		AddCost{LotID: a.ID, Amount: 1},
		SetLotAmount{LotID: a.ID, Amount: 50},
		AddPendingBid{Nickname: "x", Amount: 1},
		SplitBid{BidID: pending, Parts: []SplitPart{{a.ID, 5}, {b.ID, 5}}},
		ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "D", Amount: 1}}},
	} {
		wantLimit(t, h, cmd, LimitBids)
	}
	// Moving bids does not create records, so it works at the cap.
	h.do(streamer, PlacePendingBid{BidID: pending, LotID: a.ID})
	h.do(streamer, AddLot{Name: "E"})
	// A load that discards manual bids frees room: 2 pending/paid + 1 new = 3 ≤ 4.
	h.do(streamer, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "F", Amount: 9}}})
	if h.state.BidCount != 3 {
		t.Fatalf("BidCount after load = %d", h.state.BidCount)
	}
}

func TestLotCap(t *testing.T) {
	h := newHarness(t)
	h.ent = Entitlements{MaxLots: 2}
	a := h.addLot("A", 0)
	h.addLot("B", 0)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 1})
	wantLimit(t, h, AddLot{Name: "C"}, LimitLots)
	wantLimit(t, h, CreateLotFromBid{BidID: h.state.Pending[0].ID, Name: "C"}, LimitLots)

	// Undo of a delete after the table filled up again is refused with the lot limit.
	del := h.do(streamer, DeleteLot{LotID: a.ID})
	h.addLot("C", 0)
	if _, err := h.undo(streamer, del[0].Seq); CodeOf(err) != CodeLimit {
		t.Fatalf("restore over the lot cap: err = %v", err)
	}
}

func TestDefaultLimits(t *testing.T) {
	var e Entitlements
	if e.maxBids() != DefaultMaxBids || e.maxLots() != DefaultMaxLots {
		t.Fatalf("defaults = %d bids, %d lots", e.maxBids(), e.maxLots())
	}
	if (Entitlements{MaxBids: 20, MaxLots: 10}).maxLots() != 10 {
		t.Fatal("configured lot cap ignored")
	}
	// total × 9999 must fit in int64 at the caps (m1-design §2.1).
	if maxTotal := int64(DefaultMaxBids) * MaxBidAmount; maxTotal > (1<<63-1)/(2*(MaxBP-1)) {
		t.Fatalf("caps overflow Effective: %d", maxTotal)
	}
}
