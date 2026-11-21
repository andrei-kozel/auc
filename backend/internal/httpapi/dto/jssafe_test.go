package dto

import (
	"testing"

	"auc/backend/internal/auction"
)

// M1 review L38: derived amounts above 2^53 − 1 reach browsers clamped, never rounded.
func TestDerivedAmountsAreJSSafe(t *testing.T) {
	bp := 9999
	h := NewLotHeader(auction.Lot{ID: "l", Total: 10, LockedBP: &bp}, 99_990_000_000_000_000)
	if h.Effective != maxSafeInteger || h.Total != 10 {
		t.Fatalf("header = %+v", h)
	}
	if got := JSSafe(42); got != 42 {
		t.Fatalf("JSSafe(42) = %d", got)
	}
}

// L38: a spin whose positions exceed 2^53 − 1 is scaled down as a whole: every value is
// exact in a browser, the segments still tile [0, total) and the stop lies in the winner's.
func TestHugeSpinIsScaled(t *testing.T) {
	sp := auction.Spin{
		ID: "s", Slots: []auction.WheelSlot{{Key: "a", Weight: 3 << 57}, {Key: "b", Weight: 1 << 57}},
		Total: 4 << 57, Ticket: 3<<57 + 5, WinnerIndex: 1, Dividing: 1,
		AtOrBelow: 1 << 57, PrevTotal: 1000, PrevStopPos: 10,
	}
	out := NewSpin(sp, true)
	if out.Total > maxSafeInteger || out.Total == 0 || out.PrevTotal != 1000 || out.PrevStopPos != 10 {
		t.Fatalf("spin = %+v", out)
	}
	var next int64
	for _, g := range out.Segments {
		if g.From != next {
			t.Fatalf("segments do not tile: %+v", out.Segments)
		}
		next = g.From + g.Len
	}
	if next != out.Total {
		t.Fatalf("segments end at %d, total %d", next, out.Total)
	}
	var sum int64
	for _, sl := range out.Slots {
		sum += sl.Weight
	}
	if sum != out.Total || out.AtOrBelow != out.Slots[1].Weight {
		t.Fatalf("weights %+v sum to %d, total %d, atOrBelow %d", out.Slots, sum, out.Total, out.AtOrBelow)
	}
	w := out.Segments[0]
	for _, g := range out.Segments {
		if g.Slot == out.WinnerIndex {
			w = g
		}
	}
	if out.StopPos < w.From || out.StopPos >= w.From+w.Len {
		t.Fatalf("stop %d outside the winner's segment %+v", out.StopPos, w)
	}
	// A normal spin is unchanged.
	small := NewSpin(auction.Spin{Slots: []auction.WheelSlot{{Key: "a", Weight: 7}}, Total: 7, Ticket: 3, Dividing: 1}, true)
	if small.Total != 7 || small.Slots[0].Weight != 7 || small.StopPos != 3 {
		t.Fatalf("small spin = %+v", small)
	}
}
