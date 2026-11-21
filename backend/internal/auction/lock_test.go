package auction

import (
	"reflect"
	"slices"
	"testing"
)

func effectiveOf(h *harness) map[string]int64 {
	out := map[string]int64{}
	for i, e := range Effective(h.state.Lots) {
		out[h.state.Lots[i].Name] = e
	}
	return out
}

// TestLockQAScenario follows the M1-07 QA steps (m1-design §10.2).
func TestLockQAScenario(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 100), h.addLot("B", 300)

	ev := h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(5000)})
	if p := ev[0].Payload.(LotLockChanged); p.FromBP != nil || *p.ToBP != 5000 {
		t.Fatalf("lock payload = %+v", p)
	}
	if got := effectiveOf(h); got["A"] != 300 || got["B"] != 300 {
		t.Fatalf("after lock: %v, want A 300 B 300 (50/50)", got)
	}
	h.do(streamer, AddCost{LotID: b.ID, Amount: 100})
	if got := effectiveOf(h); got["A"] != 400 || got["B"] != 400 {
		t.Fatalf("after +100 on B: %v, want A 400 B 400", got)
	}
	if _, err := h.try(streamer, LockLot{LotID: b.ID, LockedBP: ptr(6000)}); CodeOf(err) != CodeInvalid {
		t.Fatalf("locking B at 60%%: err = %v, want invalid (sum ≥ 100 %%)", err)
	}
	if _, err := h.try(streamer, LockLot{LotID: b.ID, LockedBP: ptr(5000)}); CodeOf(err) != CodeInvalid {
		t.Fatalf("locking B at 50%% (sum = 100 %%): err = %v, want invalid", err)
	}
	h.do(streamer, LockLot{LotID: b.ID, LockedBP: ptr(4999)}) // 99.99 % is allowed

	ev = h.do(streamer, AddCost{LotID: a.ID, Amount: 1})
	if len(ev) != 2 || ev[1].Type != EventLotLockChanged || ev[1].Payload.(LotLockChanged).ToBP != nil {
		t.Fatalf("add cost on a locked lot must unlock it: %+v", ev)
	}
	if got := h.lotByName("A"); got.LockedBP != nil || got.Total != got.Sum() || got.Total != 101 {
		t.Fatalf("A = %+v", got)
	}
	ev = h.do(streamer, SetLotAmount{LotID: b.ID, Amount: 10})
	if len(ev) != 2 || h.lotByName("B").LockedBP != nil {
		t.Fatalf("set amount on a locked lot must unlock it: %+v", ev)
	}
	// Undo of the set amount re-locks B (both events of the command).
	if _, err := h.undo(streamer, ev[0].Seq, ev[1].Seq); err != nil {
		t.Fatal(err)
	}
	if got := h.lotByName("B"); got.LockedBP == nil || *got.LockedBP != 4999 || got.Total != 400 {
		t.Fatalf("after undo B = %+v", got)
	}
}

func TestLockRejectionsAndNoOps(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 0)
	for _, bp := range []int{0, -1, MaxBP, MaxBP + 1} {
		if _, err := h.try(streamer, LockLot{LotID: a.ID, LockedBP: ptr(bp)}); CodeOf(err) != CodeInvalid {
			t.Errorf("lock at %d bp: err = %v, want invalid", bp, err)
		}
	}
	if _, err := h.try(streamer, LockLot{LotID: "nope", LockedBP: ptr(1)}); CodeOf(err) != CodeNotFound {
		t.Errorf("unknown lot: err = %v", err)
	}
	if ev := h.do(streamer, LockLot{LotID: a.ID}); len(ev) != 0 {
		t.Error("unlocking an unlocked lot produced events")
	}
	h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(2550)})
	if ev := h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(2550)}); len(ev) != 0 {
		t.Error("same lock produced events")
	}
	ev := h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(3000)})
	if p := ev[0].Payload.(LotLockChanged); *p.FromBP != 2550 || *p.ToBP != 3000 {
		t.Errorf("re-lock payload = %+v", p)
	}
}

func TestLockedLotJSONIsNullable(t *testing.T) {
	h := newHarness(t)
	a := h.addLot("A", 0)
	ev := h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(100)})
	jsonRoundTrip(t, ev[0])
	ev = h.do(streamer, LockLot{LotID: a.ID})
	back := jsonRoundTrip(t, ev[0])
	if p := back.Payload.(LotLockChanged); p.ToBP != nil || *p.FromBP != 100 {
		t.Fatalf("unlock round trip = %+v", p)
	}
}

func TestMergeKeepsTargetLockAndDropsSourceLocks(t *testing.T) {
	h := newHarness(t)
	a, b, c := h.addLot("A", 100), h.addLot("B", 50), h.addLot("C", 10)
	h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(3000)})
	h.do(streamer, LockLot{LotID: b.ID, LockedBP: ptr(6000)})
	before := h.state.Clone()
	ev := h.do(streamer, MergeLots{TargetLotID: a.ID, SourceLotIDs: []string{b.ID}})
	if got := h.lotByName("A"); got.LockedBP == nil || *got.LockedBP != 3000 || got.Total != 150 {
		t.Fatalf("target after merge = %+v", got)
	}
	// Meanwhile C takes the freed share; then undoing the merge no longer fits the lock rule.
	lock := h.do(streamer, LockLot{LotID: c.ID, LockedBP: ptr(6000)})
	if _, err := h.undo(streamer, ev[0].Seq); CodeOf(err) != CodeConflict {
		t.Fatalf("undo merge over 100 %%: err = %v, want conflict", err)
	}
	if _, err := h.undo(streamer, lock[0].Seq); err != nil {
		t.Fatal(err)
	}
	if _, err := h.undo(streamer, ev[0].Seq); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Fatalf("after undos: %s, want %s", lotNames(h.state), lotNames(before))
	}
}

func TestLockChangesLeaderAndExtends(t *testing.T) {
	h := newHarness(t)
	h.rules = TimerRules{ExtendOnLeaderChangeMs: 30_000}
	a := h.addLot("A", 100)
	h.addLot("B", 300)
	h.do(streamer, StartTimer{})
	ev := h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(6000)}) // A: 450 > B: 300
	if Leader(h.state) != a.ID || len(ev) != 2 || ev[1].Payload.(TimerChanged).Reason != TimerReasonExtend {
		t.Fatalf("leader %q, events %+v", Leader(h.state), ev)
	}
	if !slices.Contains(refStrings(ev[0].Touches()), "lot:"+a.ID) {
		t.Fatal("lock does not touch its lot")
	}
}

func TestUndoLockThatNoLongerFitsIsConflict(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 0)
	h.do(streamer, LockLot{LotID: a.ID, LockedBP: ptr(6000)})
	unlock := h.do(streamer, LockLot{LotID: a.ID})
	h.do(streamer, LockLot{LotID: b.ID, LockedBP: ptr(5000)})
	if _, err := h.undo(streamer, unlock[0].Seq); CodeOf(err) != CodeConflict {
		t.Fatalf("undo of an unlock over 100 %%: err = %v, want conflict", err)
	}
}
