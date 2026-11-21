package auction

import (
	"math"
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
		if err := a.checkNewBids(p.Lot.Bids); err != nil {
			return err
		}
		lot := p.Lot.clone()
		if lot.Bids == nil {
			lot.Bids = []Bid{}
		}
		total, ok := sumBids(lot.Bids)
		if !ok {
			return errorf(CodeInvalid, "lot %s total overflows", lot.ID)
		}
		lot.Total = total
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
				a.Pending = append(a.Pending, cloneBid(b))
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
		total, ok := sumBids(lot.Bids)
		if !ok {
			return errorf(CodeInvalid, "lot %s total overflows", lot.ID)
		}
		lot.Total = total
		// Whether a bid comes out of the pending queue is decided by membership, not by
		// source (M1: manual bids from the queue return there too). A bid that is not
		// pending was discarded and comes back as a new record; paid bids are never
		// discarded, so one missing from the queue means the state has moved on.
		var discarded []Bid
		for _, b := range lot.Bids {
			if j := slices.IndexFunc(a.Pending, func(q Bid) bool { return q.ID == b.ID }); j >= 0 {
				a.Pending = slices.Delete(a.Pending, j, j+1)
				continue
			}
			if b.Source != SourceManual {
				return errorf(CodeConflict, "bid %s is not pending", b.ID)
			}
			discarded = append(discarded, b)
		}
		if err := a.checkNewBids(discarded); err != nil {
			return err
		}
		a.BidCount += len(discarded)
		a.Lots = slices.Insert(a.Lots, clamp(p.Index, len(a.Lots)), lot)

	case BidPlaced:
		i := a.LotIndex(p.LotID)
		if i < 0 {
			return errorf(CodeNotFound, "lot %s", p.LotID)
		}
		if a.hasBid(p.Bid.ID) {
			return errorf(CodeConflict, "bid %s already exists", p.Bid.ID)
		}
		lot := &a.Lots[i]
		total, ok := addAmount(lot.Total, p.Bid.Amount)
		if !ok {
			return errorf(CodeInvalid, "lot %s total overflows", lot.ID)
		}
		bid := cloneBid(p.Bid)
		if p.Position != nil {
			lot.Bids = slices.Insert(lot.Bids, clamp(*p.Position, len(lot.Bids)), bid)
		} else {
			lot.Bids = append(lot.Bids, bid)
		}
		lot.Total = total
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
		total, ok := addAmount(lot.Total, -lot.Bids[j].Amount)
		if !ok || lot.Bids[j].Amount == math.MinInt64 {
			return errorf(CodeInvalid, "lot %s total overflows", lot.ID)
		}
		lot.Total = total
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

// checkNewBids rejects bids whose ids are already in the auction or repeat within bids.
func (a *Auction) checkNewBids(bids []Bid) error {
	seen := make(map[string]bool, len(bids))
	for _, b := range bids {
		if seen[b.ID] || a.hasBid(b.ID) {
			return errorf(CodeConflict, "bid %s already exists", b.ID)
		}
		seen[b.ID] = true
	}
	return nil
}

func clamp(i, n int) int {
	return max(0, min(i, n))
}
