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
	h.do(streamer, AddPendingBid{Nickname: "viewer", Amount: 700}) // a queue entry returns to the queue
	h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: lotID})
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
		g.maybePlacePaid()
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
	// group, is skipped. (10 since M2: the wheel commands steer the generator towards
	// pausing and draining the queue, so more groups cannot replay without themselves; 15 since
	// M6: an AI placement shares its command with BidChecked, a fact.)
	g.rng.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
	for _, target := range candidates[:min(15, len(candidates))] {
		group := undoGroup(h.log, target.Seq)
		// A paid bid's arrival (placed or queued) is not invertible, so neither is any group holding it.
		if slices.ContainsFunc(group, func(seq int64) bool { return isPaidArrival(h.log[seq-1]) }) {
			before := h.state.Clone()
			if _, err := h.undo(streamer, group...); CodeOf(err) != CodeNotInvertible {
				t.Fatalf("undo %v holding a paid arrival: err = %v, want not_invertible", group, err)
			}
			if !reflect.DeepEqual(before, h.state) {
				t.Fatal("a refused undo changed the state")
			}
			continue
		}
		if replay, ok := replayWithout(h.log, group); ok {
			return undoMatches(t, h, group, replay)
		}
	}
	return false
}

// undoGroup is target with its dependents and the rest of every command involved.
func undoGroup(log []Event, target int64) []int64 {
	return expandToCommands(log, append([]int64{target}, dependents(log, []int64{target})...))
}

// replayWithout returns the state replayed without group; ok is false when that is not
// possible.
func replayWithout(log []Event, group []int64) (replay Auction, ok bool) {
	for _, seq := range group {
		if _, err := Invert(log[seq-1]); err != nil {
			return Auction{}, false // a fact that cannot be undone (TimerEnded, AuctionCreated)
		}
	}
	for _, e := range log {
		if slices.Contains(group, e.Seq) {
			continue
		}
		// The result of an undone check goes with it (undoing CheckStarted restores the old one).
		if p, ok := e.Payload.(BidChecked); ok && slices.Contains(group, p.Check.Run) {
			continue
		}
		e.Seq = replay.Seq + 1
		next, err := Apply(replay, e)
		if err != nil {
			// Events address queue positions, so the log without the group may not replay
			// at all; undo exists precisely for that case.
			return Auction{}, false
		}
		replay = next
	}
	return replay, true
}

