package auction

import (
	"errors"
	"math/rand/v2"
	"reflect"
	"testing"
)

// TestOwnUndoNeedsOnlyTheCommandsPermission is the ADR-0004 round trip for every undoable wire
// command (M1 review H2): a moderator holding exactly the command's permission can undo the
// events of their own command, and that restores the state.
func TestOwnUndoNeedsOnlyTheCommandsPermission(t *testing.T) {
	cases := []struct {
		name  string
		setup func(h *harness)
		cmd   func(h *harness) Command
	}{
		{"lot.add", nil, func(h *harness) Command { return AddLot{Name: "C"} }},
		{"lot.add with amount", nil, func(h *harness) Command { return AddLot{Name: "C", Amount: 5} }},
		{"lot.rename", nil, func(h *harness) Command { return RenameLot{LotID: h.lotByName("A").ID, Name: "Z"} }},
		{"lot.delete", nil, func(h *harness) Command { return DeleteLot{LotID: h.lotByName("A").ID} }},
		{"lot.addCost (unlocks)", nil, func(h *harness) Command { return AddCost{LotID: h.lotByName("B").ID, Amount: 9} }},
		{"lot.setAmount", nil, func(h *harness) Command { return SetLotAmount{LotID: h.lotByName("A").ID, Amount: 20} }},
		{"lot.pin", nil, func(h *harness) Command { return PinLot{LotID: h.lotByName("B").ID, Pinned: true} }},
		{"lot.lock", nil, func(h *harness) Command { return LockLot{LotID: h.lotByName("A").ID, LockedBP: ptr(1000)} }},
		{"lot.merge", nil, func(h *harness) Command {
			return MergeLots{TargetLotID: h.lotByName("B").ID, SourceLotIDs: []string{h.lotByName("A").ID}}
		}},
		{"lots.clear", nil, func(h *harness) Command { return ClearLots{} }},
		{"lots.replace replace", nil, func(h *harness) Command {
			return ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "S", Amount: 3}}}
		}},
		{"lots.replace append", nil, func(h *harness) Command {
			return ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "S", Amount: 3}}}
		}},
		{"bid.remove", nil, func(h *harness) Command {
			a := h.lotByName("A")
			return RemoveBid{LotID: a.ID, BidID: a.Bids[0].ID}
		}},
		{"queue.add", nil, func(h *harness) Command { return AddPendingBid{Nickname: "n", Amount: 4} }},
		{"queue.place", nil, func(h *harness) Command {
			return PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: h.lotByName("B").ID}
		}},
		{"queue.createLot", nil, func(h *harness) Command { return CreateLotFromBid{BidID: h.state.Pending[0].ID, Name: "N"} }},
		{"queue.split", nil, func(h *harness) Command {
			return SplitBid{BidID: h.state.Pending[0].ID, Parts: []SplitPart{
				{LotID: h.lotByName("A").ID, Amount: 3}, {LotID: h.lotByName("B").ID, Amount: 4}}}
		}},
		{"queue.delete", nil, func(h *harness) Command { return DeletePendingBid{BidID: h.state.Pending[0].ID} }},
		{"timer.start", nil, func(h *harness) Command { return StartTimer{} }},
		{"timer.pause", func(h *harness) { h.do(streamer, StartTimer{}) }, func(h *harness) Command { return PauseTimer{} }},
		{"timer.reset", func(h *harness) { h.do(streamer, StartTimer{}) }, func(h *harness) Command { return ResetTimer{} }},
		{"timer.add", nil, func(h *harness) Command { return AddTime{DeltaMs: 1_000} }},
		{"timer.set", nil, func(h *harness) Command { return SetTime{RemainingMs: 5_000} }},
		{"auction.rename", nil, func(h *harness) Command { return RenameAuction{Name: "Other"} }},
		{"auction.setType", nil, func(h *harness) Command { return SetAuctionType{Type: "movies"} }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := boardWithQueueBids(t)
			if c.setup != nil {
				c.setup(h)
			}
			cmd := c.cmd(h)
			mod := Actor{Kind: ActorModerator, ID: "mod-x", Permissions: cmd.permission()}
			before := h.state.Clone()
			events := h.do(mod, cmd)
			if len(events) == 0 {
				t.Fatal("the command produced no events")
			}
			seqs := make([]int64, len(events))
			for i, e := range events {
				seqs[i] = e.Seq
			}
			undoAt := h.now
			if _, err := h.undo(mod, seqs...); err != nil {
				t.Fatalf("undoing own %s with %s: %v", c.name, mod.Permissions, err)
			}
			before.Timer = restorable(before.Timer, undoAt)
			if !reflect.DeepEqual(normalize(before), normalize(h.state)) {
				t.Fatalf("undo did not restore the state\n got %+v\nwant %+v", normalize(h.state), normalize(before))
			}
		})
	}
}

