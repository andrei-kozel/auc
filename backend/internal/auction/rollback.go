package auction

import (
	"fmt"
	"maps"
	"slices"
)

// Rollback events (m4-design §4.4, §4.5). A rollback is one computed state replacement: the
// RolledBack event carries the full diff between the state before it and the result, so
// replay never recomputes anything, and RollbackReverted (its undo) applies the same diff
// the other way.

// AuctionMeta is the part of the auction's own fields a rollback restores.
type AuctionMeta struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	TypeLabel string `json:"typeLabel"`
}

// MetaChange is the auction's name and type before and after a rollback.
type MetaChange struct {
	From AuctionMeta `json:"from"`
	To   AuctionMeta `json:"to"`
}

// PendingChange is the whole pending queue before and after a rollback.
type PendingChange struct {
	From []Bid `json:"from"`
	To   []Bid `json:"to"`
}

// RolledBack returns the auction to the state right after event ToSeq (m4-design §4.5). It
// lists only what changes: lots that leave or change (Removed, as they were), lots that enter
// or change (Added, as they become), the lot order before and after, the queue when it
// changes and the auction's name and type when they change. Timer, wheel spin and lot
// numbering are never rolled back. Requeued and KeptRemoved name the redemptions (inbox ids)
// for which the result is not state(ToSeq): paid bids that arrived after ToSeq and go to the
// queue, and paid bids removed after ToSeq that stay removed (P5). Not final; undone as a
// whole (RollbackReverted).
type RolledBack struct {
	ToSeq       int64          `json:"toSeq"`
	FromSeq     int64          `json:"fromSeq"` // the state's seq before this event
	Meta        *MetaChange    `json:"meta,omitempty"`
	Removed     []Lot          `json:"removed"`
	Added       []Lot          `json:"added"`
	OrderFrom   []string       `json:"orderFrom"`
	Order       []string       `json:"order"`
	Pending     *PendingChange `json:"pending,omitempty"` // nil = the queue is unchanged
	Requeued    []string       `json:"requeued,omitempty"`
	KeptRemoved []string       `json:"keptRemoved,omitempty"`
	// ChecksRemoved are the AI checks of bids typed in after ToSeq, which leave with them;
	// ChecksAdded is the other direction, only set while a rollback is reverted.
	ChecksRemoved map[string]BidCheck `json:"checksRemoved,omitempty"`
	ChecksAdded   map[string]BidCheck `json:"checksAdded,omitempty"`
}

// RollbackReverted undoes a RolledBack: the same payload, applied the other way. Produced
// only by undo. Its OrderFrom and Order are those of the state the undo met (lots added or
// deleted after the rollback without touching it keep their place), so they may differ from
// the RolledBack's.
type RollbackReverted RolledBack

func (RolledBack) EventType() EventType       { return EventRolledBack }
func (RollbackReverted) EventType() EventType { return EventRollbackReverted }

func (p RolledBack) Touches() []EntityRef       { return rollbackTouches(p) }
func (p RollbackReverted) Touches() []EntityRef { return rollbackTouches(RolledBack(p)) }

// reversed is the same rollback seen from its result: what it added is removed, and so on.
func (p RolledBack) reversed() RolledBack {
	out := p
	out.Removed, out.Added = p.Added, p.Removed
	out.OrderFrom, out.Order = p.Order, p.OrderFrom
	out.ChecksRemoved, out.ChecksAdded = p.ChecksAdded, p.ChecksRemoved
	if p.Meta != nil {
		out.Meta = &MetaChange{From: p.Meta.To, To: p.Meta.From}
	}
	if p.Pending != nil {
		out.Pending = &PendingChange{From: p.Pending.To, To: p.Pending.From}
	}
	return out
}

func metaOfAuction(a *Auction) AuctionMeta {
	return AuctionMeta{Name: a.Name, Type: a.Type, TypeLabel: a.TypeLabel}
}

