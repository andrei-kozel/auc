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

// ApplyInPlace applies e to a state the caller owns (the actor's live state). On error the
// state may be partly changed and must be discarded (reloaded).
func (a *Auction) ApplyInPlace(e Event) error {
	if e.Seq != a.Seq+1 {
		return errorf(CodeConflict, "event seq %d does not follow %d", e.Seq, a.Seq)
	}
	if a.Status == StatusEnded {
		return errorf(CodeEnded, "auction %s is ended; %s (seq %d) cannot follow", a.ID, e.Type, e.Seq)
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
		return a.insertLot(p.Lot, p.Index, false, nil)
	case LotRestored:
		return a.insertLot(p.Lot, p.Index, true, nil)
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
		if a.hasBid(p.Bid.ID) {
			return errorf(CodeConflict, "bid %s already exists", p.Bid.ID)
		}
		pos := len(lot.Bids)
		if p.Position != nil {
			pos = *p.Position
		}
		if err := lot.insertBid(cloneBid(p.Bid), pos); err != nil {
			return err
		}
		if lot.Total < 0 { // a negative manual correction never takes a lot below zero (OP-1)
			return errorf(CodeConflict, "bid %s would make lot %s negative", p.Bid.ID, lot.ID)
		}
		a.BidCount++
		if p.Check != nil {
			return a.setCheck(p.Bid.CheckKey(), p.Check)
		}
	case BidRemoved:
		bids, lot, err := a.list(p.LotID)
		if err != nil {
			return err
		}
		j := bidIndex(*bids, p.Bid.ID)
		if j < 0 {
			return errorf(CodeNotFound, "bid %s", p.Bid.ID)
		}
		if lot != nil {
			if err := lot.subTotal((*bids)[j].Amount); err != nil {
				return err
			}
		}
		*bids = slices.Delete(*bids, j, j+1)
		a.BidCount--
		a.dropChecks(p.Bid.CheckKey())
	case BidQueued:
		if a.hasBid(p.Bid.ID) {
			return errorf(CodeConflict, "bid %s already exists", p.Bid.ID)
		}
		a.Pending = slices.Insert(a.Pending, clamp(p.Index, len(a.Pending)), cloneBid(p.Bid))
		a.BidCount++
		if p.Checking {
			return a.setCheck(p.Bid.CheckKey(), &BidCheck{State: CheckRunning, Run: e.Seq})
		}
		if p.Check != nil {
			return a.setCheck(p.Bid.CheckKey(), p.Check)
		}
	case BidMoved:
		return a.moveBid(p)

	case BidSplit:
		j := a.PendingIndex(p.Source.ID)
		if j < 0 {
			return errorf(CodeNotFound, "pending bid %s", p.Source.ID)
		}
		a.Pending = slices.Delete(a.Pending, j, j+1)
		seen := map[string]bool{}
		for _, part := range p.Parts {
			if seen[part.Bid.ID] || a.hasBid(part.Bid.ID) {
				return errorf(CodeConflict, "bid %s already exists", part.Bid.ID)
			}
			seen[part.Bid.ID] = true
			lot, err := a.lotPtr(part.LotID)
			if err != nil {
				return err
			}
			if err := lot.insertBid(cloneBid(part.Bid), len(lot.Bids)); err != nil {
				return err
			}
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
			if err := lot.subTotal(lot.Bids[j].Amount); err != nil {
				return err
			}
			lot.Bids = slices.Delete(lot.Bids, j, j+1)
		}
		if a.hasBid(p.Source.ID) {
			return errorf(CodeConflict, "bid %s already exists", p.Source.ID)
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
		loc := a.bidLocations() // once for all added lots
		for _, l := range p.Added {
			if err := a.insertLot(l, len(a.Lots), true, loc); err != nil {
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

	case PaidBidsRemoved:
		return a.removePaid(p)

	case CheckStarted:
		c := BidCheck{State: CheckRunning, Run: e.Seq, Recheck: true, Item: p.Item}
		if p.From != nil {
			c.Candidates = p.From.Candidates
		}
		return a.setCheck(p.InboxID, &c)
	case BidChecked:
		return a.setCheck(p.InboxID, &p.Check)
	case CheckChanged:
		return a.setCheck(p.InboxID, p.To)
	case RolledBack:
		return a.applyRollback(p)
	case RollbackReverted:
		return a.applyRollback(RolledBack(p).reversed())

	case UndoApplied:
		// A marker; the inverse changes are separate events.

	case WheelSpun:
		// Nothing else changes (m2-design W2).
		sp := p.Spin.clone()
		sp.Seq = e.Seq
		if sp.Game != "" {
			if a.Game == nil {
				return errorf(CodeInvalid, "spin %s belongs to game %s, which is not there", sp.ID, sp.Game)
			}
			g, err := a.Game.Play(sp)
			if err != nil {
				return err
			}
			a.Game = &g
		} else {
			a.Game = nil
		}
		a.Spin = &sp
		a.setSeal(p.Next)
	case WheelGameStarted:
		g := p.Game.clone()
		g.Seq = e.Seq
		a.Game = &g
		a.setSeal(p.Next)
	case WheelGameCancelled:
		a.Game = nil
	case WheelLotExcluded:
		a.WheelOut = slices.DeleteFunc(slices.Clone(a.WheelOut), func(id string) bool { return id == p.LotID })
		if p.Out {
			a.WheelOut = append(a.WheelOut, p.LotID)
		}
	case WheelSealed:
		a.setSeal(&p.Seal)

	default:
		return errorf(CodeInvalid, "cannot apply a %s event", e.Type)
	}
	return nil
}

// setSeal replaces the seal of the next spin; nil keeps it.
func (a *Auction) setSeal(s *Seal) {
	if s != nil {
		c := *s
		a.Seal = &c
	}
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

func (l *Lot) insertBid(b Bid, pos int) error {
	if err := l.addTotal(b.Amount); err != nil {
		return err
	}
	l.Bids = slices.Insert(l.Bids, clamp(pos, len(l.Bids)), b)
	return nil
}

// addTotal adds delta to the lot total, refusing an int64 overflow (M0 review H8).
func (l *Lot) addTotal(delta int64) error {
	t, ok := addAmount(l.Total, delta)
	if !ok {
		return errorf(CodeInvalid, "lot %s total overflows", l.ID)
	}
	l.Total = t
	return nil
}

// subTotal takes amount off the lot total, refusing an int64 overflow.
func (l *Lot) subTotal(amount int64) error {
	if amount == math.MinInt64 {
		return errorf(CodeInvalid, "lot %s total overflows", l.ID)
	}
	return l.addTotal(-amount)
}

// insertLot adds a lot with its bids at index. Bid ids must be new across the auction
// (M0 review M19). With fromPending (restore, replace), bids found in the pending queue are
// taken out of it; a paid bid or queue entry that is not pending means the state has moved
// on (conflict); any other bid is a discarded manual bid that comes back as a new record.
// loc is the auction's bid locations (bidLocations); nil builds it. It is kept up to date,
// so a caller inserting many lots builds it once.
func (a *Auction) insertLot(l Lot, index int, fromPending bool, loc map[string]string) error {
	if a.LotIndex(l.ID) >= 0 {
		return errorf(CodeConflict, "lot %s already exists", l.ID)
	}
	lot := l.clone()
	if lot.Bids == nil {
		lot.Bids = []Bid{}
	}
	total, ok := sumBids(lot.Bids)
	if !ok {
		return errorf(CodeInvalid, "lot %s total overflows", lot.ID)
	}
	lot.Total = total
	if loc == nil && len(lot.Bids) > 0 {
		loc = a.bidLocations()
	}
	fromQueue := map[string]bool{}
	seen := make(map[string]bool, len(lot.Bids))
	for _, b := range lot.Bids {
		where := loc[b.ID]
		switch {
		case seen[b.ID]:
			return errorf(CodeConflict, "bid %s appears twice in lot %s", b.ID, lot.ID)
		case fromPending && where == pendingWhere:
			fromQueue[b.ID] = true
		case where != "":
			return errorf(CodeConflict, "bid %s already exists", b.ID)
		case fromPending && b.returnsToQueue():
			return errorf(CodeConflict, "bid %s is not pending", b.ID)
		}
		seen[b.ID] = true
	}
	if len(fromQueue) > 0 {
		a.Pending = slices.DeleteFunc(a.Pending, func(b Bid) bool { return fromQueue[b.ID] })
	}
	for _, b := range lot.Bids {
		loc[b.ID] = lot.ID
	}
	a.BidCount += len(lot.Bids) - len(fromQueue)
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
	if fromLot != nil {
		if err := fromLot.subTotal(b.Amount); err != nil {
			return err
		}
	}
	*from = slices.Delete(*from, p.From.Index, p.From.Index+1)
	to, toLot, err := a.list(p.To.LotID)
	if err != nil {
		return err
	}
	b.PlacedBy = p.PlacedByTo
	if toLot != nil {
		return toLot.insertBid(b, p.To.Index)
	}
	*to = slices.Insert(*to, clamp(p.To.Index, len(*to)), b)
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
	// The total is recomputed from the bid records, not added bid by bid: a negative manual
	// correction may follow a large bid, and only the result must fit int64 (M1 review M1).
	bids := append(slices.Clip(target.Bids), moved...)
	total, ok := sumBids(bids)
	if !ok {
		return errorf(CodeInvalid, "lot %s total overflows", target.ID)
	}
	target.Bids, target.Total = bids, total
	return nil
}

func (a *Auction) unmerge(p LotsMerged) error {
	target, err := a.lotPtr(p.TargetLotID)
	if err != nil {
		return err
	}
	// The moved bids are exactly the sources' bids, and every one of them is in the target
	// (M0 review M19 residual, M1 review M4): nothing is lost or duplicated.
	moved := toSet(p.MovedBidIDs)
	srcBids := 0
	for _, src := range p.Sources {
		for _, b := range src.Lot.Bids {
			if !moved[b.ID] {
				return errorf(CodeConflict, "bid %s of lot %s is not among the moved bids", b.ID, src.Lot.ID)
			}
			srcBids++
		}
	}
	if srcBids != len(moved) || len(moved) != len(p.MovedBidIDs) {
		return errorf(CodeConflict, "the moved bids do not match the source lots' bids")
	}
	kept := target.Bids[:0:0]
	for _, b := range target.Bids {
		if !moved[b.ID] {
			kept = append(kept, b)
		}
	}
	if len(target.Bids)-len(kept) != len(moved) {
		return errorf(CodeConflict, "not every moved bid is in lot %s", target.ID)
	}
	// Recomputed from the kept records, not subtracted bid by bid (M1 review M1).
	total, ok := sumBids(kept)
	if !ok {
		return errorf(CodeInvalid, "lot %s total overflows", target.ID)
	}
	target.Bids, target.Total = kept, total
	for _, src := range p.Sources {
		if a.LotIndex(src.Lot.ID) >= 0 {
			return errorf(CodeConflict, "lot %s already exists", src.Lot.ID)
		}
		lot := src.Lot.clone()
		if lot.Bids == nil {
			lot.Bids = []Bid{}
		}
		total, ok := sumBids(lot.Bids)
		if !ok {
			return errorf(CodeInvalid, "lot %s total overflows", lot.ID)
		}
		lot.Total = total
		a.Lots = slices.Insert(a.Lots, clamp(src.Index, len(a.Lots)), lot)
		a.NextLotNumber = max(a.NextLotNumber, lot.Number+1)
	}
	return nil
}

// removePaid takes the records of p out in order, each verified at its index in its list as
// it is at that moment (m3-design §2.3).
func (a *Auction) removePaid(p PaidBidsRemoved) error {
	type list struct {
		bids    *[]Bid
		lot     *Lot
		pos     []int // original positions still in the list, in list order
		removed map[int]bool
	}
	lists := map[string]*list{}
	n := 0
	for _, r := range p.Redemptions {
		for _, rb := range r.Removed {
			l := lists[rb.LotID]
			if l == nil {
				bids, lot, err := a.list(rb.LotID)
				if err != nil {
					return err
				}
				l = &list{bids: bids, lot: lot, pos: make([]int, len(*bids)), removed: map[int]bool{}}
				for i := range l.pos {
					l.pos[i] = i
				}
				lists[rb.LotID] = l
			}
			if rb.Index < 0 || rb.Index >= len(l.pos) || (*l.bids)[l.pos[rb.Index]].ID != rb.Bid.ID {
				return errorf(CodeConflict, "bid %s is not at %s[%d]", rb.Bid.ID, whereName(rb.LotID), rb.Index)
			}
			orig := l.pos[rb.Index]
			if l.lot != nil {
				if err := l.lot.subTotal((*l.bids)[orig].Amount); err != nil {
					return err
				}
			}
			l.removed[orig] = true
			l.pos = slices.Delete(l.pos, rb.Index, rb.Index+1)
			n++
		}
	}
	for _, l := range lists {
		kept := make([]Bid, 0, len(l.pos))
		for i, b := range *l.bids {
			if !l.removed[i] {
				kept = append(kept, b)
			}
		}
		*l.bids = kept
		if l.lot != nil && l.lot.Total < 0 {
			return errorf(CodeConflict, "removing paid bids would make lot %s negative", l.lot.ID)
		}
	}
	a.BidCount -= n
	for _, r := range p.Redemptions {
		a.dropChecks(r.InboxID)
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
