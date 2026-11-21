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

// ApplyInPlace applies e to a state the caller owns (the actor's scratch copy). On error the
// state may be partly changed and must be discarded.
func (a *Auction) ApplyInPlace(e Event) error {
	if e.Seq != a.Seq+1 {
		return errorf(CodeConflict, "event seq %d does not follow %d", e.Seq, a.Seq)
	}
	switch p := e.Payload.(type) {
	case LotAdded:
		if a.LotIndex(p.Lot.ID) >= 0 {
			return errorf(CodeConflict, "lot %s already exists", p.Lot.ID)
		}
		lot := p.Lot.clone()
		if lot.Bids == nil {
			lot.Bids = []Bid{}
		}
		lot.Total = lot.Sum()
		a.Lots = slices.Insert(a.Lots, clamp(p.Index, len(a.Lots)), lot)
		a.BidCount += len(lot.Bids)
		a.NextLotNumber = max(a.NextLotNumber, lot.Number+1)

	case LotRenamed:
		i := a.LotIndex(p.LotID)
		if i < 0 {
			return errorf(CodeNotFound, "lot %s", p.LotID)
		}
		a.Lots[i].Name = p.To

	case LotDeleted:
		i := a.LotIndex(p.Lot.ID)
		if i < 0 {
			return errorf(CodeNotFound, "lot %s", p.Lot.ID)
		}
		lot := a.Lots[i]
		for _, b := range lot.Bids {
			if slices.Contains(p.ReturnedBidIDs, b.ID) {
				a.Pending = append(a.Pending, cloneBids([]Bid{b})[0])
			} else {
				a.BidCount--
			}
		}
		a.Lots = slices.Delete(a.Lots, i, i+1)

	case LotRestored:
		if a.LotIndex(p.Lot.ID) >= 0 {
			return errorf(CodeConflict, "lot %s already exists", p.Lot.ID)
		}
		lot := p.Lot.clone()
		lot.Total = lot.Sum()
		for _, b := range lot.Bids {
			if j := slices.IndexFunc(a.Pending, func(q Bid) bool { return q.ID == b.ID }); j >= 0 {
				a.Pending = slices.Delete(a.Pending, j, j+1)
			} else {
				a.BidCount++ // a discarded manual bid comes back
			}
		}
		a.Lots = slices.Insert(a.Lots, clamp(p.Index, len(a.Lots)), lot)

	case BidPlaced:
		i := a.LotIndex(p.LotID)
		if i < 0 {
			return errorf(CodeNotFound, "lot %s", p.LotID)
		}
		lot := &a.Lots[i]
		bid := cloneBids([]Bid{p.Bid})[0]
		if p.Position != nil {
			lot.Bids = slices.Insert(lot.Bids, clamp(*p.Position, len(lot.Bids)), bid)
		} else {
			lot.Bids = append(lot.Bids, bid)
		}
		lot.Total += bid.Amount
		a.BidCount++

	case BidRemoved:
		i := a.LotIndex(p.LotID)
		if i < 0 {
			return errorf(CodeNotFound, "lot %s", p.LotID)
		}
		lot := &a.Lots[i]
		j := slices.IndexFunc(lot.Bids, func(b Bid) bool { return b.ID == p.Bid.ID })
		if j < 0 {
			return errorf(CodeNotFound, "bid %s", p.Bid.ID)
		}
		lot.Total -= lot.Bids[j].Amount
		lot.Bids = slices.Delete(lot.Bids, j, j+1)
		a.BidCount--

	case UndoApplied:
		// A marker; the inverse changes are separate events.

	default:
		return errorf(CodeInvalid, "cannot apply payload %T", e.Payload)
	}
	a.Seq = e.Seq
	return nil
}

func clamp(i, n int) int {
	return max(0, min(i, n))
}
