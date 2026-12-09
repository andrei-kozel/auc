package history

import (
	"fmt"
	"time"

	"auc/backend/internal/auction"
)

// Test fixtures for Build: hand-made ended snapshots that pass auction.Check. Names start
// with "bf" so they never collide with other tests of the package.

var bfT0 = time.Date(2026, 11, 2, 18, 0, 0, 0, time.UTC)

type bfAuction struct{ a auction.Auction }

func bfNew(id, typ string) *bfAuction {
	a := auction.New(id, "s-1", typ)
	a.Name = "Auction " + id
	a.CreatedAt = bfT0
	return &bfAuction{a: a}
}

// lot adds a lot with the given bids; its total is their sum.
func (f *bfAuction) lot(id, name string, bids ...auction.Bid) *bfAuction {
	l := auction.Lot{ID: id, Number: f.a.NextLotNumber, Name: name, Bids: bids}
	if l.Bids == nil {
		l.Bids = []auction.Bid{}
	}
	l.Total = l.Sum()
	f.a.NextLotNumber++
	f.a.Lots = append(f.a.Lots, l)
	f.a.BidCount += len(bids)
	return f
}

func (f *bfAuction) with(mod func(l *auction.Lot)) *bfAuction {
	mod(&f.a.Lots[len(f.a.Lots)-1])
	return f
}

// endTop ends the auction with lotID as the top-bid winner ("" = method none).
func (f *bfAuction) endTop(lotID string) auction.Auction {
	f.a.Status, f.a.EndedAt, f.a.Seq = auction.StatusEnded, bfT0.Add(90*time.Minute), 100
	if lotID == "" {
		f.a.Winner = &auction.Winner{Method: auction.EndNone}
		return f.a
	}
	eff := auction.Effective(f.a.Lots)
	i := f.a.LotIndex(lotID)
	w := auction.Winner{LotID: lotID, LotName: f.a.Lots[i].Name, Total: f.a.Lots[i].Total, Effective: eff[i], Method: auction.EndTopBid}
	for _, e := range eff {
		w.PoolTotal += e
		if e <= eff[i] {
			w.AtOrBelow += e
		}
	}
	if w.PoolTotal == 0 {
		w.AtOrBelow = 0
	}
	f.a.Winner = &w
	return f.a
}

// endWheel ends the auction with a confirmed spin landing on lotID.
func (f *bfAuction) endWheel(lotID string) auction.Auction {
	slots := auction.AuctionSlots(f.a)
	var total, ticket, atOrBelow int64
	win := -1
	for i, s := range slots {
		if s.Key == lotID {
			win, ticket = i, total
		}
		total += s.Weight
	}
	if win < 0 {
		panic("endWheel: lot has no weight")
	}
	for _, s := range slots {
		if s.Weight <= slots[win].Weight {
			atOrBelow += s.Weight
		}
	}
	f.a.Spin = &auction.Spin{
		ID: "spin-1", Seq: 90, Slots: slots, Total: total, Ticket: ticket, WinnerIndex: win,
		AtOrBelow: atOrBelow, Dividing: 1, StartAt: bfT0.Add(80 * time.Minute), DurationMs: auction.MinSpinMs,
	}
	f.a.Status, f.a.EndedAt, f.a.Seq = auction.StatusEnded, bfT0.Add(90*time.Minute), 100
	f.a.Winner = &auction.Winner{
		LotID: lotID, LotName: f.a.Lots[f.a.LotIndex(lotID)].Name, Total: f.a.Lots[f.a.LotIndex(lotID)].Total,
		Effective: slots[win].Weight, Method: auction.EndWheel, PoolTotal: total, AtOrBelow: atOrBelow, SpinSeq: 90,
	}
	return f.a
}

// bfBid is a bid record; minute offsets its creation time from bfT0.
func bfBid(id, participant string, amount int64, src auction.Source, minute int) auction.Bid {
	return auction.Bid{
		ID: id, ParticipantID: participant, Amount: amount, Source: src,
		CreatedAt: bfT0.Add(time.Duration(minute) * time.Minute), PlacedBy: "auto",
	}
}

// bfSplit returns n parts of one original bid (the parts share SplitGroupID).
func bfSplit(group, participant string, src auction.Source, minute int, amounts ...int64) []auction.Bid {
	out := make([]auction.Bid, len(amounts))
	for i, a := range amounts {
		out[i] = bfBid(fmt.Sprintf("%s-p%d", group, i+1), participant, a, src, minute)
		out[i].SplitGroupID = group
	}
	return out
}

func bfStaff(ids ...string) func(string) bool {
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return func(id string) bool { return set[id] }
}

func bfPtr[T any](v T) *T { return &v }
