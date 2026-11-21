package auction

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Tests of the auction wheel's spin (M2-01, m2-design §2.2, §10.1 item 5).

// wheelHarness is an auction with lots 100/200/700 and a stopped timer; the clock does not
// move on its own, so tests control it around spin deadlines.
func wheelHarness(t *testing.T) (*harness, []Lot) {
	h := newHarness(t)
	h.step = 0
	lots := []Lot{h.addLot("A", 100), h.addLot("B", 200), h.addLot("C", 700)}
	return h, lots
}

func TestWheelSpinRecordsTheDrawAndChangesNothingElse(t *testing.T) {
	h, lots := wheelHarness(t)
	before := h.state.Clone()
	ev := h.do(streamer, WheelSpin{})
	if len(ev) != 1 || ev[0].Type != EventWheelSpun || IsFinal(ev[0].Type) {
		t.Fatalf("events = %+v, want one non-final WheelSpun", ev)
	}
	if got := ev[0].Touches(); !slices.Equal(got, []EntityRef{wheelRef}) || got[0].String() != "wheel:" {
		t.Fatalf("touches = %v, want [wheel:]", got)
	}
	p := ev[0].Payload.(WheelSpun)
	if p.Spin.Seq != 0 {
		t.Errorf("payload spin seq = %d, want 0 (Apply sets it)", p.Spin.Seq)
	}
	sp := h.state.Spin
	wantSlots := []WheelSlot{{Key: lots[0].ID, Weight: 100}, {Key: lots[1].ID, Weight: 200}, {Key: lots[2].ID, Weight: 700}}
	switch {
	case sp == nil || sp.Seq != ev[0].Seq:
		t.Fatalf("state spin = %+v, want seq %d", sp, ev[0].Seq)
	case !slices.Equal(sp.Slots, wantSlots) || sp.Total != 1000:
		t.Fatalf("slots = %+v total %d, want %+v / 1000", sp.Slots, sp.Total, wantSlots)
	case sp.ID == "" || sp.Dividing != 1 || sp.DurationMs != DefaultSpinMs:
		t.Fatalf("spin = %+v, want an id, dividing 1 and the default duration", sp)
	case !sp.StartAt.Equal(h.now.Add(SpinLeadMs*time.Millisecond)) || sp.StartAt.Location() != time.UTC:
		t.Fatalf("startAt = %v, want now + %d ms in UTC", sp.StartAt, SpinLeadMs)
	case sp.PrevTotal != 0 || sp.PrevStopPos != 0:
		t.Fatalf("first spin has a previous rest position: %+v", sp)
	}
	if w, err := PickWinner([]int64{100, 200, 700}, uint64(sp.Ticket)); err != nil || w != sp.WinnerIndex {
		t.Fatalf("winner index %d, PickWinner says %d (%v)", sp.WinnerIndex, w, err)
	}
	// W2: lots, bids, queue and timer are untouched.
	after := h.state.Clone()
	after.Spin, after.Seq, before.Seq = nil, 0, 0
	if !reflect.DeepEqual(before, after) {
		t.Fatal("wheel.spin changed more than the spin")
	}
	// Not undoable; refusing leaves the state alone.
	snap := h.state.Clone()
	if _, err := h.undo(streamer, ev[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of WheelSpun: err = %v, want not_invertible", err)
	}
	if !reflect.DeepEqual(snap, h.state) {
		t.Fatal("refused undo changed the state")
	}
}

func TestWheelSpinRefusals(t *testing.T) {
	t.Run("permission", func(t *testing.T) {
		h, _ := wheelHarness(t)
		if _, err := h.try(modA, WheelSpin{}); CodeOf(err) != CodeForbidden {
			t.Fatalf("moderator without Pick winner: err = %v, want forbidden", err)
		}
		pick := Actor{Kind: ActorModerator, ID: "mod-p", Permissions: PermPickWinner}
		h.do(pick, WheelSpin{})
	})
	t.Run("timer running", func(t *testing.T) {
		h, _ := wheelHarness(t)
		h.do(streamer, StartTimer{})
		if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeTimerRunning {
			t.Fatalf("running timer: err = %v, want timer_running", err)
		}
		// A running timer at its deadline has ended, even before TimerEnded is applied.
		h.now = h.state.Timer.EndsAt
		h.do(streamer, WheelSpin{})
		if h.state.Timer.State != TimerRunning {
			t.Fatal("spin changed the timer")
		}
	})
	t.Run("timer paused", func(t *testing.T) {
		h, _ := wheelHarness(t)
		h.do(streamer, StartTimer{})
		h.do(streamer, PauseTimer{})
		h.do(streamer, WheelSpin{})
	})
	t.Run("queue not empty", func(t *testing.T) {
		h, _ := wheelHarness(t)
		h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
		h.do(streamer, AddPendingBid{Nickname: "w", Amount: 7})
		_, err := h.try(streamer, WheelSpin{})
		var de *Error
		if !errors.As(err, &de) || de.Code != CodeQueueNotEmpty || de.Count != 2 {
			t.Fatalf("pending bids: err = %#v, want queue_not_empty with count 2", err)
		}
	})
	t.Run("timer is checked before the queue", func(t *testing.T) {
		h, _ := wheelHarness(t)
		h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
		h.do(streamer, StartTimer{})
		if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeTimerRunning {
			t.Fatalf("err = %v, want timer_running", err)
		}
	})
	t.Run("spin in progress", func(t *testing.T) {
		h, _ := wheelHarness(t)
		h.do(streamer, WheelSpin{})
		first := *h.state.Spin
		h.now = first.EndsAt().Add(-time.Millisecond)
		if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeSpinInProgress {
			t.Fatalf("1 ms before EndsAt: err = %v, want spin_in_progress", err)
		}
		h.now = first.EndsAt()
		h.do(streamer, WheelSpin{})
		if h.state.Spin.PrevTotal != first.Total || h.state.Spin.PrevStopPos != first.StopPos() {
			t.Fatalf("re-spin previous rest = %d of %d, want %d of %d",
				h.state.Spin.PrevStopPos, h.state.Spin.PrevTotal, first.StopPos(), first.Total)
		}
	})
	t.Run("wheel empty", func(t *testing.T) {
		h := newHarness(t)
		if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeWheelEmpty {
			t.Fatalf("no lots: err = %v, want wheel_empty", err)
		}
		a := h.addLot("A", 0)
		if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeWheelEmpty {
			t.Fatalf("all lots at 0: err = %v, want wheel_empty", err)
		}
		h.do(streamer, AddCost{LotID: a.ID, Amount: 10})
		h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(2000)}) // the only lot, locked: U = 0
		if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeWheelEmpty {
			t.Fatalf("only a locked lot: err = %v, want wheel_empty", err)
		}
	})
	t.Run("ended", func(t *testing.T) {
		h, _ := wheelHarness(t)
		h.do(streamer, EndAuction{})
		if _, err := h.try(streamer, WheelSpin{}); CodeOf(err) != CodeEnded {
			t.Fatalf("ended: err = %v, want ended", err)
		}
	})
	t.Run("no random source", func(t *testing.T) {
		h, _ := wheelHarness(t)
		h.random = nil
		if _, err := h.try(streamer, WheelSpin{}); err == nil || CodeOf(err) != "" {
			t.Fatalf("err = %v, want an internal (non-domain) error", err)
		}
	})
}

