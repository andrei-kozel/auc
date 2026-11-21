package auction

import (
	"reflect"
	"slices"
	"testing"
)

func TestSplitBid(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("Game A", 0), h.addLot("Game B", 10)
	h.do(streamer, AddPendingBid{Nickname: "viewer", Message: "30 Game A, 70 Game B", Amount: 100})
	src := h.state.Pending[0]

	ev := h.do(streamer, SplitBid{BidID: src.ID, Parts: []SplitPart{{a.ID, 30}, {b.ID, 70}}})
	p := ev[0].Payload.(BidSplit)
	if p.SourceIndex != 0 || p.Source.ID != src.ID || len(p.Parts) != 2 {
		t.Fatalf("payload = %+v", p)
	}
	for _, part := range p.Parts {
		pb := part.Bid
		if pb.ParticipantID != src.ParticipantID || pb.SplitGroupID != src.ID || pb.TextKey() != h.texts[0].BidID ||
			!pb.FromQueue || pb.Source != SourceManual || pb.PlacedBy != streamer.ID || pb.ID == src.ID {
			t.Fatalf("part = %+v", pb)
		}
	}
	if h.lotByName("Game A").Total != 30 || h.lotByName("Game B").Total != 80 || len(h.state.Pending) != 0 || h.state.BidCount != 3 {
		t.Fatalf("after split: %s pending %v count %d", lotNames(h.state), h.state.Pending, h.state.BidCount)
	}

	// Deleting a lot returns its part to the queue; splitting that part again keeps the group.
	h.do(streamer, DeleteLot{LotID: b.ID})
	part := h.state.Pending[0]
	if part.Amount != 70 || part.SplitGroupID != src.ID {
		t.Fatalf("returned part = %+v", part)
	}
	c := h.addLot("Game C", 0)
	ev = h.do(streamer, SplitBid{BidID: part.ID, Parts: []SplitPart{{a.ID, 35}, {c.ID, 35}}})
	for _, pp := range ev[0].Payload.(BidSplit).Parts {
		if pp.Bid.SplitGroupID != src.ID {
			t.Fatalf("re-split part lost the message group: %+v", pp.Bid)
		}
	}
}

func TestUndoSplitRestoresQueue(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 0)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 7})
	h.do(streamer, AddPendingBid{Nickname: "w", Amount: 100})
	h.do(streamer, AddPendingBid{Nickname: "x", Amount: 9})
	before := h.state.Clone()
	ev := h.do(streamer, SplitBid{BidID: h.state.Pending[1].ID, Parts: []SplitPart{{a.ID, 50}, {b.ID, 50}}})
	undo, err := h.undo(streamer, ev[0].Seq)
	if err != nil {
		t.Fatal(err)
	}
	if undo[0].Type != EventSplitReverted || !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Fatalf("undo split: %+v\n got %+v\nwant %+v", undo, h.state.Pending, before.Pending)
	}
}