// rollbackTouches: the lots in Removed and Added, every bid whose place, queue position or
// record differs between the two sides, and the auction when its name or type changes. Lots
// in neither list are unchanged and keep their relative order (decideRollback makes sure).
func rollbackTouches(p RolledBack) []EntityRef {
	type place struct {
		where string
		index int // queue position; 0 in a lot
		bid   Bid
	}
	var refs []EntityRef
	if p.Meta != nil {
		refs = append(refs, auctionRef)
	}
	lots := map[string]bool{}
	for _, side := range [][]Lot{p.Removed, p.Added} {
		for _, l := range side {
			if !lots[l.ID] {
				lots[l.ID] = true
				refs = append(refs, lotRef(l.ID))
			}
		}
	}
	collect := func(lots []Lot, queue []Bid, queued bool) map[string]place {
		out := map[string]place{}
		for _, l := range lots {
			for _, b := range l.Bids {
				out[b.ID] = place{where: l.ID, bid: b}
			}
		}
		if queued {
			for i, b := range queue {
				out[b.ID] = place{where: pendingWhere, index: i, bid: b}
			}
		}
		return out
	}
	var qFrom, qTo []Bid
	if p.Pending != nil {
		qFrom, qTo = p.Pending.From, p.Pending.To
	}
	before := collect(p.Removed, qFrom, p.Pending != nil)
	after := collect(p.Added, qTo, p.Pending != nil)
	seen := map[string]bool{}
	visit := func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		b, inB := before[id]
		a, inA := after[id]
		if inB && inA && b.where == a.where && b.index == a.index && bidEqual(b.bid, a.bid) {
			return
		}
		refs = append(refs, bidRef(id))
	}
	// In list order, so the touches are deterministic.
	for _, side := range [][]Lot{p.Removed, p.Added} {
		for _, l := range side {
			for _, b := range l.Bids {
				visit(b.ID)
			}
		}
	}
	for _, b := range qFrom {
		visit(b.ID)
	}
	for _, b := range qTo {
		visit(b.ID)
	}
	for _, m := range []map[string]BidCheck{p.ChecksRemoved, p.ChecksAdded} {
		for _, key := range slices.Sorted(maps.Keys(m)) {
			refs = append(refs, checkRef(key))
		}
	}
	return refs
}

