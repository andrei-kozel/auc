package auction

import (
	"errors"
	"math"
	"math/rand/v2"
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
		{"lot.add amount above max", streamer, AddLot{Name: "B", Amount: MaxBidAmount + 1}, CodeInvalid},
		{"add cost above max", streamer, AddCost{LotID: lot, Amount: MaxBidAmount + 1}, CodeInvalid},
		{"add cost MaxInt64", streamer, AddCost{LotID: lot, Amount: math.MaxInt64}, CodeInvalid},
		{"nil command", streamer, nil, CodeInvalid},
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

func TestDeleteLotRemovesPaidBidsOnlyWithAChoice(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 100})
	// A paid bid, as an integration would place it; built by hand here.
	lotID := h.state.Lots[0].ID
	paid := Bid{ID: "bid-paid", ParticipantID: "p-viewer", InboxID: "bid-paid", Amount: 700, Source: SourceTwitch, ExternalID: "redemption-1", CreatedAt: t0, PlacedBy: "auto"}
	h.applyAll([]Event{{Seq: h.state.Seq + 1, Type: EventBidPlaced, V: 1, At: t0, Actor: Actor{Kind: ActorIntegration}, Payload: BidPlaced{LotID: lotID, Bid: paid}}})

	_, err := h.try(streamer, DeleteLot{LotID: lotID})
	var de *Error
	if !errors.As(err, &de) || de.Code != CodePaidChoiceRequired || de.Count != 1 {
		t.Fatalf("delete without paidBids: err = %#v, want paid_choice_required with count 1", err)
	}
	h.do(streamer, DeleteLot{LotID: lotID, PaidBids: PaidAccept})
	if len(h.state.Lots) != 0 || len(h.state.Pending) != 0 || h.state.BidCount != 0 {
		t.Fatalf("after delete: lots %d pending %+v count %d; the paid bid must leave the auction", len(h.state.Lots), h.state.Pending, h.state.BidCount)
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

// --- ported from main (M0 review fixes) ------------------------------------------------------

// The fixture modA holds Change amounts; an editor holds only Edit lots (H7).
var editor = Actor{Kind: ActorModerator, ID: "mod-e", Permissions: PermEditLots}

func TestAddLotAmountNeedsChangeAmounts(t *testing.T) {
	h := newHarness(t)
	for _, amount := range []int64{10, -1} {
		_, err := h.try(editor, AddLot{Name: "B", Amount: amount})
		if CodeOf(err) != CodeForbidden {
			t.Errorf("amount %d without Change amounts: err = %v, want forbidden", amount, err)
		}
	}
	if len(h.state.Lots) != 0 || h.state.BidCount != 0 {
		t.Fatalf("a refused AddLot changed the state: %s", lotNames(h.state))
	}
	added := h.do(editor, AddLot{Name: "B"})
	if _, err := h.undo(editor, added[0].Seq); err != nil {
		t.Fatalf("editor undoing its own AddLot: %v", err)
	}
	if _, err := h.try(Actor{Kind: ActorModerator, ID: "mod-c", Permissions: PermChangeAmounts}, AddLot{Name: "C"}); CodeOf(err) != CodeForbidden {
		t.Errorf("AddLot without Edit lots: err = %v, want forbidden", err)
	}
}

func TestAddLotAcceptsMaxBidAmount(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: MaxBidAmount})
	if got := h.state.Lots[0].Total; got != MaxBidAmount {
		t.Fatalf("total = %d, want %d", got, MaxBidAmount)
	}
}

func TestRejectedCommandDrawsNoIDs(t *testing.T) {
	h := newHarness(t)
	ctx := h.ctx(streamer)
	ctx.NewID = func() string { t.Fatal("NewID called for a rejected command"); return "" }
	noParticipant := ctx
	noParticipant.ActorParticipantID = ""
	if _, err := Decide(h.state, AddLot{Name: "A", Amount: 10}, noParticipant); CodeOf(err) != CodeInvalid {
		t.Fatalf("err = %v, want invalid (no participant)", err)
	}
	ctx.Entitlements = Entitlements{MaxBids: 1}
	s := h.state.Clone()
	s.BidCount = 1 // at the limit
	if _, err := Decide(s, AddLot{Name: "A", Amount: 10}, ctx); CodeOf(err) != CodeLimit {
		t.Fatalf("err = %v, want limit", err)
	}
}

