package auction

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func sec(n int) time.Duration { return time.Duration(n) * time.Second }

func TestTimerTransitions(t *testing.T) {
	h := newHarness(t)
	h.step = 0 // move the clock by hand
	h.rules = TimerRules{InitialMs: 600_000}
	if h.state.Timer != (Timer{State: TimerStopped, RemainingMs: 60_000}) {
		t.Fatalf("created timer = %+v (harness creates with 60 s)", h.state.Timer)
	}

	start := h.now
	h.do(streamer, StartTimer{})
	if want := (Timer{State: TimerRunning, EndsAt: start.Add(sec(60)), RunningSince: start}); !h.state.Timer.Equal(want) {
		t.Fatalf("start: %+v, want %+v", h.state.Timer, want)
	}
	if ev := h.do(streamer, StartTimer{}); len(ev) != 0 {
		t.Fatal("start while running produced events")
	}

	h.now = h.now.Add(sec(15))
	ev := h.do(streamer, PauseTimer{})
	if want := (Timer{State: TimerPaused, RemainingMs: 45_000, RunMs: 15_000}); !h.state.Timer.Equal(want) {
		t.Fatalf("pause: %+v, want %+v", h.state.Timer, want)
	}
	if p := ev[0].Payload.(TimerChanged); p.Reason != TimerReasonPause || !p.From.Equal(Timer{State: TimerRunning, EndsAt: start.Add(sec(60)), RunningSince: start}) {
		t.Fatalf("pause payload = %+v", p)
	}
	if _, err := h.try(streamer, PauseTimer{}); CodeOf(err) != CodeConflict {
		t.Fatalf("pause while paused: err = %v, want conflict", err)
	}

	h.do(streamer, AddTime{DeltaMs: 30_000})
	if h.state.Timer.RemainingMs != 75_000 {
		t.Fatalf("add while paused: %+v", h.state.Timer)
	}
	h.do(streamer, AddTime{DeltaMs: -100_000})
	if h.state.Timer.RemainingMs != 0 {
		t.Fatalf("add below zero is clamped: %+v", h.state.Timer)
	}
	h.do(streamer, SetTime{RemainingMs: 90_000})
	if h.state.Timer.RemainingMs != 90_000 || h.state.Timer.State != TimerPaused {
		t.Fatalf("set while paused: %+v", h.state.Timer)
	}

	h.now = h.now.Add(sec(100)) // paused time does not count
	resume := h.now
	h.do(streamer, StartTimer{})
	if want := (Timer{State: TimerRunning, EndsAt: resume.Add(sec(90)), RunMs: 15_000, RunningSince: resume}); !h.state.Timer.Equal(want) {
		t.Fatalf("resume: %+v, want %+v", h.state.Timer, want)
	}
	h.do(streamer, AddTime{DeltaMs: 60_000})
	if !h.state.Timer.EndsAt.Equal(resume.Add(sec(150))) {
		t.Fatalf("add while running: %+v", h.state.Timer)
	}
	h.do(streamer, SetTime{RemainingMs: 30_000})
	if !h.state.Timer.EndsAt.Equal(resume.Add(sec(30))) {
		t.Fatalf("set while running: %+v", h.state.Timer)
	}

	h.now = h.now.Add(sec(10))
	h.do(streamer, ResetTimer{})
	if want := (Timer{State: TimerStopped, RemainingMs: 600_000, RunMs: 25_000}); !h.state.Timer.Equal(want) {
		t.Fatalf("reset: %+v, want %+v (run time is never reset)", h.state.Timer, want)
	}
	if ev := h.do(streamer, ResetTimer{}); len(ev) != 0 {
		t.Fatal("reset of a reset timer produced events")
	}
}

