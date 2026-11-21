package auction

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"testing"
)

func TestUndoRename(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "Old"})
	before := h.state.Clone()
	ev := h.do(streamer, RenameLot{LotID: h.state.Lots[0].ID, Name: "New"})

	undo, err := h.undo(streamer, ev[0].Seq)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.state.Lots[0].Name; got != "Old" {
		t.Fatalf("name after undo = %q, want Old", got)
	}
	last := undo[len(undo)-1]
	if last.Type != EventUndoApplied || undo[0].Causation != ev[0].Seq {
		t.Errorf("undo events = %+v, want inverse with causation then UndoApplied", undo)
	}
	if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Errorf("state after undo differs:\n got %+v\nwant %+v", h.state, before)
	}
	if _, err := h.undo(streamer, ev[0].Seq); CodeOf(err) != CodeConflict {
		t.Errorf("second undo of the same event: err = %v, want conflict", err)
	}
}

func TestUndoDeleteRestoresLotAndPendingBids(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 100, ParticipantID: "p1"})
	h.do(streamer, AddLot{Name: "B"})
	lotID := h.state.Lots[0].ID
	paid := Bid{ID: "bid-paid", ParticipantID: "p-viewer", Amount: 700, Source: SourceTwitch, CreatedAt: t0, PlacedBy: "auto"}
	h.applyAll([]Event{{Seq: h.state.Seq + 1, Type: EventBidPlaced, V: 1, At: t0, Actor: Actor{Kind: ActorIntegration}, Payload: BidPlaced{LotID: lotID, Bid: paid}}})
	before := h.state.Clone()

	del := h.do(streamer, DeleteLot{LotID: lotID})
	if _, err := h.undo(streamer, del[0].Seq); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Fatalf("state after undoing a delete differs:\n got %s pending=%v\nwant %s pending=%v",
			lotNames(h.state), h.state.Pending, lotNames(before), before.Pending)
	}
}

func TestUndoReportsDependents(t *testing.T) {
	h := newHarness(t)
	added := h.do(modA, AddLot{Name: "A"})
	lot := added[0].Payload.(LotAdded).Lot.ID
	renamed := h.do(modA, RenameLot{LotID: lot, Name: "A2"})
	h.do(modA, AddLot{Name: "Unrelated"})
	cost := h.do(modA, AddCost{LotID: lot, Amount: 50, ParticipantID: "p"})

	_, err := h.undo(modB, added[0].Seq)
	var dep *DependentsError
	if !errors.As(err, &dep) {
		t.Fatalf("err = %v, want DependentsError", err)
	}
	if want := []int64{renamed[0].Seq, cost[0].Seq}; !slices.Equal(dep.Seqs, want) {
		t.Fatalf("dependents = %v, want %v (not the unrelated lot)", dep.Seqs, want)
	}

	// Confirming the whole group undoes it as one batch.
	if _, err := h.undo(modB, added[0].Seq, renamed[0].Seq, cost[0].Seq); err != nil {
		t.Fatal(err)
	}
	if len(h.state.Lots) != 1 || h.state.Lots[0].Name != "Unrelated" {
		t.Fatalf("lots after group undo = %s, want only Unrelated", lotNames(h.state))
	}
}

func TestUndoPermissions(t *testing.T) {
	h := newHarness(t)
	mine := h.do(modA, AddLot{Name: "A"})
	theirs := h.do(modB, AddLot{Name: "B"})

	// modA may undo its own AddLot (needs EditLots, which it has) ...
	if _, err := DecideUndo(h.state, h.log, []int64{mine[0].Seq}, h.ctx(modA)); err != nil {
		t.Errorf("undo own event: %v", err)
	}
	// ... but not modB's, because it lacks Undo others.
	if _, err := DecideUndo(h.state, h.log, []int64{theirs[0].Seq}, h.ctx(modA)); CodeOf(err) != CodeForbidden {
		t.Errorf("undo someone else's event: err = %v, want forbidden", err)
	}
}