// TestUndoPermissionFollowsTheOriginalCommand covers the three M1 review H2 cases and the
// LotAdded ambiguity: the permission is that of the command, read from the payload (and for
// LotAdded from the event after it), not a fixed one per event type.
func TestUndoPermissionFollowsTheOriginalCommand(t *testing.T) {
	h := boardWithQueueBids(t)
	other := func(p Permission) Actor {
		return Actor{Kind: ActorModerator, ID: "mod-y", Permissions: p | PermUndoOthers}
	}

	// queue.createLot: Place bids, not Edit lots (case 1).
	created := h.do(streamer, CreateLotFromBid{BidID: h.state.Pending[0].ID, Name: "N"})
	if need, _ := undoPermission(created[0], &created[1]); need != PermPlaceBids {
		t.Errorf("LotAdded of queue.createLot needs %s, want placeBids", need)
	}
	// lot.add: Edit lots, also when a queue.place into the new lot follows later.
	h.do(streamer, AddPendingBid{Nickname: "x", Amount: 2})
	added := h.do(streamer, AddLot{Name: "L"})
	placed := h.do(streamer, PlacePendingBid{BidID: h.state.Pending[0].ID, LotID: added[0].Payload.(LotAdded).Lot.ID})
	if need, _ := undoPermission(added[0], &placed[0]); need != PermEditLots {
		t.Errorf("LotAdded of lot.add followed by queue.place needs %s, want editLots", need)
	}
	if need, _ := undoPermission(added[0], nil); need != PermEditLots {
		t.Errorf("LotAdded of lot.add as the last event needs %s, want editLots", need)
	}
	if _, err := h.undo(other(PermPlaceBids), added[0].Seq, placed[0].Seq); CodeOf(err) != CodeForbidden {
		t.Errorf("undo of lot.add with place bids only: err = %v, want forbidden", err)
	}
	if _, err := h.undo(other(PermPlaceBids), created[0].Seq, created[1].Seq); err != nil {
		t.Errorf("undo of queue.createLot with place bids: %v", err)
	}

	// lots.replace{append}: Edit lots + Change amounts, not Delete (case 2).
	appended := h.do(streamer, ReplaceLots{Mode: ReplaceModeAppend, Reason: ReplaceReasonImport, Lots: []SavedLot{{Name: "S", Amount: 3}}})
	if _, err := h.undo(other(PermDelete), appended[0].Seq); CodeOf(err) != CodeForbidden {
		t.Errorf("undo of an append with delete only: err = %v, want forbidden", err)
	}
	if _, err := h.undo(other(PermEditLots|PermChangeAmounts), appended[0].Seq); err != nil {
		t.Errorf("undo of an append with edit lots + change amounts: %v", err)
	}

	// lots.replace{replace}: all three, not Delete alone (case 3).
	replaced := h.do(streamer, ReplaceLots{Mode: ReplaceModeReplace, Reason: ReplaceReasonLoad, Lots: []SavedLot{{Name: "R", Amount: 3}}})
	for _, p := range []Permission{PermDelete, PermEditLots | PermChangeAmounts, PermDelete | PermEditLots} {
		if _, err := h.undo(other(p), replaced[0].Seq); CodeOf(err) != CodeForbidden {
			t.Errorf("undo of a replace with %s: err = %v, want forbidden", p, err)
		}
	}
	if _, err := h.undo(other(PermEditLots|PermChangeAmounts|PermDelete), replaced[0].Seq); err != nil {
		t.Errorf("undo of a replace with all three: %v", err)
	}

	// lots.clear: Delete.
	cleared := h.do(streamer, ClearLots{})
	if _, err := h.undo(other(PermEditLots|PermChangeAmounts), cleared[0].Seq); CodeOf(err) != CodeForbidden {
		t.Errorf("undo of a clear without delete: err = %v, want forbidden", err)
	}
	if _, err := h.undo(other(PermDelete), cleared[0].Seq); err != nil {
		t.Errorf("undo of a clear with delete: %v", err)
	}
}

func TestPermissionString(t *testing.T) {
	if s := (PermEditLots | PermChangeAmounts).String(); s != "editLots+changeAmounts" {
		t.Errorf("String = %q", s)
	}
	if s := Permission(0).String(); s != "none" {
		t.Errorf("String(0) = %q", s)
	}
	if len(permissionNames) != int(bitsOf(AllPermissions)) {
		t.Errorf("%d permission names for %d permissions", len(permissionNames), bitsOf(AllPermissions))
	}
}

func bitsOf(p Permission) int {
	n := 0
	for ; p != 0; p &= p - 1 {
		n++
	}
	return n
}

// TestDependentsAreCheckedBeforeAsking: a client is not asked to confirm dependents that the
// same undo would then refuse (fix review of L21).
func TestDependentsAreCheckedBeforeAsking(t *testing.T) {
	h := newHarness(t)
	added := h.do(modA, AddLot{Name: "L"})
	lot := added[0].Payload.(LotAdded).Lot
	h.do(streamer, RenameLot{LotID: lot.ID, Name: "M"}) // someone else's dependent
	if _, err := h.undo(modA, added[0].Seq); CodeOf(err) != CodeForbidden {
		t.Fatalf("undo with a dependent modA may not undo: err = %v, want forbidden", err)
	}
	var dep *DependentsError
	if _, err := h.undo(streamer, added[0].Seq); !errors.As(err, &dep) {
		t.Fatalf("undo with an allowed dependent: err = %v, want dependents", err)
	}

	h.placePaid(rand.New(rand.NewPCG(2, 2)), lot.ID) // a dependent nobody may undo
	if _, err := h.undo(streamer, added[0].Seq); CodeOf(err) != CodeNotInvertible {
		t.Fatalf("undo with a paid arrival as dependent: err = %v, want not_invertible", err)
	}
}