func TestTimerExpire(t *testing.T) {
	h := newHarness(t)
	h.step = 0
	if ev := h.do(system, ExpireTimerCommand()); len(ev) != 0 {
		t.Fatal("expire of a stopped timer produced events")
	}
	start := h.now
	h.do(streamer, StartTimer{})
	h.now = h.now.Add(sec(59))
	if ev := h.do(system, ExpireTimerCommand()); len(ev) != 0 {
		t.Fatal("expire before the deadline produced events")
	}
	h.now = start.Add(sec(65)) // the actor fired late (restart): run time ends at the deadline
	ev := h.do(Actor{Kind: ActorSystem}, ExpireTimerCommand())
	if len(ev) != 1 || ev[0].Type != EventTimerEnded || ev[0].Actor != (Actor{Kind: ActorSystem}) {
		t.Fatalf("events = %+v", ev)
	}
	p := ev[0].Payload.(TimerEnded)
	if !p.EndsAt.Equal(start.Add(sec(60))) || !p.To.Equal(Timer{State: TimerStopped, RunMs: 60_000}) {
		t.Fatalf("TimerEnded = %+v", p)
	}
	if h.state.Status != StatusLive {
		t.Fatal("timer end must not end the auction")
	}
	if _, err := h.undo(streamer, ev[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo TimerEnded: err = %v, want not_invertible", err)
	}
	// Start after expiry uses the initial time again.
	h.do(streamer, StartTimer{})
	if !h.state.Timer.EndsAt.Equal(h.now.Add(sec(60))) {
		t.Fatalf("restart after expiry: %+v", h.state.Timer)
	}
}

func TestTimerRejections(t *testing.T) {
	h := newHarness(t)
	for name, cmd := range map[string]Command{
		"add zero":       AddTime{},
		"add too much":   AddTime{DeltaMs: MaxTimerMs + 1},
		"add too little": AddTime{DeltaMs: -MaxTimerMs - 1},
		"set negative":   SetTime{RemainingMs: -1},
		"set too much":   SetTime{RemainingMs: MaxTimerMs + 1},
	} {
		if _, err := h.try(streamer, cmd); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
	h.do(streamer, StartTimer{})
	h.do(streamer, AddTime{DeltaMs: MaxTimerMs})
	if got := h.state.Timer.EndsAt.Sub(h.now); got > maxTimer {
		t.Fatalf("running deadline %v ahead, want at most 24 h", got)
	}
}

func TestUndoTimerChange(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, StartTimer{})
	before := h.state.Timer
	ev := h.do(streamer, AddTime{DeltaMs: 30_000})
	undo, err := h.undo(streamer, ev[0].Seq)
	if err != nil {
		t.Fatal(err)
	}
	if !h.state.Timer.Equal(before) || undo[0].Payload.(TimerChanged).Reason != TimerReasonUndo {
		t.Fatalf("after undo %+v, want %+v (events %+v)", h.state.Timer, before, undo)
	}
}

// extendCase runs cmd with a running timer that has `left` remaining and returns the
// extension (0 = none).
func extendCase(t *testing.T, rules TimerRules, left time.Duration, setup func(h *harness), cmd func(h *harness) Command) time.Duration {
	t.Helper()
	h := newHarness(t)
	h.step = 0
	h.rules = rules
	if setup != nil {
		setup(h)
	}
	h.do(streamer, SetTime{RemainingMs: left.Milliseconds()})
	h.do(streamer, StartTimer{})
	ends := h.state.Timer.EndsAt
	events := h.do(streamer, cmd(h))
	var ext time.Duration
	for i, e := range events {
		p, ok := e.Payload.(TimerChanged)
		if !ok {
			continue
		}
		if p.Reason != TimerReasonExtend {
			ends = p.To.EndsAt // the command itself moved the deadline
			continue
		}
		if i != len(events)-1 || e.Causation != 0 || e.Actor != (Actor{Kind: ActorSystem}) {
			t.Fatalf("extension must be the last event, by the system, without causation: %+v", e)
		}
		ext = p.To.EndsAt.Sub(ends)
	}
	if !h.state.Timer.EndsAt.Equal(ends.Add(ext)) {
		t.Fatalf("deadline %v, want %v", h.state.Timer.EndsAt, ends.Add(ext))
	}
	return ext
}

func TestAutoExtend(t *testing.T) {
	all := TimerRules{InitialMs: 60_000, ExtendOnNewLotMs: 20_000, ExtendOnLeaderChangeMs: 30_000, ExtendOnBidMs: 10_000, SkipAboveMs: 120_000}
	twoLots := func(h *harness) { h.addLot("A", 100); h.addLot("B", 50) }
	lotID := func(h *harness, name string) string { return h.lotByName(name).ID }

	cases := []struct {
		name  string
		rules TimerRules
		left  time.Duration
		setup func(*harness)
		cmd   func(*harness) Command
		want  time.Duration
	}{
		{"new lot", all, sec(60), nil, func(*harness) Command { return AddLot{Name: "x"} }, sec(20)},
		{"new lot that also leads: largest rule wins", all, sec(60), nil, func(*harness) Command { return AddLot{Name: "x", Amount: 5} }, sec(30)},
		{"new lot above skip limit", all, sec(121), nil, func(*harness) Command { return AddLot{Name: "x"} }, 0},
		{"new lot at the skip limit", all, sec(120), nil, func(*harness) Command { return AddLot{Name: "x"} }, sec(20)},
		{"skip 0 never skips", TimerRules{ExtendOnNewLotMs: 20_000}, sec(3000), nil, func(*harness) Command { return AddLot{Name: "x"} }, sec(20)},
		{"rule off", TimerRules{ExtendOnLeaderChangeMs: 30_000}, sec(60), nil, func(*harness) Command { return AddLot{Name: "x"} }, 0},
		{"queue entry", all, sec(60), nil, func(*harness) Command { return AddPendingBid{Nickname: "v", Amount: 5} }, sec(10)},
		{"leader change", all, sec(60), twoLots, func(h *harness) Command { return AddCost{LotID: lotID(h, "B"), Amount: 100} }, sec(30)},
		{"tie makes no leader", all, sec(60), twoLots, func(h *harness) Command { return AddCost{LotID: lotID(h, "B"), Amount: 50} }, 0},
		{"same leader", all, sec(60), twoLots, func(h *harness) Command { return AddCost{LotID: lotID(h, "A"), Amount: 1} }, 0},
		{"leader deleted, next one leads", all, sec(60), twoLots, func(h *harness) Command { return DeleteLot{LotID: lotID(h, "A")} }, sec(30)},
		{"lot created from a queue bid", all, sec(60), func(h *harness) {
			h.do(streamer, AddPendingBid{Nickname: "v", Amount: 5})
		}, func(h *harness) Command { return CreateLotFromBid{BidID: h.state.Pending[0].ID, Name: "n"} }, sec(30)},
		{"timer commands never extend", all, sec(60), twoLots, func(*harness) Command { return AddTime{DeltaMs: 1000} }, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := extendCase(t, c.rules, c.left, c.setup, c.cmd); got != c.want {
				t.Fatalf("extension = %v, want %v", got, c.want)
			}
		})
	}
}

