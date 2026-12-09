package auction

import (
	"errors"
	"reflect"
	"slices"
	"testing"
)

// Dependents by footprint (M4-05, m4-design §4.3, §10.1 "Dependents").

// wantDependents asserts that undoing targets as actor asks for exactly want, and that the
// refusal left the state alone.
func wantDependents(t *testing.T, h *harness, actor Actor, targets []int64, want []int64) {
	t.Helper()
	before := h.state.Clone()
	_, err := h.undo(actor, targets...)
	if len(want) == 0 {
		if err != nil {
			t.Fatalf("undo %v: %v, want no dependents", targets, err)
		}
		return
	}
	var dep *DependentsError
	if !errors.As(err, &dep) {
		t.Fatalf("undo %v: err = %v, want dependents %v", targets, err, want)
	}
	if !slices.Equal(dep.Seqs, want) {
		t.Fatalf("undo %v: dependents = %v, want %v", targets, dep.Seqs, want)
	}
	if !reflect.DeepEqual(before, h.state) {
		t.Fatal("a refused undo changed the state")
	}
}

func TestFootprintDependents(t *testing.T) {
	t.Run("rename then bids: none", func(t *testing.T) {
		h := newHarness(t)
		lot := h.addLot("A", 0)
		renamed := h.do(modA, RenameLot{LotID: lot.ID, Name: "A2"})
		h.do(streamer, AddCost{LotID: lot.ID, Amount: 5})
		h.do(streamer, AddCost{LotID: lot.ID, Amount: 7})
		h.do(streamer, PinLot{LotID: lot.ID, Pinned: true})
		wantDependents(t, h, modA, []int64{renamed[0].Seq}, nil)
		if got := h.lotByName("A"); got.Total != 12 || !got.Pinned {
			t.Fatalf("after undoing the rename: %s, pinned %v", lotNames(h.state), got.Pinned)
		}
	})

	t.Run("rename then rename: the second", func(t *testing.T) {
		h := newHarness(t)
		lot := h.addLot("A", 0)
		first := h.do(modA, RenameLot{LotID: lot.ID, Name: "A2"})
		second := h.do(streamer, RenameLot{LotID: lot.ID, Name: "A3"})
		wantDependents(t, h, streamer, []int64{first[0].Seq}, []int64{second[0].Seq})
	})

	t.Run("move then merge: the merge", func(t *testing.T) {
		h := newHarness(t)
		a, b := h.addLot("A", 0), h.addLot("B", 0)
		h.do(streamer, AddPendingBid{Nickname: "n", Amount: 4})
		moved := h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
		merged := h.do(streamer, MergeLots{TargetLotID: b.ID, SourceLotIDs: []string{a.ID}})
		h.do(streamer, RenameLot{LotID: h.addLot("C", 0).ID, Name: "C2"}) // unrelated
		wantDependents(t, h, streamer, []int64{moved[0].Seq}, []int64{merged[0].Seq})

		if _, err := h.undo(streamer, moved[0].Seq, merged[0].Seq); err != nil {
			t.Fatal(err)
		}
		if len(h.state.Pending) != 1 || h.lotByName("A").Total != 0 || h.lotByName("B").Total != 0 {
			t.Fatalf("after undoing move and merge: %s, pending %v", lotNames(h.state), h.state.Pending)
		}
	})

	t.Run("lot add then bids: the bids", func(t *testing.T) {
		h := newHarness(t)
		added := h.do(modA, AddLot{Name: "A"})
		lot := added[0].Payload.(LotAdded).Lot.ID
		cost := h.do(streamer, AddCost{LotID: lot, Amount: 5})
		h.addLot("Unrelated", 3)
		pin := h.do(streamer, PinLot{LotID: lot, Pinned: true})
		wantDependents(t, h, streamer, []int64{added[0].Seq}, []int64{cost[0].Seq, pin[0].Seq})
	})

	t.Run("pin and lock are their own aspects", func(t *testing.T) {
		h := newHarness(t)
		lot := h.addLot("A", 10)
		pin := h.do(streamer, PinLot{LotID: lot.ID, Pinned: true})
		lock := h.do(streamer, LockLot{LotID: lot.ID, LockedBP: ptr(2000)})
		h.do(streamer, RenameLot{LotID: lot.ID, Name: "A2"})
		h.do(streamer, SetLotAmount{LotID: h.addLot("B", 0).ID, Amount: 4})
		wantDependents(t, h, streamer, []int64{pin[0].Seq}, nil)
		relock := h.do(streamer, LockLot{LotID: lot.ID, LockedBP: ptr(3000)})
		wantDependents(t, h, streamer, []int64{lock[0].Seq}, []int64{relock[0].Seq})
	})

	t.Run("paid refund among dependents: not_invertible", func(t *testing.T) {
		h := newHarness(t)
		lot := h.addLot("A", 0)
		h.receive(incoming("r1", 30, ""))
		moved := h.do(streamer, PlacePendingBid{BidID: "r1", LotID: lot.ID})
		h.do(streamer, RemoveBid{LotID: lot.ID, BidID: "r1", PaidBids: PaidRefund})
		before := h.state.Clone()
		if _, err := h.undo(streamer, moved[0].Seq); CodeOf(err) != CodeNotInvertible {
			t.Fatalf("undo with a refund among the dependents: err = %v, want not_invertible", err)
		}
		if !reflect.DeepEqual(before, h.state) {
			t.Fatal("a refused undo changed the state")
		}
	})

	t.Run("rollback writes every aspect of changed lots", func(t *testing.T) {
		h := newHarness(t)
		lot := h.addLot("A", 10)
		n := h.state.Seq
		h.do(streamer, RenameLot{LotID: lot.ID, Name: "A2"})
		rb := h.do(streamer, Rollback{ToSeq: n, SeenSeq: h.state.Seq})[0].Seq
		postRename := h.do(streamer, RenameLot{LotID: lot.ID, Name: "A3"})[0].Seq
		postPin := h.do(streamer, PinLot{LotID: lot.ID, Pinned: true})[0].Seq
		wantDependents(t, h, streamer, []int64{rb}, []int64{postRename, postPin})
	})
}

