package auction

import (
	"slices"
)

// Apply returns s with e applied, leaving s untouched. It is the replay function: given the
// same events it always produces the same state.
func Apply(s Auction, e Event) (Auction, error) {
	out := s.Clone()
	if err := out.ApplyInPlace(e); err != nil {
		return s, err
	}
	return out, nil
}

// ApplyInPlace applies e to a state the caller owns (the actor's live state). On error the
// state may be partly changed and must be discarded (reloaded).
func (a *Auction) ApplyInPlace(e Event) error {
	if e.Seq != a.Seq+1 {
		return errorf(CodeConflict, "event seq %d does not follow %d", e.Seq, a.Seq)
	}
	if err := a.apply(e); err != nil {
		return err
	}
	a.Seq = e.Seq
	return nil
}

func (a *Auction) apply(e Event) error {
	switch p := e.Payload.(type) {
	case AuctionCreated:
		if a.Seq != 0 {
			return errorf(CodeConflict, "auction already created")
		}
		*a = Auction{
			ID: p.ID, StreamerID: p.StreamerID, Name: p.Name, Type: p.Type, TypeLabel: p.TypeLabel,
			Status: StatusLive, CreatedAt: p.CreatedAt, Timer: p.Timer, NextLotNumber: 1,
			Lots: []Lot{}, Pending: []Bid{},
		}
	case AuctionRenamed:
		a.Name = p.To
	case AuctionTypeChanged:
		a.Type, a.TypeLabel = p.To.Type, p.To.TypeLabel

	case LotAdded:
		return a.insertLot(p.Lot, p.Index, false)
	case LotRestored:
		return a.insertLot(p.Lot, p.Index, true)
	case LotRenamed:
		lot, err := a.lotPtr(p.LotID)
		if err != nil {
			return err
		}
		lot.Name = p.To
	case LotPinned:
		lot, err := a.lotPtr(p.LotID)
		if err != nil {
			return err
		}
		lot.Pinned = p.To
	case LotLockChanged:
		lot, err := a.lotPtr(p.LotID)
		if err != nil {
			return err
		}
		lot.LockedBP = cloneBP(p.ToBP)
	case LotDeleted:
		return a.removeLot(p.Lot.ID, toSet(p.ReturnedBidIDs))

	case BidPlaced:
		lot, err := a.lotPtr(p.LotID)
		if err != nil {
			return err
		}
		pos := len(lot.Bids)
		if p.Position != nil {
			pos = *p.Position
		}
		lot.insertBid(cloneBid(p.Bid), pos)
		a.BidCount++
	case BidRemoved:
		bids, lot, err := a.list(p.LotID)
		if err != nil {
			return err
		}
		j := bidIndex(*bids, p.Bid.ID)
		if j < 0 {
			return errorf(CodeNotFound, "bid %s", p.Bid.ID)
		}
		b := (*bids)[j]
		*bids = slices.Delete(*bids, j, j+1)
		if lot != nil {
			lot.Total -= b.Amount
		}
		a.BidCount--
	case BidQueued:
		if a.PendingIndex(p.Bid.ID) >= 0 {
			return errorf(CodeConflict, "bid %s already pending", p.Bid.ID)
		}
		a.Pending = slices.Insert(a.Pending, clamp(p.Index, len(a.Pending)), cloneBid(p.Bid))
		a.BidCount++
	case BidMoved:
		return a.moveBid(p)

	case BidSplit:
		j := a.PendingIndex(p.Source.ID)
		if j < 0 {
			return errorf(CodeNotFound, "pending bid %s", p.Source.ID)
		}
		a.Pending = slices.Delete(a.Pending, j, j+1)
		for _, part := range p.Parts {
			lot, err := a.lotPtr(part.LotID)
			if err != nil {
				return err
			}
			lot.insertBid(cloneBid(part.Bid), len(lot.Bids))
		}
		a.BidCount += len(p.Parts) - 1
	case SplitReverted:
		for _, part := range p.Parts {
			lot, err := a.lotPtr(part.LotID)
			if err != nil {
				return err
			}
			j := bidIndex(lot.Bids, part.Bid.ID)
			if j < 0 {
				return errorf(CodeNotFound, "bid %s in lot %s", part.Bid.ID, part.LotID)
			}
			lot.Total -= lot.Bids[j].Amount
			lot.Bids = slices.Delete(lot.Bids, j, j+1)
		}
		a.Pending = slices.Insert(a.Pending, clamp(p.SourceIndex, len(a.Pending)), cloneBid(p.Source))
		a.BidCount -= len(p.Parts) - 1

	case LotsMerged:
		return a.merge(p)
	case MergeReverted:
		return a.unmerge(LotsMerged(p))

	case LotsReplaced:
		returned := toSet(p.ReturnedBidIDs)
		for _, l := range p.Removed {
			if err := a.removeLot(l.ID, returned); err != nil {
				return err
			}
		}
		for _, l := range p.Added {
			if err := a.insertLot(l, len(a.Lots), true); err != nil {
				return err
			}
		}

	case TimerChanged:
		a.Timer = p.To
	case TimerEnded:
		a.Timer = p.To
	case AuctionEnded:
		w := p.Winner
		a.Status, a.EndedAt, a.Winner, a.Timer = StatusEnded, e.At, &w, p.TimerTo

	case UndoApplied:
		// A marker; the inverse changes are separate events.

	default:
		return errorf(CodeInvalid, "cannot apply payload %T", e.Payload)
	}
	return nil
}

