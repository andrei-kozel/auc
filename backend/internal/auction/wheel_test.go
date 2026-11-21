package auction

import (
	"math"
	"slices"
	"testing"
)

func TestPickWinnerBoundaries(t *testing.T) {
	weights := []int64{3, 0, 2} // tickets 0-2 -> 0, 3-4 -> 2; the empty slot never wins
	want := []int{0, 0, 0, 2, 2}
	for ticket, w := range want {
		got, err := PickWinner(weights, uint64(ticket))
		if err != nil || got != w {
			t.Errorf("ticket %d: got %d, %v; want %d", ticket, got, err, w)
		}
	}
	if total, err := WheelTotal(weights); err != nil || total != 5 {
		t.Errorf("WheelTotal = %d, %v; want 5", total, err)
	}
}

func TestPickWinnerShareIsExact(t *testing.T) {
	// Enumerating every ticket gives each slot exactly its weight: chance = share of total.
	weights := []int64{1000, 500, 250, 1}
	total, err := WheelTotal(weights)
	if err != nil {
		t.Fatal(err)
	}
	counts := make([]int64, len(weights))
	for ticket := range total {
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
		weights   []int64
		ticket    uint64
		badWeight bool // WheelTotal rejects the weights too
	}{
		"empty":        {nil, 0, true},
		"all zero":     {[]int64{0, 0}, 0, true},
		"negative":     {[]int64{5, -1}, 0, true},
		"overflow":     {[]int64{math.MaxInt64, math.MaxInt64, 2}, 0, true},
		"out of range": {[]int64{5}, 5, false},
	}
	for name, c := range cases {
		if _, err := PickWinner(c.weights, c.ticket); CodeOf(err) != CodeInvalid {
			t.Errorf("%s: PickWinner err = %v, want invalid", name, err)
		}
		_, err := WheelTotal(c.weights)
		if c.badWeight && CodeOf(err) != CodeInvalid {
			t.Errorf("%s: WheelTotal err = %v, want invalid", name, err)
		}
		if !c.badWeight && err != nil {
			t.Errorf("%s: WheelTotal err = %v, want none", name, err)
		}
	}
}

func TestWheelTotalAtUint64Limit(t *testing.T) {
	// Two MaxInt64 weights and one more ticket fill uint64 exactly; the last ticket still lands.
	weights := []int64{math.MaxInt64, math.MaxInt64, 1}
	total, err := WheelTotal(weights)
	if err != nil || total != math.MaxUint64 {
		t.Fatalf("WheelTotal = %d, %v; want MaxUint64", total, err)
	}
	if i, err := PickWinner(weights, math.MaxUint64-1); err != nil || i != 2 {
		t.Fatalf("last ticket: got %d, %v; want slot 2", i, err)
	}
}

// TestSegmentsDividing checks m2-design §2.3 by hand: 700 + six slots of 50 with d = 4. The
// 700 slot (70 %) is cut into 4 pieces with rounds 0..3; the 50s (5 %) stay whole with
// rounds 0,1,2,3,0,1 by rank; sorted by (round, slot, piece).
func TestSegmentsDividing(t *testing.T) {
	sp := Spin{Slots: []WheelSlot{{Weight: 700}, {Weight: 50}, {Weight: 50}, {Weight: 50}, {Weight: 50}, {Weight: 50}, {Weight: 50}}, Total: 1000, Dividing: 4}
	want := []Segment{
		{Slot: 0, Piece: 0, From: 0, Len: 175}, {Slot: 1, From: 175, Len: 50}, {Slot: 5, From: 225, Len: 50},
		{Slot: 0, Piece: 1, From: 275, Len: 175}, {Slot: 2, From: 450, Len: 50}, {Slot: 6, From: 500, Len: 50},
		{Slot: 0, Piece: 2, From: 550, Len: 175}, {Slot: 3, From: 725, Len: 50},
		{Slot: 0, Piece: 3, From: 775, Len: 175}, {Slot: 4, From: 950, Len: 50},
	}
	if got := sp.Segments(); !slices.Equal(got, want) {
		t.Fatalf("segments =\n%+v\nwant\n%+v", got, want)
	}
	// Ticket 400 is offset 400 of slot 0: piece 2 covers [350, 525), so it stops 50 into it.
	sp.Ticket = 400
	if got := sp.StopPos(); got != 550+50 {
		t.Fatalf("StopPos = %d, want 600", got)
	}
	// Ticket 999 is the last position of slot 6, drawn at [500, 550).
	sp.Ticket = 999
	if got := sp.StopPos(); got != 549 {
		t.Fatalf("StopPos = %d, want 549", got)
	}
	// Uneven pieces: 10 cut in 3 → offsets [0,3), [3,6), [6,10).
	sp = Spin{Slots: []WheelSlot{{Weight: 10}}, Total: 10, Dividing: 3}
	if got := sp.Segments(); !slices.Equal(got, []Segment{{0, 0, 0, 3}, {0, 1, 3, 3}, {0, 2, 6, 4}}) {
		t.Fatalf("uneven pieces = %+v", got)
	}
}

func TestSegmentsDividingThresholds(t *testing.T) {
	pieces := func(sp Spin) map[int]int {
		out := map[int]int{}
		for _, sg := range sp.Segments() {
			out[sg.Slot]++
		}
		return out
	}
	// Exactly 10 % is cut, just below is not; a slot lighter than d is never cut.
	sp := Spin{Slots: []WheelSlot{{Weight: 1_000}, {Weight: 999}, {Weight: 8_001}}, Total: 10_000, Dividing: 2}
	if got := pieces(sp); got[0] != 2 || got[1] != 1 || got[2] != 2 {
		t.Fatalf("pieces per slot = %v, want 2/1/2 (10 %% cut, 9.99 %% not)", got)
	}
	sp = Spin{Slots: []WheelSlot{{Weight: 7}, {Weight: 1}}, Total: 8, Dividing: 8}
	if got := pieces(sp); got[0] != 1 || got[1] != 1 {
		t.Fatalf("pieces = %v: a slot of weight 7 < d = 8 must stay whole", got)
	}
	// Dividing 1 never cuts; the bound n + 10·(d−1) holds with ten 10 % slots.
	ten := make([]WheelSlot, 10)
	for i := range ten {
		ten[i] = WheelSlot{Weight: 100}
	}
	if got := len((Spin{Slots: ten, Total: 1_000, Dividing: 1}).Segments()); got != 10 {
		t.Fatalf("d = 1: %d segments, want 10", got)
	}
	if got := len((Spin{Slots: ten, Total: 1_000, Dividing: MaxDividing}).Segments()); got != 10+10*(MaxDividing-1) {
		t.Fatalf("d = 8: %d segments, want %d", got, 10+10*(MaxDividing-1))
	}
	// Near MaxWheelTotal, w·10000 overflows int64; the share test must still be exact.
	big := Spin{Slots: []WheelSlot{{Weight: MaxWheelTotal - 1}, {Weight: 1}}, Total: MaxWheelTotal, Dividing: 8}
	segs := big.Segments()
	if got := pieces(big); got[0] != 8 || got[1] != 1 || segs[len(segs)-1].From+segs[len(segs)-1].Len != MaxWheelTotal {
		t.Fatalf("huge wheel: pieces %v, segments %+v", got, segs)
	}
}