func TestUndoMarkerAndUndoEventsAreFinal(t *testing.T) {
	h := newHarness(t)
	ev := h.do(streamer, AddLot{Name: "A"})
	undo, err := h.undo(streamer, ev[0].Seq)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range undo {
		if _, err := h.undo(streamer, e.Seq); err == nil {
			t.Errorf("undoing %s (seq %d) succeeded; undo events are final", e.Type, e.Seq)
		}
	}
}

// TestPropertyUndoRestoresState is the ADR-0004 property: for random command sequences,
// every state satisfies the invariants (checked in applyAll), and undoing the newest
// action restores the state before it.
func TestPropertyUndoRestoresState(t *testing.T) {
	for seed := range uint64(200) {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0xa11ce))
			h := newHarness(t)
			for step := range 40 {
				if len(h.state.Lots) > 0 && rng.IntN(6) == 0 {
					// A paid bid lands on a lot. Its placement cannot be undone, and refusing
					// must leave the state as it was.
					paid := h.placePaid(rng, h.state.Lots[rng.IntN(len(h.state.Lots))].ID)
					before := h.state.Clone()
					if _, err := h.undo(streamer, paid.Seq); CodeOf(err) != CodeNotInvertible {
						t.Fatalf("step %d: undo of a paid BidPlaced: err = %v, want not_invertible", step, err)
					}
					if !reflect.DeepEqual(before, h.state) {
						t.Fatalf("step %d: a refused undo changed the state", step)
					}
					continue
				}
				cmd := randomCommand(rng, h)
				before := h.state.Clone()
				events, err := h.try(streamer, cmd)
				if err != nil || len(events) == 0 {
					continue
				}
				if rng.IntN(3) > 0 { // undo two thirds of the actions, keep the rest
					continue
				}
				targets := []int64{events[0].Seq}
				if _, err := h.undo(streamer, targets...); err != nil {
					var dep *DependentsError
					if !errors.As(err, &dep) {
						t.Fatalf("step %d: undo %T: %v", step, cmd, err)
					}
					// A multi-event command (AddLot with an amount) depends on itself.
					if _, err := h.undo(streamer, append(targets, dep.Seqs...)...); err != nil {
						t.Fatalf("step %d: undo %T with dependents: %v", step, cmd, err)
					}
				}
				if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
					t.Fatalf("step %d: undo of %T did not restore the state\n got %s\nwant %s",
						step, cmd, lotNames(h.state), lotNames(before))
				}
			}
		})
	}
}

// TestPropertyUndoOldEventMatchesReplayWithout checks undo of an older event plus its
// dependents against replaying the log without them: the same lots with the same bids.
func TestPropertyUndoOldEventMatchesReplayWithout(t *testing.T) {
	for seed := range uint64(100) {
		t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed, 0xb0b))
			h := newHarness(t)
			for range 30 {
				if len(h.state.Lots) > 0 && rng.IntN(6) == 0 {
					h.placePaid(rng, h.state.Lots[rng.IntN(len(h.state.Lots))].ID)
					continue
				}
				_, _ = h.try(streamer, randomCommand(rng, h))
			}
			if len(h.log) == 0 {
				return
			}
			target := h.log[rng.IntN(len(h.log))]
			deps, err := Dependents(h.log, []int64{target.Seq})
			if err != nil {
				t.Fatal(err)
			}
			group := append([]int64{target.Seq}, deps...)
			// Commands that produced several events are undone whole.
			group = expandToCommands(h.log, group)

			// A paid bid's placement is not invertible, so neither is any group holding it.
			if slices.ContainsFunc(group, func(seq int64) bool { return isPaidPlacement(h.log[seq-1]) }) {
				if _, err := h.undo(streamer, group...); CodeOf(err) != CodeNotInvertible {
					t.Fatalf("undo %v holding a paid BidPlaced: err = %v, want not_invertible", group, err)
				}
				return
			}

			replay := New("auc-1", "streamer-1", "games")
			for _, e := range h.log {
				if slices.Contains(group, e.Seq) {
					continue
				}
				e.Seq = replay.Seq + 1
				next, err := Apply(replay, e)
				if err != nil {
					t.Fatalf("replay without %v failed at %s: %v", group, e.Type, err)
				}
				replay = next
			}
			if _, err := h.undo(streamer, group...); err != nil {
				t.Fatalf("undo %v: %v", group, err)
			}
			if !reflect.DeepEqual(sortedByNumber(replay), sortedByNumber(h.state)) {
				t.Fatalf("undo of %v differs from replay without it\n undo   %s\n replay %s",
					group, lotNames(sortedByNumber(h.state)), lotNames(sortedByNumber(replay)))
			}
		})
	}
}

