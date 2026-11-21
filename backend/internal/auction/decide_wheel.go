package auction

import "fmt"

// The auction wheel's commands (M2, m2-design §2.2 with the §11 decision): a spin is drawn
// only while the timer is not running and the queue is empty; it changes nothing but the
// wheel (W2). Confirming ends the auction with the spin's winner while the spin is current.

// decideWheelSpin checks, in order: the timer is not running (timer_running; a running timer
// already past its deadline counts as ended), the queue is empty (queue_not_empty with the
// count), the previous spin has stopped (spin_in_progress; allowed from EndsAt on), and some
// lot has an effective amount > 0 (wheel_empty).
func decideWheelSpin(s *Auction, _ WheelSpin, ctx DecideContext) ([]Payload, error) {
	if s.Timer.State == TimerRunning && !expired(s.Timer, ctx.Now) {
		return nil, errorf(CodeTimerRunning, "stop or pause the timer before spinning")
	}
	if err := checkQueueEmpty(s); err != nil {
		return nil, err
	}
	if s.Spin != nil && ctx.Now.Before(s.Spin.EndsAt()) {
		return nil, errorf(CodeSpinInProgress, "the previous spin stops at %s", s.Spin.EndsAt().Format("15:04:05.000"))
	}
	spin, err := DrawSpin(AuctionSlots(*s), s.Spin, ctx.Wheel, ctx.Now, ctx.Random, ctx.NewID)
	if err != nil {
		return nil, err
	}
	return []Payload{WheelSpun{Spin: spin}}, nil
}

// decideWheelConfirm ends the auction with the winner of the spin c names. It checks, in
// order: spinSeq is a seq (invalid), the queue is empty (queue_not_empty with the count), the
// spin is the latest (spin_stale) and still current, i.e. the wheel has not changed since
// it was drawn (spin_stale). It is allowed before EndsAt: another tab may have revealed it.
// A running timer is stopped, as by auction.end.
func decideWheelConfirm(s *Auction, c WheelConfirm, ctx DecideContext) ([]Payload, error) {
	if c.SpinSeq <= 0 {
		return nil, errorf(CodeInvalid, "spinSeq must be the seq of a spin")
	}
	if err := checkQueueEmpty(s); err != nil {
		return nil, err
	}
	sp := s.Spin
	if sp == nil || sp.Seq != c.SpinSeq {
		return nil, errorf(CodeSpinStale, "spin %d is not the latest spin", c.SpinSeq)
	}
	if !SpinCurrent(*s) {
		return nil, errorf(CodeSpinStale, "the lots changed since spin %d", c.SpinSeq)
	}
	slot := sp.Slots[sp.WinnerIndex]
	lot, _ := s.Lot(slot.Key) // exists: the spin is current
	winner := Winner{
		LotID: lot.ID, LotName: lot.Name, Total: lot.Total, Effective: slot.Weight, Method: EndWheel,
		PoolTotal: sp.Total, AtOrBelow: sp.AtOrBelow, SpinSeq: sp.Seq,
	}
	return []Payload{AuctionEnded{Winner: winner, TimerFrom: s.Timer, TimerTo: stoppedAt(s.Timer, ctx)}}, nil
}

// checkQueueEmpty refuses while bids wait in the queue (product rule 2026-11-21): ending and
// spinning need every bid placed or deleted first.
func checkQueueEmpty(s *Auction) error {
	if n := len(s.Pending); n > 0 {
		return &Error{Code: CodeQueueNotEmpty, Count: n, Msg: queueMessage(n)}
	}
	return nil
}

// queueMessage is the English refusal text; clients show their own translated, pluralised text.
func queueMessage(n int) string {
	if n == 1 {
		return "1 bid is still in the queue"
	}
	return fmt.Sprintf("%d bids are still in the queue", n)
}