// TestInt64Overflow covers H8: a total that would pass math.MaxInt64 is refused by Apply,
// and Check no longer accepts a wrapped total.
func TestInt64Overflow(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 1})
	lot := h.state.Lots[0]
	huge := Bid{ID: "paid-huge", ParticipantID: "v", Amount: math.MaxInt64, Source: SourceTwitch, CreatedAt: t0, PlacedBy: "auto"}
	e := Event{Seq: h.state.Seq + 1, Type: EventBidPlaced, V: 1, At: t0, Actor: Actor{Kind: ActorIntegration}, Payload: BidPlaced{LotID: lot.ID, Bid: huge}}
	if _, err := Apply(h.state, e); CodeOf(err) != CodeInvalid {
		t.Fatalf("Apply of MaxInt64 + 1: err = %v, want invalid", err)
	}
	wrapped := Lot{ID: lot.ID, Number: lot.Number, Name: "A", Bids: []Bid{lot.Bids[0], huge}}
	if _, err := Apply(h.state, Event{Seq: h.state.Seq + 1, Type: EventLotAdded, V: 1, Payload: LotAdded{Lot: Lot{ID: "l2", Number: 9, Name: "B", Bids: []Bid{{ID: "x1", Amount: 1}, {ID: "x2", Amount: math.MaxInt64}}}}}); CodeOf(err) != CodeInvalid {
		t.Errorf("LotAdded with overflowing bids: err = %v, want invalid", err)
	}
	if _, err := decide(h.state, placeBidAt{LotID: lot.ID, Bid: huge}, h.ctx(streamer), false); CodeOf(err) != CodeInvalid {
		t.Errorf("placeBidAt of MaxInt64 + 1: err = %v, want invalid", err)
	}

	s := h.state.Clone()
	wrapped.Total = wrapped.Sum() // wraps to MinInt64, so Total == Sum() as before the fix
	s.Lots[0] = wrapped
	s.BidCount = 2
	if err := Check(s); err == nil {
		t.Error("Check accepted a wrapped lot total")
	}
}

func TestCheckLotTotals(t *testing.T) {
	state := func(amounts ...int64) Auction {
		s := New("a", "s", "games")
		l := Lot{ID: "l", Number: 1, Name: "A", Bids: []Bid{}}
		for i, a := range amounts {
			l.Bids = append(l.Bids, Bid{ID: string(rune('a' + i)), Amount: a, Source: SourceManual})
		}
		l.Total = l.Sum()
		s.Lots, s.NextLotNumber, s.BidCount = []Lot{l}, 2, len(amounts)
		return s
	}
	// OP-1: a negative manual adjustment bid is fine while the lot total stays >= 0.
	if err := Check(state(10, -4)); err != nil {
		t.Errorf("negative bid with a positive total: %v", err)
	}
	if err := Check(state(10, -10)); err != nil {
		t.Errorf("total of zero: %v", err)
	}
	if err := Check(state(10, -11)); err == nil {
		t.Error("Check accepted a negative lot total")
	}
}

func TestNewAndCloneAreDeepEqual(t *testing.T) {
	a := New("a", "s", "games")
	if a.Timer.State != TimerStopped || a.Lots == nil || a.Pending == nil {
		t.Fatalf("New = %+v, want a stopped timer and empty (non-nil) slices", a)
	}
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 10})
	h.do(streamer, AddLot{Name: "B"})
	h.placePaid(rand.New(rand.NewPCG(1, 1)), h.state.Lots[0].ID)
	for name, s := range map[string]Auction{"new": a, "zero value": {}, "populated": h.state} {
		if !reflect.DeepEqual(s, s.Clone()) {
			t.Errorf("%s: Clone differs from the original:\n got %+v\nwant %+v", name, s.Clone(), s)
		}
	}
}

