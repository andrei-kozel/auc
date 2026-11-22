package auction

import (
	"errors"
	"fmt"
)

// Clear all, load and import (M1-10). One LotsReplaced event removes and/or appends lots;
// paid bids and queue entries of removed lots go back to the queue, other manual bids are
// discarded, and a loaded lot's amount becomes one manual bid by the loading user.

func decideClearLots(s *Auction, c ClearLots, ctx DecideContext) ([]Payload, error) {
	if err := checkPaidChoice(c.PaidBids); err != nil {
		return nil, err
	}
	if len(s.Lots) == 0 {
		return nil, nil
	}
	plan, outcome, err := paidInLots(s, allLots(s), c.PaidBids, ctx)
	if err != nil {
		return nil, err
	}
	p := LotsReplaced{Reason: ReplaceReasonClear, Removed: cloneLots(s.Lots), Added: []Lot{}}
	for _, l := range s.Lots {
		p.ReturnedBidIDs, p.DiscardedBidIDs = splitReturned(l.Bids, p.ReturnedBidIDs, p.DiscardedBidIDs)
	}
	if plan.empty() {
		return []Payload{p}, nil
	}
	p.PaidRemoved = true
	return withPaidRemoved(s, p, plan, outcome, ctx)
}

func allLots(s *Auction) map[string]bool {
	out := make(map[string]bool, len(s.Lots))
	for _, l := range s.Lots {
		out[l.ID] = true
	}
	return out
}

func decideReplaceLots(s *Auction, c ReplaceLots, ctx DecideContext) ([]Payload, error) {
	if err := checkPaidChoice(c.PaidBids); err != nil {
		return nil, err
	}
	if c.Mode != ReplaceModeReplace && c.Mode != ReplaceModeAppend {
		return nil, errorf(CodeInvalid, "mode must be replace or append")
	}
	if c.Reason != ReplaceReasonLoad && c.Reason != ReplaceReasonImport {
		return nil, errorf(CodeInvalid, "reason must be load or import")
	}
	if c.SourceName != "" {
		if _, err := CleanText("source name", c.SourceName, MaxAuctionNameLength); err != nil {
			return nil, err
		}
	}
	if len(c.Lots) == 0 {
		return nil, errorf(CodeInvalid, "no lots to load")
	}
	replace := c.Mode == ReplaceModeReplace
	keptLots := len(s.Lots)
	if replace {
		keptLots = 0
	}
	if limit := ctx.Entitlements.maxLots(); keptLots+len(c.Lots) > limit {
		return nil, limitError(LimitLots, "the auction would have %d lots, the limit is %d", keptLots+len(c.Lots), limit)
	}
	table, err := checkSavedLots(c.Lots, ctx.Entitlements)
	if err != nil {
		return nil, err
	}
	if table.newBids > 0 && ctx.ActorParticipantID == "" {
		return nil, errorf(CodeInvalid, "a manual bid needs the actor's participant")
	}
	var (
		plan    *paidPlan
		outcome PaidOutcome
	)
	if replace {
		if plan, outcome, err = paidInLots(s, allLots(s), c.PaidBids, ctx); err != nil {
			return nil, err
		}
	}

	p := LotsReplaced{Reason: c.Reason, Removed: []Lot{}, Added: make([]Lot, 0, len(c.Lots))}
	if replace {
		p.Removed = cloneLots(s.Lots)
		for _, l := range s.Lots {
			p.ReturnedBidIDs, p.DiscardedBidIDs = splitReturned(l.Bids, p.ReturnedBidIDs, p.DiscardedBidIDs)
		}
	}
	for i, sl := range table.lots {
		p.Added = append(p.Added, Lot{
			Number: s.NextLotNumber + i, Name: sl.Name, Type: s.Type, Links: sl.Links,
			Pinned: sl.Pinned, LockedBP: cloneBP(sl.LockedBP), Bids: []Bid{},
		})
	}
	sum := lockSum(&Auction{}, nil, table.locks...)
	if !replace {
		sum = lockSum(s, nil, table.locks...)
	}
	if err := checkLockSum(CodeInvalid, sum); err != nil {
		return nil, err
	}
	// Like every cap check: only a load that adds bids is refused, so a table can still be
	// cleared or reduced after a plan change left the auction above its cap (M1 review L24).
	leaving := len(p.DiscardedBidIDs)
	if !plan.empty() {
		leaving += plan.count
	}
	if limit, after := ctx.Entitlements.maxBids(), s.BidCount-leaving+table.newBids; after > limit && after > s.BidCount {
		return nil, limitError(LimitBids, "the auction would have more than %d bids", limit)
	}
	// Ids and the bid records are made only after every check passed. A total above
	// MaxBidAmount (a saved table of a big lot) becomes several manual bids.
	for i, sl := range table.lots {
		lot := &p.Added[i]
		lot.ID = ctx.NewID()
		for left := sl.Amount; left > 0; left -= MaxBidAmount {
			lot.Bids = append(lot.Bids, Bid{
				ID: ctx.NewID(), ParticipantID: ctx.ActorParticipantID, Amount: min(left, MaxBidAmount),
				Source: SourceManual, CreatedAt: ctx.Now, PlacedBy: placedBy(ctx),
			})
		}
		lot.Total = sl.Amount
	}
	if plan.empty() {
		return []Payload{p}, nil
	}
	p.PaidRemoved = true
	return withPaidRemoved(s, p, plan, outcome, ctx)
}

