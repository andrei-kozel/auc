package auction

import "testing"

func TestLotTotalSumsBids(t *testing.T) {
	lot := Lot{Bids: []Bid{{Amount: 1000}, {Amount: 500}}}
	if got := lot.Total(); got != 1500 {
		t.Fatalf("Total() = %d, want 1500", got)
	}
}