func TestAuctionSlotsUseEffectiveAmountsInTableOrder(t *testing.T) {
	h := newHarness(t)
	a, zero, b := h.addLot("A", 100), h.addLot("Zero", 0), h.addLot("B", 300)
	locked := h.addLot("Locked", 0)
	h.do(streamer, LockLot{LotID: locked.ID, LockedBP: ptr(5000)})
	h.do(streamer, SetLotAmount{LotID: zero.ID, Amount: 0})
	want := []WheelSlot{{Key: a.ID, Weight: 100}, {Key: b.ID, Weight: 300}, {Key: locked.ID, Weight: 400}}
	if got := AuctionSlots(h.state); !slices.Equal(got, want) {
		t.Fatalf("AuctionSlots = %+v, want %+v (no zero lot, the lock at 50 %%)", got, want)
	}
	if got := AuctionSlots(New("x", "s", "games")); got == nil || len(got) != 0 {
		t.Fatalf("no lots: %#v, want an empty, non-nil slice", got)
	}
}

// TestWheelSpinNeverBlocksUndo: a spin touches only the wheel, so undoing an earlier lot
// change needs no dependents and leaves the spin in place.
func TestWheelSpinNeverBlocksUndo(t *testing.T) {
	h, lots := wheelHarness(t)
	cost := h.do(streamer, AddCost{LotID: lots[0].ID, Amount: 50})
	spun := h.do(streamer, WheelSpin{})
	if deps, err := Dependents(h.log, []int64{cost[0].Seq}); err != nil || len(deps) != 0 {
		t.Fatalf("dependents of the cost = %v, %v; want none", deps, err)
	}
	spin := *h.state.Spin
	if _, err := h.undo(streamer, cost[0].Seq); err != nil {
		t.Fatalf("undo a lot change made before the spin: %v", err)
	}
	if h.state.Spin == nil || !reflect.DeepEqual(*h.state.Spin, spin) {
		t.Fatal("undo changed the spin")
	}
	if _, err := h.undo(streamer, spun[0].Seq, cost[0].Seq); CodeOf(err) == "" {
		t.Fatal("undo of a group holding a spin was accepted")
	}
}

