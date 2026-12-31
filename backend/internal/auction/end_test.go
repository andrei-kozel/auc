package auction

import (
	"errors"
	"reflect"
	"testing"
)

func TestEndAuctionByTopBid(t *testing.T) {
	h := newHarness(t)
	h.step = 0
	a, b := h.addLot("A", 100), h.addLot("B", 300)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID}) // A = 105
	h.do(streamer, StartTimer{})
	h.now = h.now.Add(sec(20))
	before := SummaryOf(h.state)

	if _, err := h.try(streamer, EndAuction{WinnerLotID: &a.ID}); CodeOf(err) != CodeConflict {
		t.Fatalf("ending with a lot that is not on top: err = %v, want conflict", err)
	}
	if _, err := h.try(streamer, EndAuction{WinnerLotID: ptr("nope")}); CodeOf(err) != CodeNotFound {
		t.Fatalf("unknown lot: err = %v", err)
	}
	d, err := DecideCommand(h.state, EndAuction{WinnerLotID: &b.ID}, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.Autosave, TableOf(h.state)) || len(d.Autosave) != 2 {
		t.Fatalf("autosave = %+v, want the final table", d.Autosave)
	}
	h.applyAll(d.Events)
	e := d.Events[0]
	if len(d.Events) != 1 || !IsFinal(e.Type) {
		t.Fatalf("events = %+v", d.Events)
	}
	wantWinner := Winner{LotID: b.ID, LotName: "B", Total: 300, Effective: 300, Method: EndTopBid, PoolTotal: 405, AtOrBelow: 405}
	if h.state.Status != StatusEnded || *h.state.Winner != wantWinner || !h.state.EndedAt.Equal(h.now) {
		t.Fatalf("state = %+v winner %+v", h.state, h.state.Winner)
	}
	if want := (Timer{State: TimerStopped, RemainingMs: 40_000, RunMs: 20_000}); !h.state.Timer.Equal(want) {
		t.Fatalf("timer = %+v, want %+v (stopped, remaining kept)", h.state.Timer, want)
	}

	after := SummaryOf(h.state)
	if before.Equal(after) || !after.Ended() {
		t.Fatal("summary did not change at the end")
	}
	wantStats := Stats{LotCount: 2, BidCount: 3, Total: 405, FinalSeq: h.state.Seq}
	if after.Stats != wantStats || after.Winner != wantWinner {
		t.Fatalf("summary = %+v, want stats %+v", after, wantStats)
	}

	// Ended: every command is refused, undo too; a late timer fire is silently ignored.
	for _, cmd := range []Command{AddLot{Name: "x"}, StartTimer{}, EndAuction{}, Undo{Seqs: []int64{e.Seq - 1}}} {
		if _, err := h.try(streamer, cmd); CodeOf(err) != CodeEnded {
			t.Errorf("%T after end: err = %v, want ended", cmd, err)
		}
	}
	if ev, err := h.try(system, ExpireTimerCommand()); err != nil || len(ev) != 0 {
		t.Errorf("expire after end = %v, %v; want nothing", ev, err)
	}
	if _, err := DecideUndo(h.state, h.log, []int64{e.Seq}, h.ctx(streamer)); CodeOf(err) != CodeEnded {
		t.Errorf("DecideUndo after end: err = %v", err)
	}
}

func TestEndAuctionTiesAndNoWinner(t *testing.T) {
	h := newHarness(t)
	if _, err := h.try(streamer, EndAuction{WinnerLotID: ptr("x")}); CodeOf(err) != CodeNotFound {
		t.Fatalf("no lots: err = %v", err)
	}
	a := h.addLot("A", 0)
	if _, err := h.try(streamer, EndAuction{WinnerLotID: &a.ID}); CodeOf(err) != CodeConflict {
		t.Fatalf("all zero: err = %v, want conflict (max must be > 0)", err)
	}
	b := h.addLot("B", 50)
	h.do(streamer, AddCost{LotID: a.ID, Amount: 50})
	// A tie: either tied lot may be picked.
	for _, id := range []string{a.ID, b.ID} {
		if _, err := Decide(h.state, EndAuction{WinnerLotID: &id}, h.ctx(streamer)); err != nil {
			t.Fatalf("tied lot %s: %v", id, err)
		}
	}
	ev := h.do(streamer, EndAuction{})
	if w := ev[0].Payload.(AuctionEnded).Winner; w != (Winner{Method: EndNone}) {
		t.Fatalf("winner = %+v, want method none", w)
	}
	if h.state.Timer.State != TimerStopped || h.state.Timer.RemainingMs != 60_000 {
		t.Fatalf("stopped timer changed at end: %+v", h.state.Timer)
	}
	back := jsonRoundTrip(t, ev[0])
	if !reflect.DeepEqual(back.Touches(), []EntityRef{auctionRef, timerRef}) {
		t.Fatalf("touches = %v", back.Touches())
	}
}