// expandToCommands adds events that came from the same command (same timestamp in the
// harness) and their dependents, until the group is closed.
func expandToCommands(log []Event, group []int64) []int64 {
	for {
		before := len(group)
		for _, e := range log {
			if slices.Contains(group, e.Seq) {
				continue
			}
			for _, g := range group {
				if log[g-1].At.Equal(e.At) {
					group = append(group, e.Seq)
					break
				}
			}
		}
		for _, d := range dependents(log, group) {
			if !slices.Contains(group, d) {
				group = append(group, d)
			}
		}
		if len(group) == before {
			slices.Sort(group)
			return group
		}
	}
}

func isPaidPlacement(e Event) bool {
	p, ok := e.Payload.(BidPlaced)
	return ok && e.Causation == 0 && p.Bid.Source != SourceManual
}

func randomCommand(rng *rand.Rand, h *harness) Command {
	lots := h.state.Lots
	pickLot := func() (Lot, bool) {
		if len(lots) == 0 {
			return Lot{}, false
		}
		return lots[rng.IntN(len(lots))], true
	}
	switch rng.IntN(6) {
	case 0, 1:
		amount := int64(0)
		if rng.IntN(2) == 0 {
			amount = int64(rng.IntN(1000) + 1)
		}
		return AddLot{Name: fmt.Sprint("lot ", rng.IntN(1000)), Amount: amount, ParticipantID: "p-streamer"}
	case 2:
		if l, ok := pickLot(); ok {
			return RenameLot{LotID: l.ID, Name: fmt.Sprint("renamed ", rng.IntN(1000))}
		}
	case 3:
		if l, ok := pickLot(); ok {
			return AddCost{LotID: l.ID, Amount: int64(rng.IntN(500) + 1), ParticipantID: fmt.Sprint("p-", rng.IntN(5))}
		}
	case 4:
		if l, ok := pickLot(); ok {
			return DeleteLot{LotID: l.ID}
		}
	case 5:
		if l, ok := pickLot(); ok && len(l.Bids) > 0 {
			return RemoveBid{LotID: l.ID, BidID: l.Bids[rng.IntN(len(l.Bids))].ID}
		}
	}
	return AddLot{Name: "fallback"}
}

// TestUndoPaidBidPlacementIsRefused covers H9: a paid bid reached the lot from outside,
// so undoing its placement must not delete it.
func TestUndoPaidBidPlacementIsRefused(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A"})
	paid := h.placePaid(rand.New(rand.NewPCG(1, 1)), h.state.Lots[0].ID)
	if _, err := Invert(paid); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("Invert(paid BidPlaced): err = %v, want not_invertible", err)
	}
	before := h.state.Clone()
	if _, err := h.undo(streamer, paid.Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of a paid BidPlaced: err = %v, want not_invertible", err)
	}
	if !reflect.DeepEqual(before, h.state) {
		t.Fatal("refused undo changed the state")
	}
	// Removing the paid bid is an explicit Delete; undoing that puts it back.
	removed := h.do(streamer, RemoveBid{LotID: h.state.Lots[0].ID, BidID: paid.Payload.(BidPlaced).Bid.ID})
	if _, err := h.undo(streamer, removed[0].Seq); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
		t.Fatalf("undo of RemoveBid did not restore the paid bid: %s", lotNames(h.state))
	}
}

