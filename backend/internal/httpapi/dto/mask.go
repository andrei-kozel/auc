package dto

import "auc/backend/internal/auction"

// Masking for the `masked` audience: moderators without View amounts (m4-design §6.3).
// Server-only: excluded from the generated TypeScript (tygo.yaml).
//
// A masked bid has no amount, original amount or currency. Lot totals and effective amounts,
// chances, wheel weights, nicknames and messages stay (SPEC "Who sees what"). These are pure
// DTO transforms: they never mutate their input, which other audiences share.

// MaskBid returns b without its per-bid amount fields.
func MaskBid(b Bid) Bid {
	b.Amount, b.OriginalAmount, b.Currency = nil, nil, ""
	return b
}

// MaskState returns a copy of s whose bids carry no amounts. The lots and the queue are
// copied; everything else is shared with s (read-only).
func MaskState(s AuctionState) AuctionState {
	lots := make([]Lot, len(s.Lots))
	for i, l := range s.Lots {
		lots[i] = maskLot(l)
	}
	s.Lots = lots
	s.Pending = maskBids(s.Pending)
	return s
}

// MaskAmounts returns a copy of e whose ops carry no bid amounts: `bid.add`, the bids of
// `lot.add` and the state of `reset`. No other op carries a bid.
func MaskAmounts(e LiveEvent) LiveEvent {
	ops := make([]Op, len(e.Ops))
	for i, op := range e.Ops {
		if op.Bid != nil {
			b := MaskBid(*op.Bid)
			op.Bid = &b
		}
		if op.Lot != nil {
			l := maskLot(*op.Lot)
			op.Lot = &l
		}
		if op.State != nil {
			st := MaskState(*op.State)
			op.State = &st
		}
		ops[i] = op
	}
	e.Ops = ops
	return e
}

func maskLot(l Lot) Lot {
	l.Bids = maskBids(l.Bids)
	return l
}

func maskBids(in []Bid) []Bid {
	if in == nil {
		return nil
	}
	out := make([]Bid, len(in))
	for i, b := range in {
		out[i] = MaskBid(b)
	}
	return out
}

// MaskChanges returns the log changes without bid amounts (auction.Change Field "amount" on
// Entity "bid"). The input is not changed.
func MaskChanges(in []auction.Change) []auction.Change {
	out := make([]auction.Change, 0, len(in))
	for _, c := range in {
		if c.Entity == auction.ChangeEntityBid && c.Field == auction.ChangeFieldAmount {
			continue
		}
		out = append(out, c)
	}
	return out
}