func TestPlaceBidAtClonesTheBid(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A"})
	orig := int64(300)
	bid := Bid{ID: "b", ParticipantID: "v", Amount: 3, OriginalAmount: &orig, Source: SourceTwitch,
		Enrichment: &Enrichment{Title: "t", Links: []Link{{Kind: "steam", URL: "u"}}}}
	events, err := decide(h.state, placeBidAt{LotID: h.state.Lots[0].ID, Bid: bid}, h.ctx(streamer), false)
	if err != nil {
		t.Fatal(err)
	}
	got := events[0].Payload.(BidPlaced).Bid
	if got.OriginalAmount == bid.OriginalAmount || got.Enrichment == bid.Enrichment || &got.Enrichment.Links[0] == &bid.Enrichment.Links[0] {
		t.Fatal("placeBidAt shares pointers with the bid it was given")
	}
	if !reflect.DeepEqual(got, bid) {
		t.Fatalf("placed bid = %+v, want %+v", got, bid)
	}
}

// TestApplyRejectsDuplicateBidIDs covers M19: a bid id may appear once across all lots and
// the pending queue.
func TestApplyRejectsDuplicateBidIDs(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 10})
	h.do(streamer, AddLot{Name: "B"})
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	a, b := h.state.Lots[0], h.state.Lots[1]
	dup, queued := a.Bids[0], h.state.Pending[0]
	next := func(p Payload) Event {
		return Event{Seq: h.state.Seq + 1, Type: p.EventType(), V: 1, At: t0, Actor: Actor{Kind: ActorIntegration}, Payload: p}
	}
	cases := map[string]Event{
		"BidPlaced in another lot":          next(BidPlaced{LotID: b.ID, Bid: dup}),
		"BidPlaced of a pending bid":        next(BidPlaced{LotID: b.ID, Bid: queued}),
		"BidQueued of a placed bid":         next(BidQueued{Bid: dup}),
		"LotAdded with a used id":           next(LotAdded{Lot: Lot{ID: "l-new", Number: 9, Name: "C", Bids: []Bid{dup}}}),
		"LotAdded repeating an id":          next(LotAdded{Lot: Lot{ID: "l-new", Number: 9, Name: "C", Bids: []Bid{{ID: "z", Amount: 1}, {ID: "z", Amount: 1}}}}),
		"LotRestored with a used manual id": next(LotRestored{Lot: Lot{ID: "l-new", Number: 9, Name: "C", Bids: []Bid{dup}}}),
		"LotRestored with a paid bid not pending": next(LotRestored{Lot: Lot{ID: "l-new", Number: 9, Name: "C",
			Bids: []Bid{{ID: "gone", Amount: 5, Source: SourceTwitch}}}}),
		"LotRestored with a queue entry not pending": next(LotRestored{Lot: Lot{ID: "l-new", Number: 9, Name: "C",
			Bids: []Bid{{ID: "gone", Amount: 5, Source: SourceManual, FromQueue: true}}}}),
	}
	for name, e := range cases {
		if _, err := Apply(h.state, e); CodeOf(err) != CodeConflict {
			t.Errorf("%s: err = %v, want conflict", name, err)
		}
	}
	if _, err := decide(h.state, placeBidAt{LotID: b.ID, Bid: dup}, h.ctx(streamer), false); CodeOf(err) != CodeConflict {
		t.Errorf("placeBidAt of a bid in another lot: err = %v, want conflict", err)
	}
}

// TestLotRestoredTakesPendingBidsByMembership: a queue entry sitting in the pending queue is
// taken out of the queue, not counted as a new record; a discarded manual bid comes back.
func TestLotRestoredTakesPendingBidsByMembership(t *testing.T) {
	s := New("a", "s", "games")
	queued := Bid{ID: "q1", ParticipantID: "name:bob", Amount: 7, Source: SourceManual, FromQueue: true}
	s.Pending, s.BidCount = []Bid{queued}, 1
	e := Event{Seq: 1, Type: EventLotRestored, V: 1, Payload: LotRestored{Lot: Lot{ID: "l", Number: 1, Name: "A",
		Bids: []Bid{queued, {ID: "m1", Amount: 3, Source: SourceManual}}}}}
	out, err := Apply(s, e)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Pending) != 0 || out.BidCount != 2 || out.Lots[0].Total != 10 || out.NextLotNumber != 2 {
		t.Fatalf("pending = %v, BidCount = %d, total = %d, next = %d; want empty, 2, 10, 2",
			out.Pending, out.BidCount, out.Lots[0].Total, out.NextLotNumber)
	}
	if err := Check(out); err != nil {
		t.Fatal(err)
	}
}