// TestWheelSpinReplayIsDeterministic: the draw comes only from the injected source and is
// recorded, so replaying the JSON log reproduces the spins, and the same seed draws the same
// spins again.
func TestWheelSpinReplayIsDeterministic(t *testing.T) {
	run := func() *harness {
		h, _ := wheelHarness(t)
		h.random = seededRandom(77)
		h.wheel = WheelRules{MinMs: 2_000, MaxMs: 9_000}
		for range 20 {
			h.do(streamer, WheelSpin{})
			h.now = h.state.Spin.EndsAt()
		}
		return h
	}
	a, b := run(), run()
	replayEquals(t, a)
	tickets := func(h *harness) (out []int64) {
		for _, e := range h.log {
			if p, ok := e.Payload.(WheelSpun); ok {
				out = append(out, p.Spin.Ticket, p.Spin.DurationMs)
			}
		}
		return out
	}
	if ta, tb := tickets(a), tickets(b); !slices.Equal(ta, tb) || len(ta) != 40 {
		t.Fatalf("same seed drew different spins:\n%v\n%v", ta, tb)
	}
}

func TestWheelSpunJSONRoundTrip(t *testing.T) {
	h, _ := wheelHarness(t)
	h.wheel = WheelRules{MinMs: 3_000, MaxMs: 7_000, Dividing: 4}
	h.do(streamer, WheelSpin{})
	h.now = h.state.Spin.EndsAt()
	h.do(streamer, WheelSpin{}) // with a previous rest position
	for _, e := range h.log[len(h.log)-2:] {
		data, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{`"spin":{`, `"slots":[`, `"ticket":`, `"winnerIndex":`, `"atOrBelow":`,
			`"dividing":4`, `"prevStopPos":`, `"prevTotal":`, `"startAt":"`, `"durationMs":`} {
			if !strings.Contains(string(data), key) {
				t.Errorf("WheelSpun JSON lacks %s: %s", key, data)
			}
		}
		if strings.Contains(string(data), `"seq":`+"0") || strings.Contains(string(data), `"name"`) {
			t.Errorf("payload carries a zero seq or a slot name: %s", data)
		}
		jsonRoundTrip(t, e)
	}
	data, err := json.Marshal(h.state)
	if err != nil {
		t.Fatal(err)
	}
	var back Auction
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, h.state) || back.Spin.Seq != h.state.Seq {
		t.Fatalf("snapshot with a spin does not round-trip:\n%s", data)
	}
	// An auction that never spun has no "spin" key (omitempty), as before M2.
	if data, _ := json.Marshal(New("a", "s", "games")); strings.Contains(string(data), "spin") {
		t.Fatalf("unspun snapshot mentions spin: %s", data)
	}
}

// --- DrawSpin --------------------------------------------------------------------------

// scripted is a random source that returns the given values in order and counts calls.
type scripted struct {
	values []int64
	calls  []int64 // the n of each call
	err    error
}

func (s *scripted) draw(n int64) (int64, error) {
	s.calls = append(s.calls, n)
	if s.err != nil {
		return 0, s.err
	}
	if len(s.values) == 0 {
		return 0, nil
	}
	v := s.values[0]
	s.values = s.values[1:]
	return v, nil
}

