package auction

import "testing"

func TestPickWinnerBoundaries(t *testing.T) {
	weights := []int64{3, 0, 2} // tickets 0-2 -> 0, 3-4 -> 2; the empty slot never wins
	want := []int{0, 0, 0, 2, 2}
	for ticket, w := range want {
		got, err := PickWinner(weights, uint64(ticket))
		if err != nil || got != w {
			t.Errorf("ticket %d: got %d, %v; want %d", ticket, got, err, w)
		}
	}
	if WheelTotal(weights) != 5 {
		t.Errorf("WheelTotal = %d, want 5", WheelTotal(weights))
	}
}

func TestPickWinnerShareIsExact(t *testing.T) {
	// Enumerating every ticket gives each slot exactly its weight: chance = share of total.
	weights := []int64{1000, 500, 250, 1}
	counts := make([]int64, len(weights))
	for ticket := range WheelTotal(weights) {
		i, err := PickWinner(weights, ticket)
		if err != nil {
			t.Fatal(err)
		}
		counts[i]++
	}
	for i := range weights {
		if counts[i] != weights[i] {
			t.Errorf("slot %d won %d tickets, want %d", i, counts[i], weights[i])
		}
	}
}

func TestPickWinnerErrors(t *testing.T) {
	cases := map[string]struct {
		weights []int64
		ticket  uint64
	}{
		"empty":        {nil, 0},
		"all zero":     {[]int64{0, 0}, 0},
		"negative":     {[]int64{5, -1}, 0},
		"out of range": {[]int64{5}, 5},
	}
	for name, c := range cases {
		if _, err := PickWinner(c.weights, c.ticket); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