func TestUndoOnEndedAuction(t *testing.T) {
	h := newHarness(t)
	added := h.do(streamer, AddLot{Name: "A"})
	h.do(streamer, RenameLot{LotID: h.state.Lots[0].ID, Name: "B"}) // a dependent
	s := h.state.Clone()
	s.Status = StatusEnded
	if _, err := DecideUndo(s, h.log, []int64{added[0].Seq}, h.ctx(streamer)); CodeOf(err) != CodeEnded {
		t.Fatalf("err = %v, want ended (before any dependents check)", err)
	}
}

// TestUndoChecksBidLimitOnResult covers L15: the limit applies to the state after the
// whole undo, not to the steps in between.
func TestUndoChecksBidLimitOnResult(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 10, ParticipantID: "p"}) // bid a
	h.do(streamer, AddLot{Name: "B"})
	lotA, lotB := h.state.Lots[0], h.state.Lots[1]
	x := h.do(streamer, AddCost{LotID: lotA.ID, Amount: 5, ParticipantID: "p"}) // bid b, 2 bids
	y := h.do(streamer, RemoveBid{LotID: lotA.ID, BidID: lotA.Bids[0].ID})      // 1 bid
	h.do(streamer, AddCost{LotID: lotB.ID, Amount: 5, ParticipantID: "p"})      // 2 bids, unrelated
	rename := h.do(streamer, RenameLot{LotID: lotB.ID, Name: "B2"})             // unrelated
	ctx := h.ctx(streamer)
	ctx.Entitlements = Entitlements{MaxBids: 2}

	// Undoing y alone would bring back a third bid.
	if _, err := DecideUndo(h.state, h.log, []int64{y[0].Seq}, ctx); CodeOf(err) != CodeLimit {
		t.Fatalf("undo above the limit: err = %v, want limit", err)
	}
	// Undoing x and y together passes through 3 bids but ends at 2.
	events, err := DecideUndo(h.state, h.log, []int64{x[0].Seq, y[0].Seq}, ctx)
	if err != nil {
		t.Fatalf("net-zero undo at the limit: %v", err)
	}
	h.applyAll(events)
	if h.state.BidCount != 2 {
		t.Fatalf("BidCount = %d, want 2", h.state.BidCount)
	}
	// Above the limit already (a plan was lowered): an undo that adds no bid still works.
	ctx.Entitlements = Entitlements{MaxBids: 1}
	if _, err := DecideUndo(h.state, h.log, []int64{rename[0].Seq}, ctx); err != nil {
		t.Fatalf("undo that adds no bid above the limit: %v", err)
	}
}

func TestUndoRejectsBadLog(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A"})
	h.do(streamer, AddLot{Name: "B"})
	target := []int64{h.log[0].Seq}
	noPayload := slices.Clone(h.log)
	noPayload[1].Payload = nil
	swapped := []Event{h.log[1], h.log[0]}
	cases := map[string][]Event{
		"event without payload": noPayload,
		"out of order":          swapped,
		"does not reach s.Seq":  h.log[:1],
	}
	for name, log := range cases {
		if _, err := DecideUndo(h.state, log, target, h.ctx(streamer)); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: err = %v, want invalid", name, err)
		}
	}
	if _, err := Dependents(noPayload, target); CodeOf(err) != CodeInvalid {
		t.Errorf("Dependents with an event without payload: err = %v, want invalid", err)
	}
	if refs := (Event{}).Touches(); refs != nil {
		t.Errorf("Touches of an event without payload = %v, want nil", refs)
	}
}
