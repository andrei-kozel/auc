package auction

import (
	"fmt"
	"slices"
)

// Invert returns the commands that reverse e. Events that cannot be reversed return
// CodeNotInvertible: final events (AuctionEnded) block undo across them, system facts
// (AuctionCreated, TimerEnded) do not; undo-only events are never targets (ADR-0004,
// revised 2026-11-21).
func Invert(e Event) ([]Command, error) {
	switch p := e.Payload.(type) {
	case AuctionRenamed:
		return []Command{RenameAuction{Name: p.From}}, nil
	case AuctionTypeChanged:
		return []Command{SetAuctionType{Type: p.From.Type, TypeLabel: p.From.TypeLabel}}, nil
	case LotAdded:
		return []Command{DeleteLot{LotID: p.Lot.ID}}, nil
	case LotRenamed:
		return []Command{RenameLot{LotID: p.LotID, Name: p.From}}, nil
	case LotDeleted:
		if p.PaidRemoved {
			return nil, errorf(CodeNotInvertible, "%s that removed paid bids cannot be undone", e.Type)
		}
		return []Command{restoreLot{Lot: p.Lot, Index: p.Index, Returned: p.ReturnedBidIDs}}, nil
	case LotPinned:
		return []Command{PinLot{LotID: p.LotID, Pinned: p.From}}, nil
	case LotLockChanged:
		return []Command{restoreLock{LotID: p.LotID, LockedBP: cloneBP(p.FromBP)}}, nil
	case BidPlaced:
		// Only manual bids are placed by a command (lot.add, lot.addCost, lot.setAmount);
		// paid bids reach a lot through the queue (BidMoved) or, from M3, from outside.
		// Removing a paid bid as an "undo" would destroy it, so it is refused (M0 review H9).
		if p.Bid.Source != SourceManual {
			return nil, errorf(CodeNotInvertible, "%s of a %s bid cannot be undone", e.Type, p.Bid.Source)
		}
		return []Command{RemoveBid{LotID: p.LotID, BidID: p.Bid.ID}}, nil
	case BidRemoved:
		if p.LotID == "" {
			return []Command{requeueBid{Bid: p.Bid, Index: p.Index, Check: p.Check}}, nil
		}
		return []Command{placeBidAt{LotID: p.LotID, Bid: p.Bid, Index: p.Index, Check: p.Check}}, nil
	case BidQueued:
		// Only queue.add queues a bid by command; a paid bid enters the queue from outside
		// (the M3 inbox). Undoing its arrival would delete it without the Delete permission
		// and lose the payment (ADR-0004 "bids are never lost"; M1 review H1). It leaves the
		// queue only by being placed, split or deleted (queue.delete).
		if p.Bid.Source != SourceManual {
			return nil, errorf(CodeNotInvertible, "%s of a %s bid cannot be undone", e.Type, p.Bid.Source)
		}
		return []Command{removeQueued{BidID: p.Bid.ID}}, nil
	case BidMoved:
		return []Command{moveBid{BidID: p.BidID, To: p.From, PlacedBy: p.PlacedByFrom}}, nil
	case BidSplit:
		return []Command{unsplit{Split: p}}, nil
	case LotsMerged:
		return []Command{unmerge{Merge: p}}, nil
	case LotsReplaced:
		if p.PaidRemoved {
			return nil, errorf(CodeNotInvertible, "%s that removed paid bids cannot be undone", e.Type)
		}
		ids := make([]string, len(p.Added))
		for i, l := range p.Added {
			ids[i] = l.ID
		}
		return []Command{replaceLots{RemoveIDs: ids, Add: p.Removed}}, nil
	case TimerChanged:
		return []Command{restoreTimer{To: p.From}}, nil
	case CheckStarted:
		return []Command{restoreCheck{InboxID: p.InboxID, To: p.From}}, nil
	case CheckChanged:
		return []Command{restoreCheck{InboxID: p.InboxID, To: p.From}}, nil
	case RolledBack:
		return []Command{unrollback{Rollback: p}}, nil
	}
	return nil, errorf(CodeNotInvertible, "%s cannot be undone", e.Type)
}

// Dependents returns the events in log that must be undone together with targets: later
// events, not yet undone, whose footprint overlaps the targets' (transitively; m4-design
// §4.3). log must be gap-free in seq order and contain every target and everything after the
// first one; a log with a gap, a seq out of order or an event without payload is an error
// (M0 review L18).
func Dependents(log []Event, targets []int64) ([]int64, error) {
	if err := checkLog(log); err != nil {
		return nil, err
	}
	return dependents(log, targets), nil
}

