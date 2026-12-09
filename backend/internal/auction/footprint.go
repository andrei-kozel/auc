package auction

// Undo-only aspects of a lot (m4-design §4.3). They are never stored and never appear in
// Touches(): the diff and its completeness test depend on touches staying as they are.
// "lot:<id>" in a footprint means the lot's existence and its bid list.
const (
	aspectLotName EntityKind = "lotname" // the lot's name
	aspectLotPin  EntityKind = "lotpin"  // the lot's pin
	aspectLotLock EntityKind = "lotlock" // the lot's locked percentage
)

// footprint returns the aspects an event writes, for dependent detection only (m4-design
// §4.3). It is finer than Touches(): a rename writes only the lot's name, so later bids into
// that lot do not depend on it; an event that creates, removes or rewrites a lot writes every
// aspect of it.
func footprint(e Event) []EntityRef {
	switch p := e.Payload.(type) {
	case LotRenamed:
		return []EntityRef{{aspectLotName, p.LotID}}
	case LotPinned:
		return []EntityRef{{aspectLotPin, p.LotID}}
	case LotLockChanged:
		return []EntityRef{{aspectLotLock, p.LotID}}
	case LotAdded:
		return wholeLot(nil, p.Lot.ID, p.Lot.Bids)
	case LotDeleted:
		return wholeLot(nil, p.Lot.ID, p.Lot.Bids)
	case LotRestored:
		return wholeLot(nil, p.Lot.ID, p.Lot.Bids)
	case LotsMerged:
		return mergeFootprint(p)
	case MergeReverted:
		return mergeFootprint(LotsMerged(p))
	case LotsReplaced:
		var refs []EntityRef
		for _, l := range p.Removed {
			refs = wholeLot(refs, l.ID, l.Bids)
		}
		for _, l := range p.Added {
			refs = wholeLot(refs, l.ID, l.Bids)
		}
		return refs
	case RolledBack:
		return rollbackFootprint(p)
	case RollbackReverted:
		return rollbackFootprint(RolledBack(p))
	}
	// The rest already write exactly what their touches say: bid events their bids plus
	// "lot:" of every lot whose bid list changes, BidQueued its bid, TimerChanged the timer,
	// AuctionRenamed/AuctionTypeChanged the auction.
	return e.Touches()
}

// rollbackFootprint: every aspect of every lot the rollback creates, removes or changes,
// every bid in those lots or a changed queue, and the auction when its name or type changes
// (m4-design §4.3).
func rollbackFootprint(p RolledBack) []EntityRef {
	var refs []EntityRef
	if p.Meta != nil {
		refs = append(refs, auctionRef)
	}
	for _, l := range p.Removed {
		refs = wholeLot(refs, l.ID, l.Bids)
	}
	for _, l := range p.Added {
		refs = wholeLot(refs, l.ID, l.Bids)
	}
	if p.Pending != nil {
		for _, b := range p.Pending.From {
			refs = append(refs, bidRef(b.ID))
		}
		for _, b := range p.Pending.To {
			refs = append(refs, bidRef(b.ID))
		}
	}
	return refs
}

// wholeLot appends every aspect of lot id and its bids.
func wholeLot(refs []EntityRef, id string, bids []Bid) []EntityRef {
	refs = append(refs,
		lotRef(id), EntityRef{aspectLotName, id}, EntityRef{aspectLotPin, id}, EntityRef{aspectLotLock, id})
	for _, b := range bids {
		refs = append(refs, bidRef(b.ID))
	}
	return refs
}

// mergeFootprint: the sources are removed and the target changes, so every aspect of each
// (as the §4.3 table says), plus the bids that moved.
func mergeFootprint(p LotsMerged) []EntityRef {
	refs := wholeLot(nil, p.TargetLotID, nil)
	for _, s := range p.Sources {
		refs = wholeLot(refs, s.Lot.ID, nil)
	}
	for _, id := range p.MovedBidIDs {
		refs = append(refs, bidRef(id))
	}
	return refs
}
