package auction

import (
	"fmt"
	"slices"
	"testing"
)

// TestPropertyPaidBidsNeverLost is the I6 property (m3-design §2.3, §10.2): random command
// sequences with paid arrivals (receiveBid under random intake rules), undo of random groups,
// lot.delete, lots.clear, lots.replace, split, merge, refunds and provider cancellations.
// After every step, each redemption's points are exactly accounted for: Σ its records in the
// auction + Σ its records in PaidBidsRemoved events = what was paid. So a paid bid is always
// in a lot, in the queue or in a PaidBidsRemoved; no undo brings one back or takes one out;
// nothing else discards one.
func TestPropertyPaidBidsNeverLost(t *testing.T) {
	var removals, follows, undos, refusedUndos atomicCounter
	t.Run("seeds", func(t *testing.T) {
		for seed := range uint64(200) {
			t.Run(fmt.Sprint("seed-", seed), func(t *testing.T) {
				t.Parallel()
				g := newGenerator(t, seed+40_000)
				h := g.h
				h.intake = []IntakeRules{
					{}, {AutoAdd: AutoAddWhenMatches}, {AutoAdd: AutoAddAlways},
					{AutoAdd: AutoAddAlways, NameFrom: NameFromUsername},
					{AutoAdd: AutoAddAlways, AI: AIIntake{On: true, AutoRefund: true}},
				}[seed%5]
				paid := map[string]int64{}
				var ids []string
				for step := range 150 {
					if h.state.Status != StatusLive {
						break
					}
					from := len(h.log)
					switch r := g.rng.IntN(10); {
					case r < 3:
						id := fmt.Sprintf("in-%d", len(ids))
						in := incoming(id, int64(g.rng.IntN(900)+1), "")
						if l, ok := g.pickLot(); ok && g.rng.IntN(2) == 0 {
							in.Message = l.Name
						} else {
							in.Message = fmt.Sprint("game ", g.rng.IntN(4))
						}
						in.Nickname = fmt.Sprint("viewer ", g.rng.IntN(3))
						if _, err := h.try(twitch, ReceiveBidCommand(in)); err == nil {
							paid[id] = in.Amount
							ids = append(ids, id)
						}
					case r == 3 && len(ids) > 0:
						n := 1 + g.rng.IntN(3)
						pick := map[string]bool{}
						for range n {
							pick[ids[g.rng.IntN(len(ids))]] = true
						}
						var list []string
						for id := range pick {
							list = append(list, id)
						}
						slices.Sort(list)
						_, _ = h.try(streamer, RefundCommand(list))
					case r == 4 && len(ids) > 0:
						_, _ = h.try(twitch, CanceledOnTwitchCommand(ids[g.rng.IntN(len(ids))]))
					case r == 5 && len(h.log) > 1:
						target := h.log[g.rng.IntN(len(h.log))]
						if target.Causation != 0 {
							break
						}
						group := append([]int64{target.Seq}, dependents(h.log, []int64{target.Seq})...)
						if _, err := h.undo(streamer, group...); err != nil {
							refusedUndos.add(1)
						} else {
							undos.add(1)
						}
					default:
						actor, cmd := g.command()
						_, _ = h.try(actor, cmd)
					}
					evs := h.log[from:]
					checkPaidStep(t, evs)
					for _, e := range evs {
						switch p := e.Payload.(type) {
						case PaidBidsRemoved:
							removals.add(1)
						case LotDeleted:
							if p.PaidRemoved {
								follows.add(1)
							}
						case LotsReplaced:
							if p.PaidRemoved {
								follows.add(1)
							}
						}
					}
					checkPaidLedger(t, h, paid, fmt.Sprint("step ", step))
				}
				replayEquals(t, h)
			})
		}
	})
	if removals.load() == 0 || follows.load() == 0 || undos.load() == 0 || refusedUndos.load() == 0 {
		t.Fatalf("removals %d (with lot removals %d), undos %d, refused undos %d: widen the generator",
			removals.load(), follows.load(), undos.load(), refusedUndos.load())
	}
	t.Logf("removals %d (with lot removals %d), undos %d, refused undos %d", removals.load(), follows.load(), undos.load(), refusedUndos.load())
}