// applyRollback applies a RolledBack (or a reversed one for RollbackReverted). Everything it
// replaces is verified first: the meta, the lot order, each removed lot and the queue must be
// exactly as the event says, so a log that does not fit is a conflict, not a silent overwrite.
func (a *Auction) applyRollback(p RolledBack) error {
	if p.Meta != nil && metaOfAuction(a) != p.Meta.From {
		return errorf(CodeConflict, "the auction's name or type is not as the rollback expects")
	}
	if !slices.Equal(lotOrder(a.Lots), p.OrderFrom) {
		return errorf(CodeConflict, "the lot order is not as the rollback expects")
	}
	removed := make(map[string]bool, len(p.Removed))
	for _, l := range p.Removed {
		cur, ok := a.Lot(l.ID)
		if !ok || removed[l.ID] || !lotEqual(cur, l) {
			return errorf(CodeConflict, "lot %s is not as the rollback expects", l.ID)
		}
		removed[l.ID] = true
	}
	if p.Pending != nil && !bidsEqual(a.Pending, p.Pending.From) {
		return errorf(CodeConflict, "the queue is not as the rollback expects")
	}

	byID := make(map[string]Lot, len(a.Lots)+len(p.Added))
	for _, l := range a.Lots {
		if !removed[l.ID] {
			byID[l.ID] = l
		}
	}
	next := a.NextLotNumber
	for _, l := range p.Added {
		if _, dup := byID[l.ID]; dup {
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
		byID[l.ID] = lot
		next = max(next, lot.Number+1)
	}
	if len(p.Order) != len(byID) {
		return errorf(CodeConflict, "the rollback's lot order has %d lots, the result %d", len(p.Order), len(byID))
	}
	lots := make([]Lot, 0, len(p.Order))
	for _, id := range p.Order {
		l, ok := byID[id]
		if !ok {
			return errorf(CodeConflict, "the rollback's lot order names lot %s twice or not at all", id)
		}
		delete(byID, id)
		lots = append(lots, l)
	}
	pending := a.Pending
	if p.Pending != nil {
		pending = cloneBids(p.Pending.To)
		if pending == nil {
			pending = []Bid{}
		}
	}
	ids := map[string]bool{}
	count := 0
	for _, list := range append(lotBidLists(lots), pending) {
		for _, b := range list {
			if ids[b.ID] {
				return errorf(CodeConflict, "bid %s appears twice after the rollback", b.ID)
			}
			ids[b.ID] = true
			count++
		}
	}
	if p.Meta != nil {
		a.Name, a.Type, a.TypeLabel = p.Meta.To.Name, p.Meta.To.Type, p.Meta.To.TypeLabel
	}
	a.Lots, a.Pending, a.BidCount, a.NextLotNumber = lots, pending, count, next
	a.dropChecks(slices.Collect(maps.Keys(p.ChecksRemoved))...)
	for key, c := range p.ChecksAdded {
		if err := a.setCheck(key, &c); err != nil {
			return err
		}
	}
	return nil
}

func lotBidLists(lots []Lot) [][]Bid {
	out := make([][]Bid, len(lots))
	for i, l := range lots {
		out[i] = l.Bids
	}
	return out
}

func lotOrder(lots []Lot) []string {
	out := make([]string, len(lots))
	for i, l := range lots {
		out[i] = l.ID
	}
	return out
}

// lotEqual reports whether two lots hold the same values, bids included.
func lotEqual(a, b Lot) bool {
	return a.ID == b.ID && a.Number == b.Number && a.Name == b.Name && a.Type == b.Type && a.ItemID == b.ItemID && a.Exclusive == b.Exclusive &&
		slices.Equal(a.Links, b.Links) && a.Pinned == b.Pinned && intPtrEqual(a.LockedBP, b.LockedBP) &&
		a.Total == b.Total && bidsEqual(a.Bids, b.Bids)
}

func bidsEqual(a, b []Bid) bool { return slices.EqualFunc(a, b, bidEqual) }

// bidEqual reports whether two bid records hold the same values (times compared with
// time.Equal).
func bidEqual(a, b Bid) bool {
	return a.ID == b.ID && a.ParticipantID == b.ParticipantID && a.InboxID == b.InboxID &&
		a.Amount == b.Amount && int64PtrEqual(a.OriginalAmount, b.OriginalAmount) && a.Currency == b.Currency &&
		a.Source == b.Source && a.ExternalID == b.ExternalID && a.CreatedAt.Equal(b.CreatedAt) &&
		a.PlacedBy == b.PlacedBy && a.SplitGroupID == b.SplitGroupID && a.FromQueue == b.FromQueue
}

func intPtrEqual(a, b *int) bool { return (a == nil && b == nil) || (a != nil && b != nil && *a == *b) }

func int64PtrEqual(a, b *int64) bool {
	return (a == nil && b == nil) || (a != nil && b != nil && *a == *b)
}

// --- undo of a rollback (m4-design §4.4) ------------------------------------------------

// unrollback is the inverse of RolledBack.
type unrollback struct{ Rollback RolledBack }

func (unrollback) permission() Permission { return PermRollback }

// decideUnrollback verifies that what the rollback produced is still there (the lots it
// added, the queue and the name and type it set; dependents are undone first), else
// conflict, and yields RollbackReverted. Lots that entered or left after the rollback without
// touching it keep their place: the reverted order is the rollback's order before, with
// those lots kept where they are relative to the others.
func decideUnrollback(s *Auction, c unrollback) ([]Payload, error) {
	p := c.Rollback
	for _, l := range p.Added {
		cur, ok := s.Lot(l.ID)
		if !ok || !lotEqual(cur, l) {
			return nil, errorf(CodeConflict, "lot %s changed after the rollback", l.ID)
		}
	}
	if p.Pending != nil && !bidsEqual(s.Pending, p.Pending.To) {
		return nil, errorf(CodeConflict, "the queue changed after the rollback")
	}
	if p.Meta != nil && metaOfAuction(s) != p.Meta.To {
		return nil, errorf(CodeConflict, "the auction's name or type changed after the rollback")
	}
	rev := p.reversed()
	rev.OrderFrom = lotOrder(s.Lots)
	rev.Order = revertedOrder(s, p)
	if !untouchedOrderKept(rev) {
		return nil, errorf(CodeConflict, "the lots were reordered after the rollback")
	}
	scratch := s.Clone()
	if err := scratch.applyRollback(rev); err != nil {
		return nil, errorf(CodeConflict, "the rollback no longer fits: %v", err)
	}
	if err := Check(scratch); err != nil {
		return nil, errorf(CodeConflict, "undoing the rollback would break the auction: %v", err)
	}
	return []Payload{RollbackReverted(rev.reversed())}, nil
}

// revertedOrder is the lot order after undoing p in s: p.OrderFrom without the lots that are
// gone since; a lot that is in s but not in p.OrderFrom (added after the rollback) follows
// the lot before it in s, after any lots that come back there.
func revertedOrder(s *Auction, p RolledBack) []string {
	added := toSet(lotOrder(p.Added)) // the rollback's result; they leave unless in OrderFrom
	exists := map[string]bool{}
	for _, l := range s.Lots {
		if !added[l.ID] {
			exists[l.ID] = true
		}
	}
	for _, l := range p.Removed { // they come back
		exists[l.ID] = true
	}
	inFrom := toSet(p.OrderFrom)
	// Lots of s that the rollback knew nothing of, keyed by the lot before them in s.
	extra := map[string][]string{}
	prev := ""
	for _, l := range s.Lots {
		if !inFrom[l.ID] && !added[l.ID] {
			extra[prev] = append(extra[prev], l.ID)
		}
		if inFrom[l.ID] {
			prev = l.ID
		}
	}
	inS := toSet(lotOrder(s.Lots))
	out := slices.Clone(extra[""])
	var held []string // extra lots waiting for the next lot that is in s
	for _, id := range p.OrderFrom {
		if !exists[id] {
			continue
		}
		if inS[id] {
			out = append(out, held...)
			held = nil
		}
		out = append(out, id)
		held = append(held, extra[id]...)
	}
	return append(out, held...)
}

// untouchedOrderKept reports whether the lots in neither list keep their relative order.
func untouchedOrderKept(p RolledBack) bool {
	touched := toSet(lotOrder(p.Removed))
	for _, l := range p.Added {
		touched[l.ID] = true
	}
	keep := func(ids []string) []string {
		return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return touched[id] })
	}
	return slices.Equal(keep(p.OrderFrom), keep(p.Order))
}

// checkNotRolledBack refuses (rolled_back, Error.Seq = the RolledBack) the undo of seq when a
// RolledBack in log, not undone and not among targets, holds seq in its range
// (ToSeq, FromSeq]: the rollback is undone instead. A target whose rollback is among the
// targets is undone together with it (the dependents flow).
func checkNotRolledBack(log []Event, undone map[int64]bool, targets []int64, seq int64) error {
	for _, e := range log {
		p, ok := e.Payload.(RolledBack)
		if !ok || e.Seq <= seq || undone[e.Seq] || slices.Contains(targets, e.Seq) {
			continue
		}
		if seq > p.ToSeq && seq <= p.FromSeq {
			return &Error{Code: CodeRolledBack, Seq: e.Seq,
				Msg: fmt.Sprintf("event %d was rolled back by event %d; undo the rollback instead", seq, e.Seq)}
		}
	}
	return nil
}
