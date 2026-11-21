package auction

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Tests of wheel.confirm, staleness and the winner facts (M2-05, m2-design §2.2, §10.1).

// spun returns a wheel harness after one spin, with the spin.
func spun(t *testing.T) (*harness, []Lot, Spin) {
	h, lots := wheelHarness(t)
	h.do(streamer, WheelSpin{})
	return h, lots, *h.state.Spin
}

func TestWheelConfirmEndsWithTheSpinWinner(t *testing.T) {
	h, _, sp := spun(t)
	h.do(streamer, StartTimer{}) // a timer started after the spin does not make it stale
	h.now = h.now.Add(2 * time.Second)
	if !SpinCurrent(h.state) {
		t.Fatal("spin is not current")
	}
	// Allowed before EndsAt: another tab may have revealed it.
	if !h.now.Before(sp.EndsAt()) {
		t.Fatal("test expects to confirm during the spin")
	}
	d, err := DecideCommand(h.state, WheelConfirm{SpinSeq: sp.Seq}, h.ctx(streamer))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Events) != 1 || d.Events[0].Type != EventAuctionEnded || !IsFinal(d.Events[0].Type) {
		t.Fatalf("events = %+v, want one final AuctionEnded", d.Events)
	}
	if !reflect.DeepEqual(d.Autosave, TableOf(h.state)) || len(d.Autosave) != 3 {
		t.Fatalf("autosave = %+v, want the final table", d.Autosave)
	}
	h.applyAll(d.Events)
	slot := sp.Slots[sp.WinnerIndex]
	lot, _ := h.state.Lot(slot.Key)
	want := Winner{LotID: lot.ID, LotName: lot.Name, Total: lot.Total, Effective: slot.Weight, Method: EndWheel,
		PoolTotal: 1000, AtOrBelow: sp.AtOrBelow, SpinSeq: sp.Seq}
	if *h.state.Winner != want || h.state.Status != StatusEnded {
		t.Fatalf("winner = %+v, want %+v", h.state.Winner, want)
	}
	if h.state.Timer.State != TimerStopped || h.state.Timer.RemainingMs != 58_000 {
		t.Fatalf("timer = %+v, want stopped with the remaining time kept", h.state.Timer)
	}
	if SpinCurrent(h.state) || h.state.Spin == nil || h.state.Spin.Seq != sp.Seq {
		t.Fatal("the confirmed spin must stay in the final state and no longer be current")
	}
	if s := SummaryOf(h.state); s.Winner != want {
		t.Fatalf("summary winner = %+v", s.Winner)
	}
	for _, cmd := range []Command{WheelSpin{}, WheelConfirm{SpinSeq: sp.Seq}} {
		if _, err := h.try(streamer, cmd); CodeOf(err) != CodeEnded {
			t.Errorf("%T after the end: err = %v, want ended", cmd, err)
		}
	}
}

// TestWheelConfirmChances: the chance facts of a known draw. Lots 100/200/700; ticket 150
// lands on B (200): chance 200/1000, lots at or below B 300/1000.
func TestWheelConfirmChances(t *testing.T) {
	h, lots := wheelHarness(t)
	src := &scripted{values: []int64{150}}
	h.random = src.draw
	h.do(streamer, WheelSpin{})
	h.do(streamer, WheelConfirm{SpinSeq: h.state.Spin.Seq})
	w := h.state.Winner
	if w.LotID != lots[1].ID || w.Effective != 200 || w.AtOrBelow != 300 || w.PoolTotal != 1000 {
		t.Fatalf("winner = %+v, want B with 200 / 300 / 1000", w)
	}
}

