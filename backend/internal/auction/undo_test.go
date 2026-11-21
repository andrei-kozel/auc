package auction

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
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
	h.do(streamer, AddLot{Name: "A", Amount: 100})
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
	cost := h.do(modA, AddCost{LotID: lot, Amount: 50})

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

// TestPropertyUndoOldEventMatchesReplayWithout checks undo of an older event plus its
// dependents against replaying the log without them: the same lots with the same bids.
func TestPropertyUndoOldEventMatchesReplayWithout(t *testing.T) {
	const seeds = 100
	var compared atomic.Int64
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(seeds) {
			t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
				t.Parallel()
				if undoOldEventMatchesReplay(t, seed) {
					compared.Add(1)
				}
			})
		}
	})
	// Skips are legitimate (see below) but must stay rare, or the property proves nothing.
	t.Logf("compared %d of %d seeds", compared.Load(), seeds)
	if n := compared.Load(); n < seeds*9/10 {
		t.Fatalf("only %d of %d seeds were compared", n, seeds)
	}
}

// undoOldEventMatchesReplay runs random commands (with paid bids injected), picks an old
// undoable event and compares undoing it (with its command and dependents) against
// replaying the log without that group. It reports whether a comparison was made.
func undoOldEventMatchesReplay(t *testing.T, seed uint64) bool {
	g := newGenerator(t, seed+500)
	g.h.ent = Entitlements{} // the replay ignores caps; keep them out of the undo as well
	h := g.h
	for range 30 {
		g.maybeInject()
		actor, cmd := g.command()
		_, _ = h.try(actor, cmd)
	}
	var candidates []Event
	for _, e := range h.log {
		if _, ok := eventPermission[e.Type]; ok && e.Causation == 0 {
			candidates = append(candidates, e)
		}
	}
	if len(candidates) == 0 {
		return false
	}
	// Try a few targets: a group holding a fact, or a log that cannot replay without the
	// group, is skipped.
	g.rng.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
	for _, target := range candidates[:min(5, len(candidates))] {
		group, replay, ok := replayWithout(h.log, target.Seq)
		if ok {
			return undoMatches(t, h, group, replay)
		}
	}
	return false
}

// replayWithout returns the undo group of target (its command and dependents) and the state
// replayed without it; ok is false when that is not possible.
func replayWithout(log []Event, target int64) (group []int64, replay Auction, ok bool) {
	group = append([]int64{target}, Dependents(log, []int64{target})...)
	// Commands that produced several events are undone whole.
	group = expandToCommands(log, group)
	for _, seq := range group {
		if _, err := Invert(log[seq-1]); err != nil {
			return nil, Auction{}, false // a fact that cannot be undone (TimerEnded, AuctionCreated)
		}
	}
	for _, e := range log {
		if slices.Contains(group, e.Seq) {
			continue
		}
		e.Seq = replay.Seq + 1
		next, err := Apply(replay, e)
		if err != nil {
			// Events address queue positions, so the log without the group may not replay
			// at all; undo exists precisely for that case.
			return nil, Auction{}, false
		}
		replay = next
	}
	return group, replay, true
}

func undoMatches(t *testing.T, h *harness, group []int64, replay Auction) bool {
	if _, err := h.undo(streamer, group...); err != nil {
		t.Fatalf("undo %v: %v", group, err)
	}
	// Timers are compared by the undo tests; here a restored deadline that has passed comes
	// back ended, which a replay cannot know.
	got, want := canonical(h.state), canonical(replay)
	got.Timer, want.Timer = Timer{}, Timer{}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("undo of %v differs from replay without it\n undo   %+v\n replay %+v", group, got, want)
	}
	return true
}

// canonical is the state up to positions: lots by number, bids and pending by id.
func canonical(s Auction) Auction {
	s = sortedByNumber(s)
	byID := func(a, b Bid) int { return strings.Compare(a.ID, b.ID) }
	for i := range s.Lots {
		slices.SortFunc(s.Lots[i].Bids, byID)
	}
	slices.SortFunc(s.Pending, byID)
	return s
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
		for _, d := range Dependents(log, group) {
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

func randomCommand(rng *rand.Rand, h *harness) Command {
	_, cmd := (&generator{rng: rng, h: h}).command()
	return cmd
}

func TestUndoCommandBoundsAndTail(t *testing.T) {
	h := newHarness(t)
	ev := h.do(streamer, AddLot{Name: "A"})
	if _, err := h.try(streamer, Undo{}); CodeOf(err) != CodeInvalid {
		t.Errorf("no seqs: err = %v", err)
	}
	if _, err := h.try(streamer, Undo{Seqs: make([]int64, MaxUndoTargets+1)}); CodeOf(err) != CodeInvalid {
		t.Errorf("too many seqs: err = %v", err)
	}
	// The engine passes only its in-memory tail; a target outside it is not found.
	ctx := h.ctx(streamer)
	ctx.Log = h.log[len(h.log)-1:]
	if _, err := DecideCommand(h.state, Undo{Seqs: []int64{1}}, ctx); CodeOf(err) != CodeNotFound {
		t.Errorf("target outside the tail: err = %v", err)
	}
	if _, err := h.try(streamer, Undo{Seqs: []int64{1}}); CodeOf(err) != CodeNotInvertible {
		t.Errorf("undo AuctionCreated: err = %v", err)
	}
	undo, err := h.undo(streamer, ev[0].Seq, ev[0].Seq) // duplicates are folded
	if err != nil || undo[len(undo)-1].Payload.(UndoApplied).Targets[0] != ev[0].Seq {
		t.Fatalf("undo = %+v, %v", undo, err)
	}
}
