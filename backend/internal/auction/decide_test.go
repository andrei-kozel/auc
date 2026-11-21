package auction

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestAddLotNumbersAndInitialAmount(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "  Hollow Knight  "})
	events := h.do(streamer, AddLot{Name: "Silksong", Amount: 500})

	if len(events) != 2 || events[0].Type != EventLotAdded || events[1].Type != EventBidPlaced {
		t.Fatalf("events = %v, want LotAdded + BidPlaced", events)
	}
	if events[0].Seq != 3 || events[1].Seq != 4 {
		t.Errorf("seqs = %d,%d, want 3,4 (gap-free after AuctionCreated and the first lot)", events[0].Seq, events[1].Seq)
	}
	hk, silk := h.lotByName("Hollow Knight"), h.lotByName("Silksong")
	if hk.Number != 1 || silk.Number != 2 {
		t.Errorf("numbers = %d,%d, want 1,2", hk.Number, silk.Number)
	}
	if silk.Total != 500 || len(silk.Bids) != 1 || silk.Bids[0].Source != SourceManual || silk.Bids[0].PlacedBy != "streamer-1" {
		t.Errorf("initial amount not recorded as a manual bid: %+v", silk)
	}
}

func TestDecideDoesNotChangeState(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 100})
	before := h.state.Clone()
	if _, err := Decide(h.state, DeleteLot{LotID: h.state.Lots[0].ID}, h.ctx(streamer)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, h.state) {
		t.Fatal("Decide changed the state it was given")
	}
}

func TestDecideRejections(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A"})
	lot := h.state.Lots[0].ID

	cases := []struct {
		name  string
		actor Actor
		cmd   Command
		code  Code
	}{
		{"empty name", streamer, AddLot{Name: "   "}, CodeInvalid},
		{"long name", streamer, AddLot{Name: strings.Repeat("я", MaxLotNameLength+1)}, CodeInvalid},
		{"negative amount", streamer, AddLot{Name: "B", Amount: -1}, CodeInvalid},
		{"rename unknown lot", streamer, RenameLot{LotID: "nope", Name: "x"}, CodeNotFound},
		{"zero add cost", streamer, AddCost{LotID: lot, Amount: 0}, CodeInvalid},
		{"remove unknown bid", streamer, RemoveBid{LotID: lot, BidID: "nope"}, CodeNotFound},
		{"moderator without delete", modA, DeleteLot{LotID: lot}, CodeForbidden},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Decide(h.state, c.cmd, h.ctx(c.actor))
			if got := CodeOf(err); got != c.code {
				t.Fatalf("code = %q (err %v), want %q", got, err, c.code)
			}
		})
	}
}

func TestRenameToSameNameIsNoOp(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A"})
	events := h.do(streamer, RenameLot{LotID: h.state.Lots[0].ID, Name: " A "})
	if len(events) != 0 {
		t.Fatalf("got %d events, want none", len(events))
	}
}

func TestBidLimit(t *testing.T) {
	h := newHarness(t)
	h.ent = Entitlements{MaxBids: 1}
	h.do(streamer, AddLot{Name: "A"})
	lot := h.state.Lots[0].ID
	h.do(streamer, AddCost{LotID: lot, Amount: 5})
	_, err := h.try(streamer, AddCost{LotID: lot, Amount: 5})
	var de *Error
	if !errors.As(err, &de) || de.Code != CodeLimit || de.Limit != LimitBids {
		t.Fatalf("err = %#v, want limit bids", err)
	}
}

func TestDeleteLotReturnsPaidBidsToPending(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 100})
	// A paid bid, as an integration would place it (M3); built by hand here.
	lotID := h.state.Lots[0].ID
	paid := Bid{ID: "bid-paid", ParticipantID: "p-viewer", Amount: 700, Source: SourceTwitch, ExternalID: "redemption-1", CreatedAt: t0, PlacedBy: "auto"}
	h.applyAll([]Event{{Seq: h.state.Seq + 1, Type: EventBidPlaced, V: 1, At: t0, Actor: Actor{Kind: ActorIntegration}, Payload: BidPlaced{LotID: lotID, Bid: paid}}})

	h.do(streamer, DeleteLot{LotID: lotID})
	if len(h.state.Lots) != 0 {
		t.Fatal("lot not deleted")
	}
	if len(h.state.Pending) != 1 || h.state.Pending[0].ID != "bid-paid" {
		t.Fatalf("pending = %+v, want the paid bid back in the queue", h.state.Pending)
	}
	if h.state.BidCount != 1 {
		t.Errorf("BidCount = %d, want 1 (manual bid discarded, paid bid kept)", h.state.BidCount)
	}
}

func TestEndedAuctionRejectsCommands(t *testing.T) {
	s := New("a", "s", "games")
	s.Status = StatusEnded
	_, err := Decide(s, AddLot{Name: "x"}, DecideContext{Actor: streamer, NewID: func() string { return "x" }})
	if CodeOf(err) != CodeEnded {
		t.Fatalf("err = %v, want ended", err)
	}
}

func TestApplyRejectsSeqGap(t *testing.T) {
	s := New("a", "s", "games")
	_, err := Apply(s, Event{Seq: 2, Type: EventUndoApplied, Payload: UndoApplied{}})
	if CodeOf(err) != CodeConflict {
		t.Fatalf("err = %v, want conflict on a seq gap", err)
	}
	_, err = Apply(s, Event{Seq: 1, Type: EventAuctionCreated, Payload: AuctionCreated{}})
	if err != nil {
		t.Fatalf("AuctionCreated on an empty state: %v", err)
	}
	s.Seq = 1
	_, err = Apply(s, Event{Seq: 2, Type: EventAuctionCreated, Payload: AuctionCreated{}})
	if CodeOf(err) != CodeConflict {
		t.Fatalf("err = %v, want conflict on a seq gap", err)
	}
}

func TestCodeOfOtherErrors(t *testing.T) {
	if CodeOf(errors.New("io")) != "" {
		t.Fatal("CodeOf(plain error) should be empty")
	}
	if CodeOf(&DependentsError{Seqs: []int64{3}}) != CodeDependents {
		t.Fatal("CodeOf(DependentsError) should be dependents")
	}
}