func TestWheelConfirmStaleness(t *testing.T) {
	cases := map[string]struct {
		change func(h *harness, lots []Lot)
		stale  bool
	}{
		"nothing":              {func(*harness, []Lot) {}, false},
		"rename":               {func(h *harness, l []Lot) { h.do(streamer, RenameLot{LotID: l[0].ID, Name: "AA"}) }, false},
		"pin":                  {func(h *harness, l []Lot) { h.do(streamer, PinLot{LotID: l[1].ID, Pinned: true}) }, false},
		"timer":                {func(h *harness, _ []Lot) { h.do(streamer, AddTime{DeltaMs: 5_000}) }, false},
		"auction renamed":      {func(h *harness, _ []Lot) { h.do(streamer, RenameAuction{Name: "Friday"}) }, false},
		"empty lot added":      {func(h *harness, _ []Lot) { h.addLot("D", 0) }, false},
		"amount changed":       {func(h *harness, l []Lot) { h.do(streamer, AddCost{LotID: l[2].ID, Amount: 1}) }, true},
		"lot added with value": {func(h *harness, _ []Lot) { h.addLot("D", 5) }, true},
		"lot deleted":          {func(h *harness, l []Lot) { h.do(streamer, DeleteLot{LotID: l[0].ID}) }, true},
		"lock":                 {func(h *harness, l []Lot) { h.do(streamer, LockLot{LotID: l[0].ID, LockedBP: ptr(2000)}) }, true},
		// Locking A at 10 % gives it exactly its current 100 (900·1000/9000): the weights the
		// spin was drawn on, so it stays current (staleness is derived from the weights).
		"lock, same weight": {func(h *harness, l []Lot) { h.do(streamer, LockLot{LotID: l[0].ID, LockedBP: ptr(1000)}) }, false},
		"set to zero":       {func(h *harness, l []Lot) { h.do(streamer, SetLotAmount{LotID: l[0].ID, Amount: 0}) }, true},
		"merge": {func(h *harness, l []Lot) {
			h.do(streamer, MergeLots{TargetLotID: l[0].ID, SourceLotIDs: []string{l[1].ID}})
		}, true},
		"newer spin": {func(h *harness, _ []Lot) {
			h.now = h.state.Spin.EndsAt()
			h.do(streamer, WheelSpin{})
		}, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h, lots, sp := spun(t)
			c.change(h, lots)
			if got := SpinCurrent(h.state); got == c.stale && name != "newer spin" {
				t.Fatalf("SpinCurrent = %v, want %v", got, !c.stale)
			}
			_, err := h.try(streamer, WheelConfirm{SpinSeq: sp.Seq})
			if c.stale && CodeOf(err) != CodeSpinStale {
				t.Fatalf("err = %v, want spin_stale", err)
			}
			if !c.stale && err != nil {
				t.Fatalf("err = %v, want the end", err)
			}
		})
	}
}

// TestWheelConfirmAfterUndoRestoringWeights: a lot change makes the spin stale; undoing it
// restores the exact weights, so the spin is current again and can be confirmed.
func TestWheelConfirmAfterUndoRestoringWeights(t *testing.T) {
	h, lots, sp := spun(t)
	cost := h.do(streamer, AddCost{LotID: lots[0].ID, Amount: 25})
	if _, err := h.try(streamer, WheelConfirm{SpinSeq: sp.Seq}); CodeOf(err) != CodeSpinStale {
		t.Fatalf("after a cost: err = %v, want spin_stale", err)
	}
	lock := h.do(streamer, LockLot{LotID: lots[1].ID, LockedBP: ptr(3000)})
	if _, err := h.undo(streamer, lock[0].Seq); err != nil {
		t.Fatal(err)
	}
	if SpinCurrent(h.state) {
		t.Fatal("current while the cost is still there")
	}
	if _, err := h.undo(streamer, cost[0].Seq); err != nil {
		t.Fatalf("undo the cost (the spin must not block it): %v", err)
	}
	if !SpinCurrent(h.state) {
		t.Fatal("not current after the weights were restored")
	}
	h.do(streamer, WheelConfirm{SpinSeq: sp.Seq})
	if h.state.Winner.Method != EndWheel {
		t.Fatalf("winner = %+v", h.state.Winner)
	}
}

func TestWheelConfirmRefusals(t *testing.T) {
	t.Run("queue not empty", func(t *testing.T) {
		h, _, sp := spun(t)
		h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
		_, err := h.try(streamer, WheelConfirm{SpinSeq: sp.Seq})
		var de *Error
		if !errors.As(err, &de) || de.Code != CodeQueueNotEmpty || de.Count != 1 {
			t.Fatalf("err = %#v, want queue_not_empty with count 1", err)
		}
		// Deleting the bid leaves the lots alone, so the spin is still current.
		h.do(streamer, DeletePendingBid{BidID: h.state.Pending[0].ID})
		h.do(streamer, WheelConfirm{SpinSeq: sp.Seq})
	})
	t.Run("no spin", func(t *testing.T) {
		h, _ := wheelHarness(t)
		if _, err := h.try(streamer, WheelConfirm{SpinSeq: 2}); CodeOf(err) != CodeSpinStale {
			t.Fatalf("err = %v, want spin_stale", err)
		}
	})
	t.Run("seq not a spin", func(t *testing.T) {
		h, _, sp := spun(t)
		for _, seq := range []int64{sp.Seq - 1, sp.Seq + 1} {
			if _, err := h.try(streamer, WheelConfirm{SpinSeq: seq}); CodeOf(err) != CodeSpinStale {
				t.Errorf("seq %d: err = %v, want spin_stale", seq, err)
			}
		}
		for _, seq := range []int64{0, -1} {
			if _, err := h.try(streamer, WheelConfirm{SpinSeq: seq}); CodeOf(err) != CodeInvalid {
				t.Errorf("seq %d: err = %v, want invalid", seq, err)
			}
		}
	})
	t.Run("permission", func(t *testing.T) {
		h, _, sp := spun(t)
		if _, err := h.try(modB, WheelConfirm{SpinSeq: sp.Seq}); CodeOf(err) != CodeForbidden {
			t.Fatalf("err = %v, want forbidden", err)
		}
	})
}