func counterID() (func() string, *int) {
	n := 0
	return func() string { n++; return "spin-" + string(rune('0'+n)) }, &n
}

func TestDrawSpin(t *testing.T) {
	slots := []WheelSlot{{Key: "a", Weight: 3}, {Key: "b", Weight: 5}, {Key: "c", Weight: 2}}
	now := time.Date(2026, 11, 21, 12, 0, 0, 123_456_789, time.FixedZone("x", 3600))

	src := &scripted{values: []int64{7, 4}}
	newID, ids := counterID()
	sp, err := DrawSpin(slots, nil, WheelRules{MinMs: 2_000, MaxMs: 5_000, Dividing: 3}, now, src.draw, newID)
	if err != nil {
		t.Fatal(err)
	}
	want := Spin{
		ID: "spin-1", Slots: slots, Total: 10, Ticket: 7, WinnerIndex: 1, AtOrBelow: 10, Dividing: 3,
		StartAt:    time.Date(2026, 11, 21, 11, 0, 0, 623_000_000, time.UTC), // ms precision, UTC, + lead
		DurationMs: 2_004,
	}
	if !reflect.DeepEqual(sp, want) {
		t.Fatalf("spin = %+v\nwant %+v", sp, want)
	}
	if !slices.Equal(src.calls, []int64{10, 3_001}) || *ids != 1 {
		t.Fatalf("random calls %v, ids %d; want ticket over 10, duration over 3001, one id", src.calls, *ids)
	}
	if &sp.Slots[0] == &slots[0] {
		t.Fatal("spin shares the caller's slot slice")
	}
	if !sp.EndsAt().Equal(want.StartAt.Add(2_004 * time.Millisecond)) {
		t.Fatalf("EndsAt = %v", sp.EndsAt())
	}

	// AtOrBelow counts every slot whose weight is ≤ the winner's, wherever it is.
	src = &scripted{values: []int64{0}}
	sp, _ = DrawSpin(slots, nil, WheelRules{MinMs: 1_000, MaxMs: 1_000}, now, src.draw, newID)
	if sp.WinnerIndex != 0 || sp.AtOrBelow != 5 || sp.DurationMs != 1_000 || len(src.calls) != 1 {
		t.Fatalf("fixed duration spin = %+v (calls %v); want winner 0, atOrBelow 3+2, no duration draw", sp, src.calls)
	}
}

func TestDrawSpinRules(t *testing.T) {
	slots := []WheelSlot{{Weight: 1}}
	cases := []struct {
		rules        WheelRules
		minMs, maxMs int64
		dividing     int
	}{
		{WheelRules{}, DefaultSpinMs, DefaultSpinMs, 1},
		{WheelRules{MinMs: 5_000, MaxMs: 5_000, Dividing: 8}, 5_000, 5_000, 8},
		{WheelRules{MinMs: 10, MaxMs: 90_000, Dividing: 99}, MinSpinMs, MaxSpinMs, MaxDividing},
		{WheelRules{MinMs: 9_000, MaxMs: 3_000, Dividing: -1}, 9_000, 9_000, 1},
	}
	for _, c := range cases {
		for _, pick := range []string{"low", "high"} {
			src := &scripted{}
			src.values = []int64{0, 0}
			if pick == "high" {
				src.values[1] = c.maxMs - c.minMs
			}
			sp, err := DrawSpin(slots, nil, c.rules, t0, src.draw, func() string { return "x" })
			if err != nil {
				t.Fatal(err)
			}
			want := c.minMs
			if pick == "high" {
				want = c.maxMs
			}
			if sp.DurationMs != want || sp.Dividing != c.dividing {
				t.Errorf("rules %+v (%s): duration %d dividing %d; want %d, %d", c.rules, pick, sp.DurationMs, sp.Dividing, want, c.dividing)
			}
		}
	}
}