func TestAutoExtendNotWhenStoppedOrExpired(t *testing.T) {
	h := newHarness(t)
	h.step = 0
	h.rules = TimerRules{ExtendOnNewLotMs: 20_000}
	if ev := h.do(streamer, AddLot{Name: "x"}); len(ev) != 1 {
		t.Fatalf("stopped timer extended: %+v", ev)
	}
	h.do(streamer, StartTimer{})
	h.now = h.state.Timer.EndsAt // deadline reached, TimerEnded not processed yet
	if ev := h.do(streamer, AddLot{Name: "y"}); len(ev) != 1 {
		t.Fatalf("expired timer extended: %+v", ev)
	}
}

func TestExtensionIsUndoneSeparately(t *testing.T) {
	h := newHarness(t)
	h.rules = TimerRules{ExtendOnNewLotMs: 20_000}
	h.do(streamer, StartTimer{})
	ev := h.do(streamer, AddLot{Name: "x"})
	if len(ev) != 2 {
		t.Fatalf("events = %+v", ev)
	}
	if deps, err := Dependents(h.log, []int64{ev[0].Seq}); err != nil || slices.Contains(deps, ev[1].Seq) {
		t.Fatal("the extension depends on the lot it was triggered by")
	}
	if _, err := h.undo(streamer, ev[0].Seq); err != nil {
		t.Fatal(err)
	}
	if len(h.state.Lots) != 0 || !h.state.Timer.Equal(ev[1].Payload.(TimerChanged).To) {
		t.Fatalf("undo of the lot changed the timer: %+v", h.state.Timer)
	}
}

func TestNegativeAddNeverMovesDeadlineBelowNow(t *testing.T) {
	h := newHarness(t)
	h.step = 0
	start := h.now
	h.do(streamer, StartTimer{}) // 60 s
	h.now = start.Add(sec(10))
	h.do(streamer, AddTime{DeltaMs: -120_000})
	if !h.state.Timer.EndsAt.Equal(h.now) {
		t.Fatalf("deadline %v, want now %v", h.state.Timer.EndsAt, h.now)
	}
	ev := h.do(system, ExpireTimerCommand())
	if p := ev[0].Payload.(TimerEnded); p.To.RunMs != 10_000 {
		t.Fatalf("run time = %d, want 10000", p.To.RunMs)
	}
}

