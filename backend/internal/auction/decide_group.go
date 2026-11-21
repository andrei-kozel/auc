package auction

import (
	"cmp"
	"slices"
)

// Split and merge (M1-06). Both keep every bid record: a split replaces one pending bid by
// parts that share its participant and message (SplitGroupID), a merge moves whole bid
// records into the target lot.

func decideSplitBid(s *Auction, c SplitBid, ctx DecideContext) ([]Payload, error) {
	j := s.PendingIndex(c.BidID)
	if j < 0 {
		return nil, errorf(CodeNotFound, "pending bid %s", c.BidID)
	}
	src := s.Pending[j]
	if n := len(c.Parts); n < 2 || n > MaxSplitParts {
		return nil, errorf(CodeInvalid, "a split needs 2..%d parts", MaxSplitParts)
	}
	seen := map[string]bool{}
	var sum int64
	for _, p := range c.Parts {
		if seen[p.LotID] {
			return nil, errorf(CodeInvalid, "lot %s appears twice in the split", p.LotID)
		}
		seen[p.LotID] = true
		if err := checkAmount(p.Amount, 1); err != nil {
			return nil, err
		}
		sum += p.Amount
	}
	if sum != src.Amount {
		return nil, errorf(CodeInvalid, "parts sum to %d, the bid is %d", sum, src.Amount)
	}
	for _, p := range c.Parts {
		lot, ok := s.Lot(p.LotID)
		if !ok {
			return nil, errorf(CodeNotFound, "lot %s", p.LotID)
		}
		if _, ok := addAmount(lot.Total, p.Amount); !ok {
			return nil, errorf(CodeInvalid, "lot %s total would overflow", p.LotID)
		}
	}
	if err := checkBidCap(s, ctx, len(c.Parts)-1); err != nil {
		return nil, err
	}
	out := BidSplit{Source: cloneBid(src), SourceIndex: j, Parts: make([]SplitPartBid, len(c.Parts))}
	for i, p := range c.Parts {
		part := cloneBid(src)
		part.ID = ctx.NewID()
		part.Amount = p.Amount
		part.OriginalAmount, part.Currency = nil, "" // the original payment stays on the source record
		part.PlacedBy = placedBy(ctx)
		part.SplitGroupID = src.TextKey()
		out.Parts[i] = SplitPartBid{LotID: p.LotID, Bid: part}
	}
	return []Payload{out}, nil
}

func decideUnsplit(s *Auction, c unsplit) ([]Payload, error) {
	p := c.Split
	if _, where := s.findBid(p.Source.ID); where != "" {
		return nil, errorf(CodeConflict, "bid %s exists again", p.Source.ID)
	}
	for _, part := range p.Parts {
		lot, ok := s.Lot(part.LotID)
		if !ok || bidIndex(lot.Bids, part.Bid.ID) < 0 {
			return nil, errorf(CodeConflict, "split part %s is no longer in lot %s", part.Bid.ID, part.LotID)
		}
		if t, ok := subAmount(lot.Total, part.Bid.Amount); !ok || t < 0 {
			return nil, errorf(CodeConflict, "taking part %s back would make lot %s negative", part.Bid.ID, part.LotID)
		}
	}
	return []Payload{SplitReverted(p.clone())}, nil
}

func decideMergeLots(s *Auction, c MergeLots, ctx DecideContext) ([]Payload, error) {
	target, ok := s.Lot(c.TargetLotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.TargetLotID)
	}
	total := target.Total
	if n := len(c.SourceLotIDs); n < 1 || n > MaxMergeSources {
		return nil, errorf(CodeInvalid, "a merge needs 1..%d source lots", MaxMergeSources)
	}
	seen := map[string]bool{c.TargetLotID: true}
	out := LotsMerged{TargetLotID: c.TargetLotID, MovedBidIDs: []string{}}
	for _, id := range c.SourceLotIDs {
		if seen[id] {
			return nil, errorf(CodeInvalid, "lot %s appears twice or is the target", id)
		}
		seen[id] = true
		i := s.LotIndex(id)
		if i < 0 {
			return nil, errorf(CodeNotFound, "lot %s", id)
		}
		if total, ok = addAmount(total, s.Lots[i].Total); !ok {
			return nil, errorf(CodeInvalid, "lot %s total would overflow", c.TargetLotID)
		}
		out.Sources = append(out.Sources, MergeSource{Lot: s.Lots[i].clone(), Index: i})
	}
	slices.SortFunc(out.Sources, func(a, b MergeSource) int { return cmp.Compare(a.Index, b.Index) })
	for _, src := range out.Sources {
		for _, b := range src.Lot.Bids {
			out.MovedBidIDs = append(out.MovedBidIDs, b.ID)
		}
	}
	return []Payload{out}, nil
}

func decideUnmerge(s *Auction, c unmerge, ctx DecideContext) ([]Payload, error) {
	p := c.Merge
	target, ok := s.Lot(p.TargetLotID)
	if !ok {
		return nil, errorf(CodeConflict, "lot %s no longer exists", p.TargetLotID)
	}
	inTarget := toSet(bidIDs(target.Bids))
	var movedTotal int64
	locks := make([]*int, 0, len(p.Sources))
	for _, src := range p.Sources {
		if s.LotIndex(src.Lot.ID) >= 0 {
			return nil, errorf(CodeConflict, "lot %s exists again", src.Lot.ID)
		}
		for _, b := range src.Lot.Bids {
			if !inTarget[b.ID] {
				return nil, errorf(CodeConflict, "bid %s is no longer in lot %s", b.ID, p.TargetLotID)
			}
			if movedTotal, ok = addAmount(movedTotal, b.Amount); !ok {
				return nil, errorf(CodeConflict, "unmerging would overflow lot %s", src.Lot.ID)
			}
		}
		locks = append(locks, src.Lot.LockedBP)
	}
	if t, ok := subAmount(target.Total, movedTotal); !ok || t < 0 {
		return nil, errorf(CodeConflict, "unmerging would make lot %s negative", p.TargetLotID)
	}
	if err := checkLockSum(CodeConflict, lockSum(s, nil, locks...)); err != nil {
		return nil, err
	}
	return []Payload{MergeReverted(p.clone())}, nil
}

// clone deep-copies a split, so the SplitReverted an undo returns shares nothing with the
// BidSplit in the log (M1 review L22).
func (p BidSplit) clone() BidSplit {
	out := p
	out.Source = cloneBid(p.Source)
	out.Parts = make([]SplitPartBid, len(p.Parts))
	for i, part := range p.Parts {
		out.Parts[i] = SplitPartBid{LotID: part.LotID, Bid: cloneBid(part.Bid)}
	}
	return out
}

// clone deep-copies a merge (see BidSplit.clone).
func (p LotsMerged) clone() LotsMerged {
	out := p
	out.Sources = make([]MergeSource, len(p.Sources))
	for i, src := range p.Sources {
		out.Sources[i] = MergeSource{Lot: src.Lot.clone(), Index: src.Index}
	}
	out.MovedBidIDs = slices.Clone(p.MovedBidIDs)
	return out
}

func bidIDs(bids []Bid) []string {
	out := make([]string, len(bids))
	for i, b := range bids {
		out[i] = b.ID
	}
	return out
}