// TestDependentsAreTransitive: a dependent's own footprint finds further dependents, in seq
// order, and nothing that touches only what no dependent wrote.
func TestDependentsAreTransitive(t *testing.T) {
	h := newHarness(t)
	a, b := h.addLot("A", 0), h.addLot("B", 0)
	c := h.addLot("C", 0)
	h.do(streamer, AddPendingBid{Nickname: "n", Amount: 4})
	moved := h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: a.ID})
	renameC := h.do(streamer, RenameLot{LotID: c.ID, Name: "C2"}) // before anything wrote C
	merged := h.do(streamer, MergeLots{TargetLotID: b.ID, SourceLotIDs: []string{a.ID}})
	renameB := h.do(streamer, RenameLot{LotID: b.ID, Name: "B2"}) // via the merge (every aspect of B)
	costB := h.do(streamer, AddCost{LotID: b.ID, Amount: 3})      // via the merge (lot:B)
	merged2 := h.do(streamer, MergeLots{TargetLotID: c.ID, SourceLotIDs: []string{b.ID}})
	h.do(streamer, AddCost{LotID: h.addLot("D", 0).ID, Amount: 2}) // unrelated

	want := []int64{merged[0].Seq, renameB[0].Seq, costB[0].Seq, merged2[0].Seq}
	wantDependents(t, h, streamer, []int64{moved[0].Seq}, want)
	if got, err := Dependents(h.log, []int64{moved[0].Seq}); err != nil || !slices.Equal(got, want) {
		t.Fatalf("Dependents = %v, %v; want %v", got, err, want)
	}

	// The union undoes cleanly and gives back the state before the move.
	group := append([]int64{moved[0].Seq}, want...)
	if _, err := h.undo(streamer, group...); err != nil {
		t.Fatal(err)
	}
	if len(h.state.Pending) != 1 || h.lotByName("B").Total != 0 || h.lotByName("C2").Total != 0 {
		t.Fatalf("after the group undo: %s, pending %v", lotNames(h.state), h.state.Pending)
	}
	// An undone event is no dependent: undoing the C rename now finds nothing.
	wantDependents(t, h, streamer, []int64{renameC[0].Seq}, nil)
}

