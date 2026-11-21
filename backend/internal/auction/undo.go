package auction

import "slices"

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
		return []Command{restoreLot{Lot: p.Lot, Index: p.Index, Returned: p.ReturnedBidIDs}}, nil
	case LotRestored:
		return []Command{DeleteLot{LotID: p.Lot.ID}}, nil
	case LotPinned:
		return []Command{PinLot{LotID: p.LotID, Pinned: p.From}}, nil
	case LotLockChanged:
		return []Command{restoreLock{LotID: p.LotID, LockedBP: cloneBP(p.FromBP)}}, nil
	case BidPlaced:
		return []Command{RemoveBid{LotID: p.LotID, BidID: p.Bid.ID}}, nil
	case BidRemoved:
		if p.LotID == "" {
			return []Command{requeueBid{Bid: p.Bid, Index: p.Index}}, nil
		}
		return []Command{placeBidAt{LotID: p.LotID, Bid: p.Bid, Index: p.Index}}, nil
	case BidQueued:
		return []Command{removeQueued{BidID: p.Bid.ID}}, nil
	case BidMoved:
		return []Command{moveBid{BidID: p.BidID, To: p.From, PlacedBy: p.PlacedByFrom}}, nil
	case BidSplit:
		return []Command{unsplit{Split: p}}, nil
	case LotsMerged:
		return []Command{unmerge{Merge: p}}, nil
	case LotsReplaced:
		ids := make([]string, len(p.Added))
		for i, l := range p.Added {
			ids[i] = l.ID
		}
		return []Command{replaceLots{RemoveIDs: ids, Add: p.Removed}}, nil
	case TimerChanged:
		return []Command{restoreTimer{To: p.From}}, nil
	}
	return nil, errorf(CodeNotInvertible, "%s cannot be undone", e.Type)
}

// Dependents returns the events in log that must be undone together with targets: later
// events, not yet undone, whose touched entities overlap the targets' (transitively).
// log must be in seq order and contain every target and everything after the first one.
func Dependents(log []Event, targets []int64) []int64 {
	if len(targets) == 0 {
		return nil
	}
	undone := undoneSeqs(log)
	first := slices.Min(targets)
	touched := map[EntityRef]bool{}
	var deps []int64
	for _, e := range log {
		if e.Seq < first || undone[e.Seq] || e.Type == EventUndoApplied || e.Causation != 0 || isFact(e.Type) {
			continue
		}
		isTarget := slices.Contains(targets, e.Seq)
		if !isTarget && !overlaps(e.Touches(), touched) {
			continue
		}
		if !isTarget {
			deps = append(deps, e.Seq)
		}
		for _, r := range e.Touches() {
			touched[r] = true
		}
	}
	return deps
}

// DecideUndo produces the events that undo targets (and nothing else) against state s.
// If later events depend on the targets, it returns a *DependentsError listing them; the
// client confirms and sends the union. The inverses are decided in reverse seq order
// against the current state, so an undo that no longer fits fails with an explanation.
func DecideUndo(s Auction, log []Event, targets []int64, ctx DecideContext) ([]Event, error) {
	if len(targets) == 0 {
		return nil, errorf(CodeInvalid, "nothing to undo")
	}
	ctx = ctx.normalized()
	if s.Status != StatusLive {
		return nil, errorf(CodeEnded, "auction %s is %s", s.ID, s.Status)
	}
	targets = slices.Clone(targets)
	slices.Sort(targets)
	targets = slices.Compact(targets)

	bySeq := make(map[int64]Event, len(log))
	for _, e := range log {
		bySeq[e.Seq] = e
	}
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
		if err := canUndo(e, ctx.Actor); err != nil {
			return nil, err
		}
	}

	var missing []int64
	for _, d := range Dependents(log, targets) {
		if !slices.Contains(targets, d) {
			missing = append(missing, d)
		}
	}
	if len(missing) > 0 {
		return nil, &DependentsError{Seqs: missing}
	}
	for _, e := range log {
		if e.Seq > targets[0] && IsFinal(e.Type) {
			return nil, errorf(CodeNotInvertible, "event %d (%s) is final; nothing before it can be undone", e.Seq, e.Type)
		}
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
	out = append(out, newEvent(scratch.Seq+1, UndoApplied{Targets: targets}, ctx))
	return out, nil
}

// canUndo applies ADR-0004: undoing your own event needs the original permission; undoing
// someone else's also needs Undo others.
func canUndo(e Event, actor Actor) error {
	need, ok := eventPermission[e.Type]
	if !ok {
		return errorf(CodeNotInvertible, "%s cannot be undone", e.Type)
	}
	if e.Actor.Kind != actor.Kind || e.Actor.ID != actor.ID {
		need |= PermUndoOthers
	}
	if !actor.Permissions.Has(need) {
		return errorf(CodeForbidden, "undoing event %d needs permission %b", e.Seq, need)
	}
	return nil
}

// isFact reports system facts that cannot be undone but do not block undo of other events
// either (ADR-0004, revised 2026-11-21): they are never dependents.
func isFact(t EventType) bool {
	return t == EventAuctionCreated || t == EventTimerEnded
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
