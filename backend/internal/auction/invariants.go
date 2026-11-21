package auction

import "fmt"

// Check verifies the invariants every state must satisfy. Tests run it after every event;
// the actor may run it after loading a snapshot.
//
//   - every lot total equals the sum of its bid records (SPEC "Bid data model"), computed
//     without int64 overflow, and is not negative (m1-design OP-1: single bids may be
//     negative manual adjustments, a lot total may not)
//   - lot ids and numbers are unique, and numbers are below NextLotNumber
//   - bid ids are unique across lots and the pending queue
//   - BidCount equals the number of bid records
func Check(s Auction) error {
	lotIDs := map[string]bool{}
	numbers := map[int]bool{}
	bidIDs := map[string]bool{}
	count := 0
	seeBid := func(b Bid, where string) error {
		if bidIDs[b.ID] {
			return fmt.Errorf("bid %s appears twice (%s)", b.ID, where)
		}
		bidIDs[b.ID] = true
		count++
		return nil
	}
	for _, l := range s.Lots {
		if lotIDs[l.ID] {
			return fmt.Errorf("lot id %s appears twice", l.ID)
		}
		lotIDs[l.ID] = true
		if numbers[l.Number] || l.Number <= 0 || l.Number >= s.NextLotNumber {
			return fmt.Errorf("lot %s has invalid or duplicate number %d (next %d)", l.ID, l.Number, s.NextLotNumber)
		}
		numbers[l.Number] = true
		sum, ok := sumBids(l.Bids)
		if !ok {
			return fmt.Errorf("lot %s: sum of bids overflows int64", l.ID)
		}
		if l.Total != sum {
			return fmt.Errorf("lot %s total %d != sum of bids %d", l.ID, l.Total, sum)
		}
		if l.Total < 0 {
			return fmt.Errorf("lot %s total %d is negative", l.ID, l.Total)
		}
		for _, b := range l.Bids {
			if err := seeBid(b, "lot "+l.ID); err != nil {
				return err
			}
		}
	}
	for _, b := range s.Pending {
		if err := seeBid(b, "pending"); err != nil {
			return err
		}
	}
	if count != s.BidCount {
		return fmt.Errorf("BidCount %d != %d bid records", s.BidCount, count)
	}
	return nil
}