func undoMatches(t *testing.T, h *harness, group []int64, replay Auction) bool {
	before := h.state.Clone()
	if _, err := h.undo(streamer, group...); err != nil {
		// An inverse may no longer fit the current state (e.g. a re-lock above 100 % after
		// other locks were added); the log without the group would then be an invalid
		// state, so undo is right to refuse. Anything else is a bug.
		if CodeOf(err) != CodeConflict || !reflect.DeepEqual(before, h.state) {
			t.Fatalf("undo %v: %v", group, err)
		}
		return false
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

// canonical is the state up to positions: lots by number, bids and pending by id. A replay
// renumbers the events, so the latest spin's seq and the checks' runs are ignored too.
func canonical(s Auction) Auction {
	s = sortedByNumber(s)
	if s.Spin != nil {
		s.Spin.Seq = 0
	}
	for id, c := range s.Checks {
		c.Run = 0
		s.Checks[id] = c
	}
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

// --- ported from main (M0 review fixes) ------------------------------------------------------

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
	// Removing the paid bid is an explicit choice (M3: refund or remove without refund),
	// immediate and not undoable: the paid bid never comes back.
	removed := h.do(streamer, RemoveBid{LotID: h.state.Lots[0].ID, BidID: paid.Payload.(BidPlaced).Bid.ID, PaidBids: PaidAccept})
	if len(removed) != 1 || removed[0].Type != EventPaidBidsRemoved {
		t.Fatalf("removing a paid bid: %+v, want one PaidBidsRemoved", removed)
	}
	if _, err := h.undo(streamer, removed[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of PaidBidsRemoved: err = %v, want not_invertible", err)
	}
	if h.state.Lots[0].Total != 0 {
		t.Fatalf("after removal: %s", lotNames(h.state))
	}
}

// TestUndoPaidBidQueuedIsRefused covers M1 review H1: a paid bid that entered the queue from
// outside (the M3 inbox) must not be deleted by undoing its arrival — not by the streamer, and
// not by a moderator who may undo others' events and change amounts but may not delete.
func TestUndoPaidBidQueuedIsRefused(t *testing.T) {
	h := newHarness(t)
	h.addLot("A", 0)
	paid := Bid{ID: "paid-1", ParticipantID: "p-viewer", Amount: 500, Source: SourceTwitch, CreatedAt: t0}
	h.inject(BidQueued{Bid: paid, Index: 0})
	queued := h.log[len(h.log)-1]
	if _, err := Invert(queued); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("Invert(paid BidQueued): err = %v, want not_invertible", err)
	}
	undoer := Actor{Kind: ActorModerator, ID: "mod-c", Permissions: PermChangeAmounts | PermUndoOthers | PermPlaceBids}
	before := h.state.Clone()
	for _, a := range []Actor{streamer, undoer} {
		if _, err := h.undo(a, queued.Seq); CodeOf(err) != CodeNotInvertible {
			t.Fatalf("undo of a paid BidQueued by %s: err = %v, want not_invertible", a.ID, err)
		}
	}
	if !reflect.DeepEqual(before, h.state) {
		t.Fatal("refused undo changed the state")
	}
	if _, err := h.try(undoer, DeletePendingBid{BidID: paid.ID}); CodeOf(err) != CodeForbidden {
		t.Fatalf("queue.delete without Delete: err = %v, want forbidden", err)
	}

	// Once placed, its arrival has a dependent (the move); the arrival is still refused as
	// not_invertible, not answered with a dependents list to confirm (M1 review L21).
	moved := h.do(undoer, PlacePendingBid{BidID: paid.ID, LotID: h.lotByName("A").ID})
	if _, err := h.undo(streamer, queued.Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of a placed paid BidQueued: err = %v, want not_invertible", err)
	}
	if _, err := h.undo(streamer, queued.Seq, moved[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo of a paid BidQueued with its move: err = %v, want not_invertible", err)
	}
	// Undoing the placement alone returns the paid bid to the queue.
	if _, err := h.undo(undoer, moved[0].Seq); err != nil || h.state.PendingIndex(paid.ID) < 0 {
		t.Fatalf("undo of the placement: err = %v, pending %+v", err, h.state.Pending)
	}

	// A manual queue entry is undoable: by its author with Change amounts, by others only
	// with Undo others as well (ADR-0004).
	own := h.do(modA, AddPendingBid{Nickname: "v", Amount: 10})
	other := Actor{Kind: ActorModerator, ID: "mod-d", Permissions: PermChangeAmounts}
	if _, err := h.undo(other, own[0].Seq); CodeOf(err) != CodeForbidden {
		t.Fatalf("undo of another's queue.add without Undo others: err = %v, want forbidden", err)
	}
	if _, err := h.undo(modA, own[0].Seq); err != nil {
		t.Fatalf("undo of own queue.add: %v", err)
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
	if _, err := DecideUndo(s, h.log, nil, h.ctx(streamer)); CodeOf(err) != CodeEnded {
		t.Fatalf("no targets on an ended auction: err = %v, want ended", err)
	}
}

// TestUndoChecksBidLimitOnResult covers L15: the limit applies to the state after the
// whole undo, not to the steps in between.
func TestUndoChecksBidLimitOnResult(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A", Amount: 10}) // bid a
	h.do(streamer, AddLot{Name: "B"})
	lotA, lotB := h.state.Lots[0], h.state.Lots[1]
	x := h.do(streamer, AddCost{LotID: lotA.ID, Amount: 5})                // bid b, 2 bids
	y := h.do(streamer, RemoveBid{LotID: lotA.ID, BidID: lotA.Bids[0].ID}) // 1 bid
	h.do(streamer, AddCost{LotID: lotB.ID, Amount: 5})                     // 2 bids, unrelated
	rename := h.do(streamer, RenameLot{LotID: lotB.ID, Name: "B2"})        // unrelated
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
	ctx = h.ctx(streamer)
	ctx.Entitlements = Entitlements{MaxBids: 1}
	if _, err := DecideUndo(h.state, h.log, []int64{rename[0].Seq}, ctx); err != nil {
		t.Fatalf("undo that adds no bid above the limit: %v", err)
	}
}

// TestUndoChecksLotLimitOnResult is the same rule for the lot cap (M1 extension of L15).
func TestUndoChecksLotLimitOnResult(t *testing.T) {
	h := newHarness(t)
	h.ent = Entitlements{MaxLots: 2}
	a := h.addLot("A", 0)
	h.addLot("B", 0)
	del := h.do(streamer, DeleteLot{LotID: a.ID})
	c := h.do(streamer, AddLot{Name: "C"})
	// Restoring A alone would make 3 lots; together with removing C it ends at 2.
	if _, err := h.undo(streamer, del[0].Seq); CodeOf(err) != CodeLimit {
		t.Fatalf("restore over the lot cap: err = %v, want limit", err)
	}
	if _, err := h.undo(streamer, del[0].Seq, c[0].Seq); err != nil {
		t.Fatalf("net-zero lot undo at the cap: %v", err)
	}
	if len(h.state.Lots) != 2 {
		t.Fatalf("lots = %s", lotNames(h.state))
	}
}

func TestUndoRejectsBadLog(t *testing.T) {
	h := newHarness(t)
	h.do(streamer, AddLot{Name: "A"})
	h.do(streamer, AddLot{Name: "B"})
	target := []int64{h.log[1].Seq}
	noPayload := slices.Clone(h.log)
	noPayload[2].Payload = nil
	swapped := []Event{h.log[0], h.log[2], h.log[1]}
	cases := map[string][]Event{
		"event without payload": noPayload,
		"out of order":          swapped,
		"does not reach s.Seq":  h.log[:2],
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