// TestCommandsAfterDeadlineEndTheTimerFirst: a timer command that arrives after the deadline
// but before the actor's expiry records TimerEnded first; run time stops at the deadline.
func TestCommandsAfterDeadlineEndTheTimerFirst(t *testing.T) {
	cases := []struct {
		cmd   Command
		types []EventType
		want  Timer
	}{
		{PauseTimer{}, []EventType{EventTimerEnded}, Timer{State: TimerStopped, RunMs: 60_000}},
		{ResetTimer{}, []EventType{EventTimerEnded, EventTimerChanged}, Timer{State: TimerStopped, RemainingMs: 60_000, RunMs: 60_000}},
		{SetTime{RemainingMs: 5000}, []EventType{EventTimerEnded, EventTimerChanged}, Timer{State: TimerStopped, RemainingMs: 5000, RunMs: 60_000}},
		{AddTime{DeltaMs: 5000}, []EventType{EventTimerEnded, EventTimerChanged}, Timer{State: TimerStopped, RemainingMs: 5000, RunMs: 60_000}},
		{StartTimer{}, []EventType{EventTimerEnded, EventTimerChanged}, Timer{State: TimerRunning, EndsAt: t0.Add(sec(66 + 60)), RunMs: 60_000, RunningSince: t0.Add(sec(66))}},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%T", c.cmd), func(t *testing.T) {
			h := newHarness(t)
			h.step = 0
			h.now = t0
			h.do(streamer, StartTimer{})
			h.now = t0.Add(sec(66))
			ev := h.do(streamer, c.cmd)
			var types []EventType
			for _, e := range ev {
				types = append(types, e.Type)
			}
			if !slices.Equal(types, c.types) {
				t.Fatalf("events = %v, want %v", types, c.types)
			}
			if ev[0].Actor != (Actor{Kind: ActorSystem}) || !ev[0].Payload.(TimerEnded).EndsAt.Equal(t0.Add(sec(60))) {
				t.Fatalf("TimerEnded = %+v", ev[0])
			}
			if !h.state.Timer.Equal(c.want) {
				t.Fatalf("timer = %+v, want %+v", h.state.Timer, c.want)
			}
			if ev := h.do(system, ExpireTimerCommand()); len(ev) != 0 && c.want.State != TimerRunning {
				t.Fatalf("the end was recorded twice: %+v", ev)
			}
		})
	}
}

func TestEndAfterDeadlineCountsRunTimeToDeadline(t *testing.T) {
	h := newHarness(t)
	h.step = 0
	h.do(streamer, StartTimer{})
	h.now = h.now.Add(sec(90))
	ev := h.do(streamer, EndAuction{})
	if to := ev[0].Payload.(AuctionEnded).TimerTo; !to.Equal(Timer{State: TimerStopped, RunMs: 60_000}) {
		t.Fatalf("timer at end = %+v", to)
	}
}

func TestTimerEndedDoesNotBlockUndo(t *testing.T) {
	h := newHarness(t)
	h.step = 0
	before := h.state.Timer
	start := h.do(streamer, StartTimer{})
	h.now = h.now.Add(sec(61))
	h.do(system, ExpireTimerCommand())
	if deps, err := Dependents(h.log, []int64{start[0].Seq}); err != nil || len(deps) != 0 {
		t.Fatalf("dependents of the start = %v, want none (TimerEnded is a fact)", deps)
	}
	if _, err := h.undo(streamer, start[0].Seq); err != nil {
		t.Fatalf("undo of the start after TimerEnded: %v", err)
	}
	if !h.state.Timer.Equal(before) {
		t.Fatalf("timer = %+v, want %+v", h.state.Timer, before)
	}
}

func TestUndoRestoresAnExpiredRunningTimerAsEnded(t *testing.T) {
	h := newHarness(t)
	h.step = 0
	h.do(streamer, StartTimer{}) // deadline t+60 s
	h.now = h.now.Add(sec(10))
	pause := h.do(streamer, PauseTimer{})
	h.now = h.now.Add(sec(100)) // the original deadline is long gone
	if _, err := h.undo(streamer, pause[0].Seq); err != nil {
		t.Fatal(err)
	}
	if want := (Timer{State: TimerStopped, RunMs: 60_000}); !h.state.Timer.Equal(want) {
		t.Fatalf("timer = %+v, want %+v (ended, run time up to the deadline)", h.state.Timer, want)
	}
}