func TestDecodeWheelCommands(t *testing.T) {
	cmd, err := DecodeCommand(CmdWheelConfirm, json.RawMessage(`{"spinSeq":12}`))
	if err != nil || cmd != (WheelConfirm{SpinSeq: 12}) {
		t.Fatalf("decode confirm = %#v, %v", cmd, err)
	}
	if cmd, err := DecodeCommand(CmdWheelSpin, json.RawMessage(`{}`)); err != nil || cmd != (WheelSpin{}) {
		t.Fatalf("decode spin = %#v, %v", cmd, err)
	}
	for typ, payload := range map[string]string{
		CmdWheelSpin:    `{"ticket":1}`,
		CmdWheelConfirm: `{"spinSeq":"12"}`,
	} {
		if _, err := DecodeCommand(typ, json.RawMessage(payload)); CodeOf(err) != CodeInvalid {
			t.Errorf("%s %s: err = %v, want invalid", typ, payload, err)
		}
	}
}

// TestTopBidEndRecordsPool: from M2 on auction.end fills the pool, so history shows a chance
// for every method; an end without a winner leaves the chance unknown.
func TestTopBidEndRecordsPool(t *testing.T) {
	h, lots := wheelHarness(t)
	locked := h.addLot("Locked", 0)
	h.do(streamer, LockLot{LotID: locked.ID, LockedBP: ptr(3000)})
	h.do(streamer, AddCost{LotID: lots[2].ID, Amount: 400}) // C = 1100, the top; locked 1400·3/7 = 600
	h.do(streamer, EndAuction{WinnerLotID: &lots[2].ID})
	w := *h.state.Winner
	if w.PoolTotal != 2000 || w.AtOrBelow != 2000 || w.Effective != 1100 || w.SpinSeq != 0 {
		t.Fatalf("top-bid winner = %+v, want pool 2000 = at or below, effective 1100", w)
	}
}

// TestAuctionEndedJSONCompatibility: an M1 AuctionEnded (no pool fields) decodes and
// re-encodes without them; the new fields round-trip.
func TestAuctionEndedJSONCompatibility(t *testing.T) {
	m1 := `{"seq":9,"type":"AuctionEnded","v":1,"at":"2026-11-20T10:00:00Z","actor":{"kind":"streamer","id":"s"},` +
		`"payload":{"winner":{"lotId":"l1","lotName":"Hades","total":300,"effective":300,"method":"topBid"},` +
		`"timerFrom":{"state":"stopped","remainingMs":1000},"timerTo":{"state":"stopped","remainingMs":1000}}}`
	var e Event
	if err := json.Unmarshal([]byte(m1), &e); err != nil {
		t.Fatal(err)
	}
	w := e.Payload.(AuctionEnded).Winner
	if w != (Winner{LotID: "l1", LotName: "Hades", Total: 300, Effective: 300, Method: EndTopBid}) {
		t.Fatalf("M1 winner = %+v", w)
	}
	data, _ := json.Marshal(e)
	for _, k := range []string{"poolTotal", "atOrBelow", "spinSeq"} {
		if strings.Contains(string(data), k) {
			t.Errorf("re-encoded M1 event gained %s: %s", k, data)
		}
	}
	h, _, sp := spun(t)
	h.do(streamer, WheelConfirm{SpinSeq: sp.Seq})
	end := h.log[len(h.log)-1]
	data, _ = json.Marshal(end)
	for _, k := range []string{`"method":"wheel"`, `"poolTotal":1000`, `"atOrBelow":`, `"spinSeq":`} {
		if !strings.Contains(string(data), k) {
			t.Errorf("wheel AuctionEnded lacks %s: %s", k, data)
		}
	}
	jsonRoundTrip(t, end)
	replayEquals(t, h)
}

func TestCheckRejectsInconsistentWinners(t *testing.T) {
	h, _, sp := spun(t)
	h.do(streamer, WheelConfirm{SpinSeq: sp.Seq})
	cases := map[string]func(s *Auction){
		"other lot":      func(s *Auction) { s.Winner.LotID = "nope" },
		"effective":      func(s *Auction) { s.Winner.Effective++ },
		"pool":           func(s *Auction) { s.Winner.PoolTotal++ },
		"at or below":    func(s *Auction) { s.Winner.AtOrBelow = s.Winner.PoolTotal + 1 },
		"other spin":     func(s *Auction) { s.Winner.SpinSeq++ },
		"spin gone":      func(s *Auction) { s.Spin = nil },
		"top bid w/spin": func(s *Auction) { s.Winner.Method = EndTopBid },
		"below without":  func(s *Auction) { s.Winner.PoolTotal, s.Winner.AtOrBelow = 0, 5 },
	}
	for name, mutate := range cases {
		s := h.state.Clone()
		mutate(&s)
		if err := Check(s); err == nil {
			t.Errorf("%s: Check accepted winner %+v", name, s.Winner)
		}
	}
}