func TestTooManyDependents(t *testing.T) {
	for _, c := range []struct {
		costs int
		want  Code
	}{
		{costs: MaxUndoTargets - 1, want: CodeDependents},    // 1 + 49 = 50
		{costs: MaxUndoTargets, want: CodeTooManyDependents}, // 1 + 50 = 51
	} {
		h := newHarness(t)
		added := h.do(streamer, AddLot{Name: "A"})
		lot := added[0].Payload.(LotAdded).Lot.ID
		for range c.costs {
			h.do(streamer, AddCost{LotID: lot, Amount: 1})
		}
		before := h.state.Clone()
		_, err := h.undo(streamer, added[0].Seq)
		if CodeOf(err) != c.want {
			t.Fatalf("%d dependents: err = %v, want %s", c.costs, err, c.want)
		}
		if !reflect.DeepEqual(before, h.state) {
			t.Fatal("a refused undo changed the state")
		}
		if c.want != CodeTooManyDependents {
			continue
		}
		var de *Error
		if !errors.As(err, &de) || de.Seq != added[0].Seq {
			t.Fatalf("too_many_dependents: %+v, want Seq %d (the earliest target)", err, added[0].Seq)
		}
		// Undoing a later part alone is still possible.
		if _, err := h.undo(streamer, h.state.Seq); err != nil {
			t.Fatalf("undo of the last cost: %v", err)
		}
	}
}

// TestUndoAutoPlacementNeedsUndoOthers: the integration's auto-placement is someone else's
// action; "undo this action" (CommandTargets) leaves the paid arrival out, so the bid goes back
// to the queue (m4-design §10.3 M4-05).
func TestUndoAutoPlacementNeedsUndoOthers(t *testing.T) {
	for _, newLot := range []bool{false, true} {
		h := newHarness(t)
		h.addLot("Silksong", 0)
		h.intake = IntakeRules{AutoAdd: AutoAddAlways}
		msg := "silksong"
		if newLot {
			msg = "Hades"
		}
		events := h.receive(incoming("r1", 20, msg))
		targets := CommandTargets(events)
		if slices.Contains(targets, events[0].Seq) || len(targets) == 0 {
			t.Fatalf("CommandTargets(%v) = %v: the paid arrival is not a target", eventTypes(events), targets)
		}

		placer := Actor{Kind: ActorModerator, ID: "m", Permissions: PermPlaceBids | PermEditLots}
		if _, err := h.undo(placer, targets...); CodeOf(err) != CodeForbidden {
			t.Fatalf("new lot %v: undo without undoOthers: err = %v, want forbidden", newLot, err)
		}
		placer.Permissions |= PermUndoOthers
		if _, err := h.undo(placer, targets...); err != nil {
			t.Fatalf("new lot %v: undo with undoOthers: %v", newLot, err)
		}
		if _, where := h.state.findBid("r1"); where != pendingWhere {
			t.Fatalf("new lot %v: bid in %q, want the queue", newLot, where)
		}
		if len(h.state.Lots) != 1 || h.lotByName("Silksong").Total != 0 {
			t.Fatalf("new lot %v: lots %s", newLot, lotNames(h.state))
		}
	}
}

// TestFootprintLeavesTouchesAlone: the undo-only aspects never reach Touches(), which the diff
// and the stored touches use.
func TestFootprintLeavesTouchesAlone(t *testing.T) {
	for typ, e := range describeSamples() {
		for _, r := range e.Touches() {
			if r.Kind == aspectLotName || r.Kind == aspectLotPin || r.Kind == aspectLotLock {
				t.Errorf("%s touches %s", typ, r)
			}
		}
		// The footprint never misses an entity the event touches, except a lot whose only
		// change is one aspect (rename, pin, lock).
		fp := footprint(e)
		for _, r := range e.Touches() {
			if slices.Contains(fp, r) {
				continue
			}
			if r.Kind == EntityLot && (slices.Contains(fp, EntityRef{aspectLotName, r.ID}) ||
				slices.Contains(fp, EntityRef{aspectLotPin, r.ID}) || slices.Contains(fp, EntityRef{aspectLotLock, r.ID})) {
				continue
			}
			t.Errorf("%s: footprint %v misses %s", typ, fp, r)
		}
	}
}