// bidChunks is the number of manual bids of at most MaxBidAmount that make up amount (0 for
// amount ≤ 0). It never adds to amount, so it cannot overflow (M1 review L20).
func bidChunks(amount int64) int {
	if amount <= 0 {
		return 0
	}
	return int((amount-1)/MaxBidAmount) + 1
}

// maxLotAmount bounds a saved lot's amount: every bid at the cap at MaxBidAmount.
func maxLotAmount(ent Entitlements) int64 {
	n := int64(ent.maxBids())
	if n > (1<<63-1)/MaxBidAmount {
		return 1<<63 - 1 - MaxBidAmount
	}
	return n * MaxBidAmount
}

// savedTable is a lot table that passed checkSavedLots.
type savedTable struct {
	lots    []SavedLot // cleaned copies
	locks   []*int     // the lots' locks, for the lock rule over the result
	newBids int        // manual bids the amounts become (bidChunks)
}

// checkSavedLots validates each SavedLot and returns cleaned copies. Lots take the auction's
// type when loaded (lot types are edited in M6), so SavedLot.Type is kept as given and never
// checked; pin, lock and links are copied. Errors name the lot ("lot 3: ...").
//
// SavedLot.Type and ReplaceLots.SourceName are deliberately ignored by lots.replace (team
// decision): a loaded lot takes the auction's type, and the source name is not part of
// LotsReplaced.
func checkSavedLots(lots []SavedLot, ent Entitlements) (savedTable, error) {
	maxAmount := maxLotAmount(ent)
	t := savedTable{lots: make([]SavedLot, len(lots)), locks: make([]*int, len(lots))}
	for i, sl := range lots {
		name, err := CleanText("lot name", sl.Name, MaxLotNameLength)
		if err != nil {
			return savedTable{}, lotError(i, err)
		}
		if sl.Amount < 0 || sl.Amount > maxAmount {
			return savedTable{}, errorf(CodeInvalid, "lot %d: amount must be 0..%d", i+1, maxAmount)
		}
		if !validBP(sl.LockedBP) {
			return savedTable{}, errorf(CodeInvalid, "lot %d: lockedBp must be 1..%d", i+1, MaxBP-1)
		}
		links, err := cleanLinks(sl.Links)
		if err != nil {
			return savedTable{}, lotError(i, err)
		}
		t.lots[i] = SavedLot{
			Name: name, Amount: sl.Amount, Type: sl.Type, Links: links,
			Pinned: sl.Pinned, LockedBP: cloneBP(sl.LockedBP),
		}
		t.locks[i] = t.lots[i].LockedBP
		t.newBids += bidChunks(sl.Amount)
	}
	return t, nil
}