func TestDrawSpinErrorsDrawNothing(t *testing.T) {
	cases := map[string]struct {
		slots []WheelSlot
		code  Code
	}{
		"no slots":      {nil, CodeWheelEmpty},
		"zero weight":   {[]WheelSlot{{Weight: 5}, {Weight: 0}}, CodeInvalid},
		"negative":      {[]WheelSlot{{Weight: -1}}, CodeInvalid},
		"over the cap":  {[]WheelSlot{{Weight: MaxWheelTotal}, {Weight: 1}}, CodeInvalid},
		"one too large": {[]WheelSlot{{Weight: MaxWheelTotal + 1}}, CodeInvalid},
	}
	for name, c := range cases {
		src := &scripted{}
		newID, ids := counterID()
		if _, err := DrawSpin(c.slots, nil, WheelRules{}, t0, src.draw, newID); CodeOf(err) != c.code {
			t.Errorf("%s: err = %v, want %s", name, err, c.code)
		}
		if len(src.calls) != 0 || *ids != 0 {
			t.Errorf("%s: drew %v and %d ids before refusing", name, src.calls, *ids)
		}
	}
	// The cap itself is allowed.
	src := &scripted{values: []int64{MaxWheelTotal - 1}}
	if sp, err := DrawSpin([]WheelSlot{{Weight: MaxWheelTotal - 1}, {Weight: 1}}, nil, WheelRules{}, t0, src.draw, func() string { return "x" }); err != nil || sp.WinnerIndex != 1 {
		t.Fatalf("total at the cap: %+v, %v", sp, err)
	}

	// A failing source fails the spin with its own error and no id is drawn.
	boom := errors.New("entropy gone")
	for _, rules := range []WheelRules{{}, {MinMs: 1_000, MaxMs: 2_000}} {
		src := &scripted{err: boom}
		newID, ids := counterID()
		if _, err := DrawSpin([]WheelSlot{{Weight: 1}}, nil, rules, t0, src.draw, newID); !errors.Is(err, boom) || *ids != 0 {
			t.Errorf("failing source: err = %v, ids %d", err, *ids)
		}
	}
	// A source that answers outside [0, n) is refused, for the ticket and for the duration.
	for _, values := range [][]int64{{10}, {-1}, {0, 1_001}} {
		src := &scripted{values: values}
		_, err := DrawSpin([]WheelSlot{{Weight: 10}}, nil, WheelRules{MinMs: 1_000, MaxMs: 2_000}, t0, src.draw, func() string { return "x" })
		if err == nil || CodeOf(err) != "" {
			t.Errorf("source answering %v: err = %v, want an internal error", values, err)
		}
	}
	if _, err := DrawSpin([]WheelSlot{{Weight: 1}}, nil, WheelRules{}, t0, nil, func() string { return "x" }); err == nil {
		t.Error("nil random accepted")
	}
}

func TestCheckRejectsInconsistentSpins(t *testing.T) {
	h, _ := wheelHarness(t)
	h.do(streamer, WheelSpin{})
	if err := Check(h.state); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Spin){
		"no id":            func(s *Spin) { s.ID = "" },
		"no slots":         func(s *Spin) { s.Slots = nil },
		"zero weight":      func(s *Spin) { s.Slots[0].Weight = 0 },
		"total":            func(s *Spin) { s.Total++ },
		"ticket negative":  func(s *Spin) { s.Ticket = -1 },
		"ticket too large": func(s *Spin) { s.Ticket = s.Total },
		"winner":           func(s *Spin) { s.WinnerIndex = (s.WinnerIndex + 1) % len(s.Slots) },
		"atOrBelow":        func(s *Spin) { s.AtOrBelow++ },
		"dividing 0":       func(s *Spin) { s.Dividing = 0 },
		"dividing 9":       func(s *Spin) { s.Dividing = MaxDividing + 1 },
		"too short":        func(s *Spin) { s.DurationMs = MinSpinMs - 1 },
		"too long":         func(s *Spin) { s.DurationMs = MaxSpinMs + 1 },
		"prev without":     func(s *Spin) { s.PrevStopPos = 3 },
		"prev past total":  func(s *Spin) { s.PrevTotal, s.PrevStopPos = 10, 10 },
		"prev negative":    func(s *Spin) { s.PrevTotal, s.PrevStopPos = 10, -1 },
		"no start":         func(s *Spin) { s.StartAt = time.Time{} },
		"seq zero":         func(s *Spin) { s.Seq = 0 },
		"seq in future":    func(s *Spin) { s.Seq = 1 << 40 },
	}
	for name, mutate := range cases {
		s := h.state.Clone()
		mutate(s.Spin)
		if err := Check(s); err == nil {
			t.Errorf("%s: Check accepted %+v", name, s.Spin)
		}
	}
}