// dependents scans the log from the earliest target in seq order. Undone events, undo
// markers, inverse events (Causation != 0) and facts are skipped. An event that is not a
// target is a dependent iff its footprint meets W, the union of the targets' footprints and
// those of the dependents found so far; W grows as it goes, so a dependent of a dependent is
// one too (m4-design §4.3).
func dependents(log []Event, targets []int64) []int64 {
	if len(targets) == 0 {
		return nil
	}
	undone := undoneSeqs(log)
	first := slices.Min(targets)
	written := map[EntityRef]bool{}
	var deps []int64
	for _, e := range log {
		if e.Seq < first || undone[e.Seq] || e.Type == EventUndoApplied || e.Causation != 0 || isFact(e.Type) {
			continue
		}
		fp := footprint(e)
		isTarget := slices.Contains(targets, e.Seq)
		if !isTarget && !overlaps(fp, written) {
			continue
		}
		if !isTarget {
			deps = append(deps, e.Seq)
		}
		for _, r := range fp {
			written[r] = true
		}
	}
	return deps
}

// DecideUndo produces the events that undo targets (and nothing else) against state s.
// If later events depend on the targets, it returns a *DependentsError listing them; the
// client confirms and sends the union. The inverses are decided in reverse seq order
// against the current state, so an undo that no longer fits fails with an explanation.
func DecideUndo(s Auction, log []Event, targets []int64, ctx DecideContext) ([]Event, error) {
	if s.Status != StatusLive {
		return nil, errorf(CodeEnded, "auction %s is %s", s.ID, s.Status)
	}
	if len(targets) == 0 {
		return nil, errorf(CodeInvalid, "nothing to undo")
	}
	if err := checkLog(log); err != nil {
		return nil, err
	}
	if len(log) > 0 && log[len(log)-1].Seq != s.Seq {
		return nil, errorf(CodeInvalid, "log ends at seq %d, state is at %d", log[len(log)-1].Seq, s.Seq)
	}
	ctx = ctx.normalized()
	targets = slices.Clone(targets)
	slices.Sort(targets)
	targets = slices.Compact(targets)

	bySeq := make(map[int64]Event, len(log))
	for _, e := range log {
		bySeq[e.Seq] = e
	}
	// Order of refusals: what can never be undone (not_invertible) before what this actor may
	// not undo (forbidden) before what must be undone together (dependents), so a client is
	// never asked to confirm dependents of an undo that would fail anyway (M1 review L21) and
	// a paid bid's arrival is not_invertible for everyone (M1 review H1).
	undone := undoneSeqs(log)
	for _, seq := range targets {
		e, ok := bySeq[seq]
		switch {
		case !ok:
			return nil, errorf(CodeNotFound, "event %d", seq)
		case undone[seq]:
			return nil, errorf(CodeConflict, "event %d is already undone", seq)
		case e.Causation != 0:
			return nil, errorf(CodeNotInvertible, "event %d is part of an undo", seq)
		}
		if err := checkNotRolledBack(log, undone, targets, seq); err != nil { // m4-design §4.3, §4.4
			return nil, err
		}
		if _, err := Invert(e); err != nil {
			return nil, err
		}
	}
	for _, e := range log {
		if e.Seq > targets[0] && IsFinal(e.Type) {
			return nil, errorf(CodeNotInvertible, "event %d (%s) is final; nothing before it can be undone", e.Seq, e.Type)
		}
	}
	canUndoSeq := func(seq int64) error {
		var next *Event
		if e, ok := bySeq[seq+1]; ok {
			next = &e
		}
		return canUndo(bySeq[seq], next, ctx.Actor)
	}
	for _, seq := range targets {
		if err := canUndoSeq(seq); err != nil {
			return nil, err
		}
	}

	var missing []int64
	for _, d := range dependents(log, targets) {
		if !slices.Contains(targets, d) {
			missing = append(missing, d)
		}
	}
	// The dependents are checked like targets before the client is asked to confirm them:
	// confirming would only meet the same refusal. A PaidBidsRemoved among them makes the undo
	// not_invertible: a refunded or removed paid bid never comes back (m4-design §4.3).
	// Check rollback coverage against the proposed union so a covering rollback already in
	// missing is still allowed through.
	proposed := append(slices.Clone(targets), missing...)
	for _, d := range missing {
		if err := checkNotRolledBack(log, undone, proposed, d); err != nil {
			return nil, err
		}
		if _, err := Invert(bySeq[d]); err != nil {
			return nil, err
		}
		if err := canUndoSeq(d); err != nil {
			return nil, err
		}
	}
	// Checked after the dependents themselves: a refused dependent (a refund among them,
	// another person's action) is refused whatever the count, and rollback is offered only
	// for an undo that is merely too big.
	if n := len(targets) + len(missing); n > MaxUndoTargets {
		return nil, &Error{
			Code: CodeTooManyDependents, Seq: targets[0],
			Msg: fmt.Sprintf("undoing event %d takes %d events back, more than %d; roll back to before it instead",
				targets[0], n, MaxUndoTargets),
		}
	}
	if len(missing) > 0 {
		return nil, &DependentsError{Seqs: missing}
	}

	scratch := s.Clone()
	var out []Event
	for _, seq := range slices.Backward(targets) {
		cmds, err := Invert(bySeq[seq])
		if err != nil {
			return nil, err
		}
		for _, cmd := range cmds {
			events, err := decide(scratch, cmd, ctx, false)
			if CodeOf(err) == CodePaidChoiceRequired {
				// No inverse removes a paid bid (I6). Unreachable: a paid bid in a lot an undo
				// deletes got there by a later move, a dependent undone first.
				return nil, errorf(CodeConflict, "undoing event %d would remove paid bids", seq)
			}
			if err != nil {
				return nil, err
			}
			for _, e := range events {
				e.Causation = seq
				if err := scratch.ApplyInPlace(e); err != nil {
					return nil, err
				}
				out = append(out, e)
			}
		}
	}
	// Caps are checked once on the result (M0 review L15): an undo may pass through a state
	// above a cap (restore a lot, then delete another), and one that adds no bids or lots is
	// never refused, even when a plan change left the auction above its cap.
	if limit := ctx.Entitlements.maxBids(); scratch.BidCount > limit && scratch.BidCount > s.BidCount {
		return nil, limitError(LimitBids, "undo would take the auction above its limit of %d bids", limit)
	}
	if limit := ctx.Entitlements.maxLots(); len(scratch.Lots) > limit && len(scratch.Lots) > len(s.Lots) {
		return nil, limitError(LimitLots, "undo would take the auction above its limit of %d lots", limit)
	}
	out = append(out, newEvent(scratch.Seq+1, UndoApplied{Targets: targets}, ctx))
	return out, nil
}

