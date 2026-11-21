package auction

// Clear all, load and import (M1-10). One LotsReplaced event removes and/or appends lots;
// paid bids and queue entries of removed lots go back to the queue, other manual bids are
// discarded, and a loaded lot's amount becomes one manual bid by the loading user.

func decideClearLots(s *Auction) ([]Payload, error) {
	if len(s.Lots) == 0 {
		return nil, nil
	}
	p := LotsReplaced{Reason: ReplaceReasonClear, Removed: cloneLots(s.Lots), Added: []Lot{}}
	for _, l := range s.Lots {
		p.ReturnedBidIDs, p.DiscardedBidIDs = splitReturned(l.Bids, p.ReturnedBidIDs, p.DiscardedBidIDs)
	}
	return []Payload{p}, nil
}

func decideReplaceLots(s *Auction, c ReplaceLots, ctx DecideContext) ([]Payload, error) {
	if c.Mode != ReplaceModeReplace && c.Mode != ReplaceModeAppend {
		return nil, errorf(CodeInvalid, "mode must be replace or append")
	}
	if c.Reason != ReplaceReasonLoad && c.Reason != ReplaceReasonImport {
		return nil, errorf(CodeInvalid, "reason must be load or import")
	}
	if c.SourceName != "" {
		if _, err := cleanText("source name", c.SourceName, MaxAuctionNameLength); err != nil {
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

	p := LotsReplaced{Reason: c.Reason, Removed: []Lot{}, Added: make([]Lot, 0, len(c.Lots))}
	if replace {
		p.Removed = cloneLots(s.Lots)
		for _, l := range s.Lots {
			p.ReturnedBidIDs, p.DiscardedBidIDs = splitReturned(l.Bids, p.ReturnedBidIDs, p.DiscardedBidIDs)
		}
	}
	locks := make([]*int, 0, len(c.Lots))
	newBids := 0
	maxAmount := maxLotAmount(ctx)
	for i, sl := range c.Lots {
		lot, err := savedLot(s, sl, i, maxAmount)
		if err != nil {
			return nil, err
		}
		if sl.Amount > 0 {
			if ctx.ActorParticipantID == "" {
				return nil, errorf(CodeInvalid, "a manual bid needs the actor's participant")
			}
			newBids += bidChunks(sl.Amount)
		}
		locks = append(locks, lot.LockedBP)
		p.Added = append(p.Added, lot)
	}
	sum := lockSum(&Auction{}, nil, locks...)
	if !replace {
		sum = lockSum(s, nil, locks...)
	}
	if err := checkLockSum(CodeInvalid, sum); err != nil {
		return nil, err
	}
	if limit := ctx.Entitlements.maxBids(); s.BidCount-len(p.DiscardedBidIDs)+newBids > limit {
		return nil, limitError(LimitBids, "the auction would have more than %d bids", limit)
	}
	// Ids and the bid records are made only after every check passed. A total above
	// MaxBidAmount (a saved table of a big lot) becomes several manual bids.
	for i, sl := range c.Lots {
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
	return []Payload{p}, nil
}

// bidChunks is the number of manual bids of at most MaxBidAmount that make up amount.
func bidChunks(amount int64) int {
	return int((amount + MaxBidAmount - 1) / MaxBidAmount)
}

// maxLotAmount bounds a saved lot's amount: every bid at the cap at MaxBidAmount.
func maxLotAmount(ctx DecideContext) int64 {
	n := int64(ctx.Entitlements.maxBids())
	if n > (1<<63-1)/MaxBidAmount {
		return 1<<63 - 1 - MaxBidAmount
	}
	return n * MaxBidAmount
}

// savedLot validates one SavedLot and turns it into a lot without id and bids. Lots take the
// auction's type (lot types are edited in M6); pin, lock and links are copied.
//
// SavedLot.Type and ReplaceLots.SourceName are deliberately ignored (team decision): a
// loaded lot takes the auction's type, and the source name is not part of LotsReplaced.
func savedLot(s *Auction, sl SavedLot, i int, maxAmount int64) (Lot, error) {
	name, err := cleanText("lot name", sl.Name, MaxLotNameLength)
	if err != nil {
		return Lot{}, errorf(CodeInvalid, "lot %d: %v", i+1, err.(*Error).Msg)
	}
	if sl.Amount < 0 || sl.Amount > maxAmount {
		return Lot{}, errorf(CodeInvalid, "lot %d: amount must be 0..%d", i+1, maxAmount)
	}
	if !validBP(sl.LockedBP) {
		return Lot{}, errorf(CodeInvalid, "lot %d: lockedBp must be 1..%d", i+1, MaxBP-1)
	}
	links, err := cleanLinks(sl.Links)
	if err != nil {
		return Lot{}, errorf(CodeInvalid, "lot %d: %v", i+1, err.(*Error).Msg)
	}
	return Lot{
		Number: s.NextLotNumber + i, Name: name, Type: s.Type, Links: links,
		Pinned: sl.Pinned, LockedBP: cloneBP(sl.LockedBP), Bids: []Bid{},
	}, nil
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
	newRecords := 0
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
			case where == "":
				newRecords++
			}
		}
	}
	if limit := ctx.Entitlements.maxLots(); len(s.Lots)-len(c.RemoveIDs)+len(c.Add) > limit {
		return nil, limitError(LimitLots, "the auction would have more than %d lots", limit)
	}
	if limit := ctx.Entitlements.maxBids(); s.BidCount-len(p.DiscardedBidIDs)+newRecords > limit {
		return nil, limitError(LimitBids, "the auction would have more than %d bids", limit)
	}
	override := map[string]*int{}
	for id := range removing {
		override[id] = nil
	}
	if err := checkLockSum(CodeConflict, lockSum(s, override, locks...)); err != nil {
		return nil, err
	}
	return []Payload{p}, nil
}