// --- own wheel list (M2-04) ------------------------------------------------------------------

func TestValidateWheelItems(t *testing.T) {
	got, err := ValidateWheelItems([]WheelItem{{Name: "  Alice ", Amount: 5}, {Name: "Bob", Amount: 1}, {Name: "Кэрол", Amount: MaxBidAmount}})
	want := []WheelItem{{Name: "Alice", Amount: 5}, {Name: "Bob", Amount: 1}, {Name: "Кэрол", Amount: MaxBidAmount}}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ValidateWheelItems = %+v, %v; want %+v", got, err, want)
	}
	if got, err := ValidateWheelItems(nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("empty list = %#v, %v; want an empty, non-nil list", got, err)
	}
	full := make([]WheelItem, MaxWheelItems)
	for i := range full {
		full[i] = WheelItem{Name: "x", Amount: MaxBidAmount}
	}
	if _, err := ValidateWheelItems(full); err != nil {
		t.Fatalf("%d items at the maximum amount: %v", MaxWheelItems, err)
	}
	bad := map[string]WheelItem{
		"empty name":     {Name: "  ", Amount: 1},
		"invisible name": {Name: "​", Amount: 1},
		"control":        {Name: "a\nb", Amount: 1},
		"bidi":           {Name: "a‮b", Amount: 1},
		"NUL":            {Name: "a\x00", Amount: 1},
		"bad UTF-8":      {Name: "\xff", Amount: 1},
		"long name":      {Name: strings.Repeat("я", MaxLotNameLength+1), Amount: 1},
		"zero":           {Name: "a", Amount: 0},
		"negative":       {Name: "a", Amount: -5},
		"too large":      {Name: "a", Amount: MaxBidAmount + 1},
	}
	for name, it := range bad {
		_, err := ValidateWheelItems([]WheelItem{{Name: "ok", Amount: 1}, it})
		if CodeOf(err) != CodeInvalid || !strings.Contains(err.Error(), "item 2:") {
			t.Errorf("%s: err = %v, want invalid naming item 2", name, err)
		}
	}
	if _, err := ValidateWheelItems(append(full, WheelItem{Name: "one more", Amount: 1})); CodeOf(err) != CodeInvalid {
		t.Errorf("%d items: err = %v, want invalid", MaxWheelItems+1, err)
	}
}

func TestOwnListSpin(t *testing.T) {
	items, err := ValidateWheelItems([]WheelItem{{Name: "Alice", Amount: 5}, {Name: "Bob", Amount: 1}, {Name: "Carol", Amount: 10}})
	if err != nil {
		t.Fatal(err)
	}
	slots := ItemSlots(items)
	if want := []WheelSlot{{Name: "Alice", Weight: 5}, {Name: "Bob", Weight: 1}, {Name: "Carol", Weight: 10}}; !slices.Equal(slots, want) {
		t.Fatalf("ItemSlots = %+v", slots)
	}
	if got := ItemSlots(nil); got == nil {
		t.Fatal("ItemSlots(nil) is nil")
	}
	sp, err := DrawSpin(slots, nil, WheelRules{}, t0, seededRandom(4), func() string { return "own-1" })
	if err != nil || checkSpin(sp) != nil || sp.Seq != 0 {
		t.Fatalf("own spin = %+v, %v", sp, err)
	}
	next, err := DrawSpin(slots, &sp, WheelRules{}, sp.EndsAt(), seededRandom(5), func() string { return "own-2" })
	if err != nil || next.PrevTotal != 16 || next.PrevStopPos != sp.StopPos() {
		t.Fatalf("own re-spin = %+v, %v", next, err)
	}
	if _, err := DrawSpin(ItemSlots(nil), nil, WheelRules{}, t0, seededRandom(4), func() string { return "x" }); CodeOf(err) != CodeWheelEmpty {
		t.Fatalf("empty own list: err = %v, want wheel_empty", err)
	}
	data, _ := json.Marshal(items[0])
	if string(data) != `{"name":"Alice","amount":5}` {
		t.Fatalf("WheelItem JSON = %s", data)
	}
	data, _ = json.Marshal(slots[0])
	if string(data) != `{"key":"","name":"Alice","weight":5}` {
		t.Fatalf("own-list WheelSlot JSON = %s", data)
	}
}
