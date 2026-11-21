package auction

import (
	"fmt"
	"testing"
)

// TestClearAndUndoAtTheBidCap keeps the big-table paths linear: 10,000 queue bids spread
// over 100 lots are cleared back to the queue and restored by undo.
func TestClearAndUndoAtTheBidCap(t *testing.T) {
	h := newHarness(t)
	s := h.state
	for i := range 100 {
		lot := Lot{ID: fmt.Sprint("lot-", i), Number: s.NextLotNumber, Name: fmt.Sprint("L", i), Bids: make([]Bid, 0, 100)}
		for j := range DefaultMaxBids / 100 {
			lot.Bids = append(lot.Bids, Bid{ID: fmt.Sprintf("b-%d-%d", i, j), ParticipantID: "p", Amount: 1, Source: SourceManual, FromQueue: true, CreatedAt: t0})
		}
		e := Event{Seq: s.Seq + 1, Type: EventLotAdded, Payload: LotAdded{Lot: lot, Index: i}}
		if err := s.ApplyInPlace(e); err != nil {
			t.Fatal(err)
		}
		h.log = append(h.log, e)
	}
	h.state = s
	ctx := h.ctx(streamer)
	clear, err := Decide(s, ClearLots{}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range clear {
		if err := s.ApplyInPlace(e); err != nil {
			t.Fatal(err)
		}
	}
	h.log = append(h.log, clear...)
	if len(s.Pending) != DefaultMaxBids {
		t.Fatalf("pending = %d", len(s.Pending))
	}
	ctx.Log = h.log
	undo, err := DecideUndo(s, h.log, []int64{clear[0].Seq}, ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range undo {
		if err := s.ApplyInPlace(e); err != nil {
			t.Fatal(err)
		}
	}
	if err := Check(s); err != nil || len(s.Pending) != 0 || s.BidCount != DefaultMaxBids {
		t.Fatalf("after undo: %v, pending %d, count %d", err, len(s.Pending), s.BidCount)
	}
}