// checkPaidLedger: per redemption, Σ in the auction + Σ removed by PaidBidsRemoved = paid.
func checkPaidLedger(t *testing.T, h *harness, paid map[string]int64, where string) {
	t.Helper()
	got := map[string]int64{}
	for _, e := range h.log {
		if p, ok := e.Payload.(PaidBidsRemoved); ok {
			for _, r := range p.Redemptions {
				for _, rb := range r.Removed {
					got[rb.Bid.InboxID] += rb.Bid.Amount
				}
			}
		}
	}
	see := func(b Bid) {
		if b.InboxID != "" {
			got[b.InboxID] += b.Amount
		}
	}
	for _, l := range h.state.Lots {
		for _, b := range l.Bids {
			see(b)
		}
	}
	for _, b := range h.state.Pending {
		see(b)
	}
	for id, amount := range paid {
		if got[id] != amount {
			t.Fatalf("%s: redemption %s accounts for %d of %d points", where, id, got[id], amount)
		}
	}
}

// checkPaidStep checks the events of one command: no BidRemoved of a paid bid, nothing
// discards one, an undo never removes one, and a LotDeleted/LotsReplaced that holds paid
// records is marked paidRemoved and followed by the PaidBidsRemoved that takes them out.
func checkPaidStep(t *testing.T, events []Event) {
	t.Helper()
	removed := map[string]bool{}
	for _, e := range events {
		if p, ok := e.Payload.(PaidBidsRemoved); ok {
			if e.Causation != 0 {
				t.Fatalf("seq %d: an undo removed paid bids", e.Seq)
			}
			for _, r := range p.Redemptions {
				for _, rb := range r.Removed {
					removed[rb.Bid.ID] = true
				}
			}
		}
	}
	held := func(seq int64, lots []Lot, discarded []string, paidRemoved bool) {
		gone := toSet(discarded)
		for _, l := range lots {
			for _, b := range l.Bids {
				if !isPaid(b) {
					continue
				}
				switch {
				case gone[b.ID]:
					t.Fatalf("seq %d discards paid bid %s", seq, b.ID)
				case paidRemoved && !removed[b.ID]:
					t.Fatalf("seq %d: paid bid %s is not taken out by the command's PaidBidsRemoved", seq, b.ID)
				case !paidRemoved:
					t.Fatalf("seq %d holds paid bid %s without paidRemoved", seq, b.ID)
				}
			}
		}
	}
	for _, e := range events {
		switch p := e.Payload.(type) {
		case BidRemoved:
			if isPaid(p.Bid) {
				t.Fatalf("seq %d: BidRemoved of paid bid %s", e.Seq, p.Bid.ID)
			}
		case LotDeleted:
			held(e.Seq, []Lot{p.Lot}, p.DiscardedBidIDs, p.PaidRemoved)
		case LotsReplaced:
			held(e.Seq, p.Removed, p.DiscardedBidIDs, p.PaidRemoved)
			if e.Causation != 0 && p.PaidRemoved {
				t.Fatalf("seq %d: an undo marked paidRemoved", e.Seq)
			}
		}
	}
}

// TestNoInverseRemovesAPaidBid checks Invert directly on every event a long random run
// produced: no inverse of any event is a command that takes a paid record out.
func TestNoInverseRemovesAPaidBid(t *testing.T) {
	for seed := range uint64(40) {
		g := newGenerator(t, seed+50_000)
		g.h.intake = IntakeRules{AutoAdd: AutoAddAlways}
		for i := range 150 {
			if g.h.state.Status != StatusLive {
				break
			}
			if i%3 == 0 {
				in := incoming(fmt.Sprintf("s%d-%d", seed, i), int64(g.rng.IntN(500)+1), fmt.Sprint("game ", g.rng.IntN(4)))
				_, _ = g.h.try(twitch, ReceiveBidCommand(in))
				continue
			}
			actor, cmd := g.command()
			_, _ = g.h.try(actor, cmd)
		}
		for _, e := range g.h.log {
			cmds, err := Invert(e)
			if err != nil {
				continue
			}
			for _, c := range cmds {
				if removesPaid(e, c) {
					t.Fatalf("seed %d: Invert(%s seq %d) = %T %+v removes a paid bid", seed, e.Type, e.Seq, c, c)
				}
			}
		}
	}
}

// removesPaid reports an inverse command that could take a paid record out of the auction:
// a removal of a paid arrival, or a wire removal command carrying a paidBids choice (without
// one, decide refuses to remove paid bids, and DecideUndo turns that into a conflict).
func removesPaid(e Event, c Command) bool {
	switch c := c.(type) {
	case removeQueued:
		p, _ := e.Payload.(BidQueued)
		return isPaid(p.Bid)
	case RemoveBid:
		p, _ := e.Payload.(BidPlaced)
		return isPaid(p.Bid) || c.PaidBids != ""
	case DeleteLot:
		return c.PaidBids != ""
	case ClearLots:
		return c.PaidBids != ""
	case ReplaceLots:
		return c.PaidBids != ""
	case DeletePendingBid:
		return c.PaidBids != ""
	case refundBids, twitchCanceled:
		return true
	}
	return false
}