// lotError prefixes a domain error with the 1-based lot number.
func lotError(i int, err error) error {
	var de *Error
	if errors.As(err, &de) {
		return &Error{Code: de.Code, Msg: fmt.Sprintf("lot %d: %s", i+1, de.Msg)}
	}
	return err
}

// ValidateSavedLots applies the checks lots.replace{mode:"replace"} applies to a table loaded
// into an empty auction, for saves stored outside an auction (m1-design §8.2): 1..MaxLots
// lots (CodeInvalid when empty, CodeLimit "lots" above the cap), each lot as in checkSavedLots
// (name, amount 0..MaxBids × MaxBidAmount, lock 1..9999 bp, links), all locks together below
// 100 % (CodeInvalid) and the amounts' manual bids within MaxBids (CodeLimit "bids"). It
// returns cleaned copies; errors are *Error naming the lot ("lot N: ...").
func ValidateSavedLots(lots []SavedLot, ent Entitlements) ([]SavedLot, error) {
	if len(lots) == 0 {
		return nil, errorf(CodeInvalid, "no lots to load")
	}
	if limit := ent.maxLots(); len(lots) > limit {
		return nil, limitError(LimitLots, "the table has %d lots, the limit is %d", len(lots), limit)
	}
	table, err := checkSavedLots(lots, ent)
	if err != nil {
		return nil, err
	}
	if err := checkLockSum(CodeInvalid, lockSum(&Auction{}, nil, table.locks...)); err != nil {
		return nil, err
	}
	if limit := ent.maxBids(); table.newBids > limit {
		return nil, limitError(LimitBids, "the table would make more than %d bids", limit)
	}
	return table.lots, nil
}

// decideReplaceLotsInverse undoes a LotsReplaced: it removes the lots the original added and
// puts back the lots it removed, taking their returned bids out of the queue again.
func decideReplaceLotsInverse(s *Auction, c replaceLots, ctx DecideContext) ([]Payload, error) {
	p := LotsReplaced{Reason: ReplaceReasonUndo, Removed: make([]Lot, 0, len(c.RemoveIDs)), Added: cloneLots(c.Add)}
	if p.Added == nil {
		p.Added = []Lot{}
	}
	removing := toSet(c.RemoveIDs)
	for _, id := range c.RemoveIDs {
		lot, ok := s.Lot(id)
		if !ok {
			return nil, errorf(CodeConflict, "lot %s no longer exists", id)
		}
		p.Removed = append(p.Removed, lot.clone())
		p.ReturnedBidIDs, p.DiscardedBidIDs = splitReturned(lot.Bids, p.ReturnedBidIDs, p.DiscardedBidIDs)
	}
	locks := make([]*int, 0, len(c.Add))
	location := s.bidLocations()
	for _, l := range c.Add {
		if s.LotIndex(l.ID) >= 0 {
			return nil, errorf(CodeConflict, "lot %s exists again", l.ID)
		}
		locks = append(locks, l.LockedBP)
		for _, b := range l.Bids {
			where := location[b.ID]
			switch {
			case b.returnsToQueue() && where != pendingWhere:
				return nil, errorf(CodeConflict, "bid %s is no longer pending", b.ID)
			case !b.returnsToQueue() && where != "":
				return nil, errorf(CodeConflict, "bid %s exists again", b.ID)
			}
		}
	}
	// Lot and bid caps are checked once on the result of the whole undo (DecideUndo).
	override := map[string]*int{}
	for id := range removing {
		override[id] = nil
	}
	if err := checkLockSum(CodeConflict, lockSum(s, override, locks...)); err != nil {
		return nil, err
	}
	return []Payload{p}, nil
}
