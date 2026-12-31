package auction

import "fmt"

// Check verifies the invariants every state must satisfy. Tests run it after every event;
// the actor runs it after loading and, in dev builds, after every event.
//
//   - every lot total equals the sum of its bid records, computed without int64 overflow,
//     and is never negative (R1; m1-design OP-1)
//   - lot ids and numbers are unique, and numbers are below NextLotNumber
//   - bid ids are unique across lots and the pending queue; BidCount counts them all
//   - each lock is 1..9999 bp and all locks together stay below 10000 bp (100 %)
//   - no bid is zero; pending bids are positive, not placed by anyone, and are queue entries
//     or paid bids (never plain manual bids); a negative bid is a manual correction in a lot
//   - a bid with an inbox id is paid, and is the inbox row's bid (ID = InboxID) or a part of
//     it (SplitGroupID = InboxID)
//   - the status is live or ended
//   - the timer fields match its state; an ended auction has a winner, an end time and an
//     empty pending queue
//   - every AI check belongs to a payment in the auction
//   - the latest spin, if any, is consistent (checkSpin) and was recorded by an earlier event
func Check(s Auction) error {
	lotIDs := map[string]bool{}
	numbers := map[int]bool{}
	bidIDs := map[string]bool{}
	count, sumBP := 0, 0
	seeBid := func(b Bid, where string) error {
		if b.ID == "" || bidIDs[b.ID] {
			return fmt.Errorf("bid %q appears twice or has no id (%s)", b.ID, where)
		}
		bidIDs[b.ID] = true
		count++
		if b.Amount == 0 {
			return fmt.Errorf("bid %s has amount 0 (%s)", b.ID, where)
		}
		if b.Amount < 0 && (b.Source != SourceManual || b.FromQueue) {
			return fmt.Errorf("bid %s has negative amount %d but is not a manual correction", b.ID, b.Amount)
		}
		if b.InboxID != "" && b.Source == SourceManual {
			return fmt.Errorf("bid %s has an inbox id but is manual", b.ID)
		}
		if b.InboxID != "" && b.ID != b.InboxID && b.SplitGroupID != b.InboxID {
			return fmt.Errorf("bid %s of inbox row %s is neither the row's bid nor a part of it", b.ID, b.InboxID)
		}
		return nil
	}
	for _, l := range s.Lots {
		if l.ID == "" || lotIDs[l.ID] {
			return fmt.Errorf("lot id %q appears twice or is empty", l.ID)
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
		if l.LockedBP != nil {
			if !validBP(l.LockedBP) {
				return fmt.Errorf("lot %s lock %d bp is out of range", l.ID, *l.LockedBP)
			}
			sumBP += *l.LockedBP
		}
		for _, b := range l.Bids {
			if err := seeBid(b, "lot "+l.ID); err != nil {
				return err
			}
		}
	}
	if sumBP >= MaxBP {
		return fmt.Errorf("locked lots hold %d bp, must stay below %d", sumBP, MaxBP)
	}
	for _, b := range s.Pending {
		if err := seeBid(b, pendingWhere); err != nil {
			return err
		}
		if b.Amount <= 0 {
			return fmt.Errorf("pending bid %s has amount %d", b.ID, b.Amount)
		}
		if !b.returnsToQueue() {
			return fmt.Errorf("pending bid %s is a plain manual bid (not from the queue)", b.ID)
		}
		if b.PlacedBy != "" {
			return fmt.Errorf("pending bid %s has placedBy %q", b.ID, b.PlacedBy)
		}
	}
	if s.Status != StatusLive && s.Status != StatusEnded {
		return fmt.Errorf("status %q is unknown", s.Status)
	}
	if count != s.BidCount {
		return fmt.Errorf("BidCount %d != %d bid records", s.BidCount, count)
	}
	if err := checkTimer(s.Timer); err != nil {
		return err
	}
	if s.Status == StatusEnded && (s.Winner == nil || s.EndedAt.IsZero()) {
		return fmt.Errorf("ended auction has no winner or end time")
	}
	if s.Status == StatusEnded && len(s.Pending) > 0 {
		return fmt.Errorf("ended auction still has %d pending bids", len(s.Pending))
	}
	if s.Status == StatusLive && (s.Winner != nil || !s.EndedAt.IsZero()) {
		return fmt.Errorf("live auction has a winner or end time")
	}
	if err := checkChecks(s); err != nil {
		return err
	}
	if s.Spin != nil {
		if err := checkSpin(*s.Spin); err != nil {
			return err
		}
		if s.Spin.Seq <= 0 || s.Spin.Seq > s.Seq {
			return fmt.Errorf("spin seq %d is not an earlier event (state seq %d)", s.Spin.Seq, s.Seq)
		}
	}
	if s.Game != nil {
		if err := checkGame(*s.Game, s.Spin); err != nil {
			return err
		}
	}
	if s.Winner != nil {
		return checkWinner(*s.Winner, s.Spin, s.Game)
	}
	return nil
}

// checkWinner: chances are consistent (Effective ≤ AtOrBelow ≤ PoolTotal, or both zero for
// auctions ended before M2 and ends without a winner), and a wheel winner is the winner of
// the latest spin, which nothing can replace after the end.
func checkWinner(w Winner, sp *Spin, g *Game) error {
	if w.PoolTotal < 0 || w.AtOrBelow < 0 || (w.PoolTotal == 0 && w.AtOrBelow != 0) ||
		(w.PoolTotal > 0 && (w.Effective > w.AtOrBelow || w.AtOrBelow > w.PoolTotal)) {
		return fmt.Errorf("winner chances are inconsistent: effective %d, at or below %d, pool %d", w.Effective, w.AtOrBelow, w.PoolTotal)
	}
	if w.Method != EndWheel && w.Method != EndDropout && w.Method != EndBattle {
		if w.SpinSeq != 0 {
			return fmt.Errorf("%s winner names spin %d", w.Method, w.SpinSeq)
		}
		return nil
	}
	if sp == nil || sp.Seq != w.SpinSeq {
		return fmt.Errorf("wheel winner names spin %d, the latest spin is %+v", w.SpinSeq, sp)
	}
	if (w.Method == EndWheel) != (sp.Game == "") {
		return fmt.Errorf("%s winner names spin %d of game %q", w.Method, sp.Seq, sp.Game)
	}
	if sp.Game != "" {
		if g == nil || g.ID != sp.Game || !g.Over() {
			return fmt.Errorf("%s winner without a finished game", w.Method)
		}
		if key, weight, below := g.result(); w.LotID != key || w.Effective != weight || w.PoolTotal != g.Total || w.AtOrBelow != below {
			return fmt.Errorf("%s winner %+v does not match game %s", w.Method, w, g.ID)
		}
		return nil
	}
	slot := sp.Slots[sp.WinnerIndex]
	if w.LotID != slot.Key || w.Effective != slot.Weight || w.PoolTotal != sp.Total || w.AtOrBelow != sp.AtOrBelow {
		return fmt.Errorf("wheel winner %+v does not match spin %d", w, sp.Seq)
	}
	return nil
}

func checkTimer(t Timer) error {
	if t.RemainingMs < 0 || t.RunMs < 0 || t.RemainingMs > MaxTimerMs {
		return fmt.Errorf("timer has invalid durations: remaining %d, run %d", t.RemainingMs, t.RunMs)
	}
	switch t.State {
	case TimerRunning:
		if t.EndsAt.IsZero() || t.RunningSince.IsZero() || t.RemainingMs != 0 {
			return fmt.Errorf("running timer needs EndsAt and RunningSince and no RemainingMs: %+v", t)
		}
	case TimerStopped, TimerPaused:
		if !t.EndsAt.IsZero() || !t.RunningSince.IsZero() {
			return fmt.Errorf("%s timer has EndsAt or RunningSince: %+v", t.State, t)
		}
	default:
		return fmt.Errorf("timer state %q is unknown", t.State)
	}
	return nil
}