func (a *Auction) lotPtr(id string) (*Lot, error) {
	i := a.LotIndex(id)
	if i < 0 {
		return nil, errorf(CodeNotFound, "lot %s", id)
	}
	return &a.Lots[i], nil
}

// list returns the bid list of a lot, or of the pending queue when lotID is "".
func (a *Auction) list(lotID string) (*[]Bid, *Lot, error) {
	if lotID == "" {
		return &a.Pending, nil, nil
	}
	lot, err := a.lotPtr(lotID)
	if err != nil {
		return nil, nil, err
	}
	return &lot.Bids, lot, nil
}

func (l *Lot) insertBid(b Bid, pos int) {
	l.Bids = slices.Insert(l.Bids, clamp(pos, len(l.Bids)), b)
	l.Total += b.Amount
}

// insertLot adds a lot with its bids at index. With fromPending, bids found in the pending
// queue are taken out of it and only the others count as new records (restore, replace);
// otherwise every bid is new. One pass over the queue keeps this linear for big lots.
func (a *Auction) insertLot(l Lot, index int, fromPending bool) error {
	if a.LotIndex(l.ID) >= 0 {
		return errorf(CodeConflict, "lot %s already exists", l.ID)
	}
	lot := l.clone()
	if lot.Bids == nil {
		lot.Bids = []Bid{}
	}
	lot.Total = lot.Sum()
	added := len(lot.Bids)
	if fromPending && len(lot.Bids) > 0 && len(a.Pending) > 0 {
		ids := toSet(bidIDs(lot.Bids))
		before := len(a.Pending)
		a.Pending = slices.DeleteFunc(a.Pending, func(b Bid) bool { return ids[b.ID] })
		added -= before - len(a.Pending)
	}
	a.BidCount += added
	a.Lots = slices.Insert(a.Lots, clamp(index, len(a.Lots)), lot)
	a.NextLotNumber = max(a.NextLotNumber, lot.Number+1)
	return nil
}

// removeLot deletes a lot; bids in returned go to the end of the pending queue, the others
// are discarded.
func (a *Auction) removeLot(id string, returned map[string]bool) error {
	i := a.LotIndex(id)
	if i < 0 {
		return errorf(CodeNotFound, "lot %s", id)
	}
	for _, b := range a.Lots[i].Bids {
		if returned[b.ID] {
			b.PlacedBy = "" // pending bids are not placed by anyone
			a.Pending = append(a.Pending, b)
		} else {
			a.BidCount--
		}
	}
	a.Lots = slices.Delete(a.Lots, i, i+1)
	return nil
}

func (a *Auction) moveBid(p BidMoved) error {
	from, fromLot, err := a.list(p.From.LotID)
	if err != nil {
		return err
	}
	if p.From.Index < 0 || p.From.Index >= len(*from) || (*from)[p.From.Index].ID != p.BidID {
		return errorf(CodeConflict, "bid %s is not at %s[%d]", p.BidID, whereName(p.From.LotID), p.From.Index)
	}
	b := (*from)[p.From.Index]
	*from = slices.Delete(*from, p.From.Index, p.From.Index+1)
	if fromLot != nil {
		fromLot.Total -= b.Amount
	}
	to, toLot, err := a.list(p.To.LotID)
	if err != nil {
		return err
	}
	b.PlacedBy = p.PlacedByTo
	*to = slices.Insert(*to, clamp(p.To.Index, len(*to)), b)
	if toLot != nil {
		toLot.Total += b.Amount
	}
	return nil
}

func (a *Auction) merge(p LotsMerged) error {
	if a.LotIndex(p.TargetLotID) < 0 {
		return errorf(CodeNotFound, "lot %s", p.TargetLotID)
	}
	var moved []Bid
	for _, src := range p.Sources {
		i := a.LotIndex(src.Lot.ID)
		if i < 0 {
			return errorf(CodeNotFound, "lot %s", src.Lot.ID)
		}
		moved = append(moved, a.Lots[i].Bids...)
		a.Lots = slices.Delete(a.Lots, i, i+1)
	}
	target, err := a.lotPtr(p.TargetLotID)
	if err != nil {
		return err
	}
	for _, b := range moved {
		target.insertBid(b, len(target.Bids))
	}
	return nil
}

func (a *Auction) unmerge(p LotsMerged) error {
	target, err := a.lotPtr(p.TargetLotID)
	if err != nil {
		return err
	}
	moved := toSet(p.MovedBidIDs)
	kept := target.Bids[:0:0]
	for _, b := range target.Bids {
		if moved[b.ID] {
			target.Total -= b.Amount
		} else {
			kept = append(kept, b)
		}
	}
	target.Bids = kept
	for _, src := range p.Sources {
		if a.LotIndex(src.Lot.ID) >= 0 {
			return errorf(CodeConflict, "lot %s already exists", src.Lot.ID)
		}
		lot := src.Lot.clone()
		if lot.Bids == nil {
			lot.Bids = []Bid{}
		}
		lot.Total = lot.Sum()
		a.Lots = slices.Insert(a.Lots, clamp(src.Index, len(a.Lots)), lot)
		a.NextLotNumber = max(a.NextLotNumber, lot.Number+1)
	}
	return nil
}

func whereName(lotID string) string {
	if lotID == "" {
		return pendingWhere
	}
	return "lot " + lotID
}

func toSet(ids []string) map[string]bool {
	out := make(map[string]bool, len(ids))
	for _, id := range ids {
		out[id] = true
	}
	return out
}

func clamp(i, n int) int {
	return max(0, min(i, n))
}