func TestSplitRejections(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 0)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 100})
	id := h.state.Pending[0].ID
	parts := func(p ...SplitPart) []SplitPart { return p }
	many := make([]SplitPart, MaxSplitParts+1)
	for i := range many {
		many[i] = SplitPart{LotID: "x", Amount: 1}
	}
	cases := []struct {
		name string
		cmd  SplitBid
		code Code
	}{
		{"sum too small", SplitBid{id, parts(SplitPart{a.ID, 30}, SplitPart{b.ID, 60})}, CodeInvalid},
		{"sum too big", SplitBid{id, parts(SplitPart{a.ID, 30}, SplitPart{b.ID, 80})}, CodeInvalid},
		{"one part", SplitBid{id, parts(SplitPart{a.ID, 100})}, CodeInvalid},
		{"too many parts", SplitBid{id, many}, CodeInvalid},
		{"same lot twice", SplitBid{id, parts(SplitPart{a.ID, 50}, SplitPart{a.ID, 50})}, CodeInvalid},
		{"zero part", SplitBid{id, parts(SplitPart{a.ID, 100}, SplitPart{b.ID, 0})}, CodeInvalid},
		{"negative part", SplitBid{id, parts(SplitPart{a.ID, 101}, SplitPart{b.ID, -1})}, CodeInvalid},
		{"huge parts", SplitBid{id, parts(SplitPart{a.ID, 1 << 62}, SplitPart{b.ID, 1 << 62})}, CodeInvalid},
		{"unknown lot", SplitBid{id, parts(SplitPart{a.ID, 50}, SplitPart{"nope", 50})}, CodeNotFound},
		{"not pending", SplitBid{"nope", parts(SplitPart{a.ID, 50}, SplitPart{b.ID, 50})}, CodeNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := h.try(streamer, c.cmd); CodeOf(err) != c.code {
				t.Fatalf("code = %q (err %v), want %q", CodeOf(err), err, c.code)
			}
		})
	}
	h.ent = Entitlements{MaxBids: 1}
	_, err := h.try(streamer, SplitBid{id, parts(SplitPart{a.ID, 50}, SplitPart{b.ID, 50})})
	if CodeOf(err) != CodeLimit {
		t.Fatalf("split at the bid cap: err = %v, want limit", err)
	}
}

func TestMergeLots(t *testing.T) {
	h := newHarness(t)
	x := h.addLot("X", 10)
	a := h.addLot("A", 100)
	y := h.addLot("Y", 1)
	b := h.addLot("B", 200)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 50})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: b.ID})
	before := h.state.Clone()

	ev := h.do(streamer, MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{b.ID, x.ID, y.ID}})
	p := ev[0].Payload.(LotsMerged)
	if idx := []int{p.Sources[0].Index, p.Sources[1].Index, p.Sources[2].Index}; !slices.Equal(idx, []int{0, 2, 3}) {
		t.Fatalf("sources not ascending by index: %v", idx)
	}
	want := slices.Concat(bidIDs(x.Bids), bidIDs(y.Bids), bidIDs(h.lotOf(before, b.ID).Bids))
	if !slices.Equal(p.MovedBidIDs, want) {
		t.Fatalf("moved = %v, want %v", p.MovedBidIDs, want)
	}
	if len(h.state.Lots) != 1 || h.state.Lots[0].Total != 361 || len(h.state.Lots[0].Bids) != 5 || h.state.BidCount != 5 {
		t.Fatalf("after merge: %s bids %d", lotNames(h.state), len(h.state.Lots[0].Bids))
	}

	undo, err := h.undo(streamer, ev[0].Seq)
	if err != nil {
		t.Fatal(err)
	}
	if undo[0].Type != EventMergeReverted || !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Fatalf("undo merge: got %s, want %s", lotNames(h.state), lotNames(before))
	}
}

func TestMergeRejections(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 0)
	many := make([]string, MaxMergeSources+1)
	cases := []struct {
		name string
		cmd  MergeLots
		code Code
	}{
		{"no sources", MergeLots{TargetLotID: a.ID}, CodeInvalid},
		{"too many", MergeLots{TargetLotID: a.ID, SourceLotIDs: many}, CodeInvalid},
		{"self", MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{a.ID}}, CodeInvalid},
		{"duplicate", MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{b.ID, b.ID}}, CodeInvalid},
		{"unknown source", MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{"nope"}}, CodeNotFound},
		{"unknown target", MergeLots{TargetLotID: "nope", SourceLotIDs: []string{b.ID}}, CodeNotFound},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := h.try(streamer, c.cmd); CodeOf(err) != c.code {
				t.Fatalf("code = %q (err %v), want %q", CodeOf(err), err, c.code)
			}
		})
	}
}

func (h *harness) lotOf(s Auction, id string) Lot {
	h.t.Helper()
	l, ok := s.Lot(id)
	if !ok {
		h.t.Fatalf("no lot %s", id)
	}
	return l
}