func TestEndByLockedLotUsesEffective(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 1)
	h.addLot("B", 300)
	h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(6000)}) // A effective 450
	ev := h.do(streamer, EndAuction{WinnerLotID: &a.ID})
	if w := ev[0].Payload.(AuctionEnded).Winner; w.Total != 1 || w.Effective != 450 {
		t.Fatalf("winner = %+v", w)
	}
}

func TestSummaryAndTable(t *testing.T) {
	h := newHarness(t)
	s := SummaryOf(h.state)
	want := Summary{ID: "auc-1", StreamerID: "streamer-1", Name: "Test", Type: "games", Status: StatusLive, CreatedAt: t0}
	if !s.Equal(want) || s.Ended() {
		t.Fatalf("summary = %+v", s)
	}
	a := h.addLot("A", 120)
	h.do(streamer, PinLot{LotID: a.ID, Pinned: true})
	h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(2500)})
	h.addLot("B", 0)
	if !SummaryOf(h.state).Equal(s) {
		t.Fatal("lot changes must not change the summary of a live auction")
	}
	table := TableOf(h.state)
	wantTable := []SavedLot{{Name: "A", Amount: 120, Type: "games", Pinned: true, LockedBP: ptr(2500)}, {Name: "B", Type: "games"}}
	if !reflect.DeepEqual(table, wantTable) {
		t.Fatalf("table = %+v", table)
	}
	*table[0].LockedBP = 1
	if *h.state.Lots[0].LockedBP != 2500 {
		t.Fatal("TableOf aliases the state")
	}
	if TableOf(Auction{}) == nil {
		t.Fatal("TableOf of no lots must be non-nil (it means: overwrite the autosave)")
	}
}

// TestEndRequiresEmptyQueue: an auction cannot end while bids are pending (product rule
// 2026-11-21: nothing carries over to the next auction), with or without a winner.
func TestEndRequiresEmptyQueue(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 100)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
	h.do(streamer, AddPendingBid{Nickname: "w", Amount: 7})
	for _, cmd := range []EndAuction{{WinnerLotID: &a.ID}, {}} {
		before := h.state.Clone()
		d, err := DecideCommand(h.state, cmd, h.ctx(streamer))
		var de *Error
		if !errors.As(err, &de) || de.Code != CodeQueueNotEmpty || de.Count != 2 || len(d.Events) != 0 || d.Autosave != nil {
			t.Fatalf("%+v with 2 pending: err = %#v, decision %+v", cmd, err, d)
		}
		if !reflect.DeepEqual(before, h.state) {
			t.Fatal("refusal changed the state")
		}
	}
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	if _, err := h.try(streamer, EndAuction{}); CodeOf(err) != CodeQueueNotEmpty || err.(*Error).Count != 1 {
		t.Fatalf("1 pending: err = %v", err)
	}
	h.do(streamer, DeletePendingBid{BidID: h.state.Pending[0].ID})
	h.do(streamer, EndAuction{WinnerLotID: &a.ID})
	if h.state.Status != StatusEnded {
		t.Fatal("not ended with an empty queue")
	}
	s := h.state.Clone()
	s.Pending = []Bid{{ID: "x", Amount: 1, Source: SourceTwitch}}
	s.BidCount++
	if err := Check(s); err == nil {
		t.Fatal("Check accepted an ended auction with pending bids")
	}
}

// A split bid counts once in the stored figures, as in the dashboard (PD5-11); the state's own
// BidCount counts records, for the limit.
func TestEndCountsASplitBidOnce(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("Game A", 0), h.addLot("Game B", 10)
	h.do(streamer, AddPendingBid{Nickname: "v", Amount: 100})
	h.do(streamer, SplitBid{BidID: h.state.Pending[0].ID, Parts: []SplitPart{{a.ID, 30}, {b.ID, 70}}})
	h.do(streamer, EndAuction{WinnerLotID: &b.ID})
	if got := SummaryOf(h.state).Stats.BidCount; got != 2 || h.state.BidCount != 3 {
		t.Fatalf("summary counts %d bids of %d records, want 2 of 3", got, h.state.BidCount)
	}
}