// canUndo applies ADR-0004: undoing your own event needs the permission of the original
// action (undoPermission); undoing someone else's also needs Undo others. DecideUndo has
// checked that e is invertible. next is the event after e in the log, or nil.
func canUndo(e Event, next *Event, actor Actor) error {
	need, ok := undoPermission(e, next)
	if !ok {
		return errorf(CodeNotInvertible, "%s cannot be undone", e.Type)
	}
	if e.Actor.Kind != actor.Kind || e.Actor.ID != actor.ID {
		need |= PermUndoOthers
	}
	if !actor.Permissions.Has(need) {
		return errorf(CodeForbidden, "undoing event %d needs the permissions %s", e.Seq, need&^actor.Permissions)
	}
	return nil
}

// isFact reports facts that cannot be undone but do not block undo of other events either
// (ADR-0004, revised 2026-11-21, for M2 and for M6): they are never dependents. WheelSpun touches
// only the wheel, so it could not be one anyway; listing it keeps that true if it ever
// touches more.
func isFact(t EventType) bool {
	return t == EventAuctionCreated || t == EventTimerEnded || t == EventWheelSpun || t == EventBidChecked ||
		t == EventWheelGameStarted || t == EventWheelGameCancelled || t == EventWheelLotExcluded || t == EventWheelSealed
}

// checkLog verifies that log is gap-free, in seq order and that every event has a payload.
func checkLog(log []Event) error {
	for i, e := range log {
		if e.Seq < 1 {
			return errorf(CodeInvalid, "log event has seq %d", e.Seq)
		}
		if e.Payload == nil {
			return errorf(CodeInvalid, "log event %d has no payload", e.Seq)
		}
		if i > 0 && e.Seq != log[i-1].Seq+1 {
			return errorf(CodeInvalid, "log seq %d follows %d", e.Seq, log[i-1].Seq)
		}
	}
	return nil
}

func undoneSeqs(log []Event) map[int64]bool {
	out := map[int64]bool{}
	for _, e := range log {
		if u, ok := e.Payload.(UndoApplied); ok {
			for _, t := range u.Targets {
				out[t] = true
			}
		}
	}
	return out
}

func overlaps(refs []EntityRef, set map[EntityRef]bool) bool {
	return slices.ContainsFunc(refs, func(r EntityRef) bool { return set[r] })
}
