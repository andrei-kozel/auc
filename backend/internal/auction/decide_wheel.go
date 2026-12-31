package auction

import (
	"fmt"
	"slices"
)

// The auction wheel's commands (M2, m2-design §2.2 with the §11 decision): a spin is drawn
// only while the timer is not running and the queue is empty; it changes nothing but the
// wheel (W2). Confirming ends the auction with the spin's winner while the spin is current.

// decideWheelSpin checks, in order: the timer is not running (timer_running; a running timer
// already past its deadline counts as ended), the queue is empty (queue_not_empty with the
// count), the previous spin has stopped (spin_in_progress; allowed from EndsAt on), and some
// lot has an effective amount > 0 (wheel_empty). While a game is not over it plays the next
// round: bids may wait then, but a change of the lots stops the game (spin_stale).
func decideWheelSpin(s *Auction, c WheelSpin, ctx DecideContext) ([]Payload, error) {
	playing := s.Game != nil && !s.Game.Over()
	if c.Game != "" && (!playing || s.Game.ID != c.Game) {
		return nil, errorf(CodeSpinStale, "game %s is over", c.Game)
	}
	if err := checkCanSpin(s, ctx, !playing); err != nil {
		return nil, err
	}
	if playing {
		if !GameCurrent(*s) {
			return nil, errorf(CodeSpinStale, "the lots changed since the game started")
		}
		spin, err := s.Game.DrawRound(s.Spin, ctx.Wheel, ctx.Now, ctx.Random, ctx.NewID)
		if err != nil {
			return nil, err
		}
		return []Payload{WheelSpun{Spin: spin, Battle: s.Game.Format == FormatBattle}}, nil
	}
	seal, next, err := useSeal(s, ctx)
	if err != nil {
		return nil, err
	}
	slots, tickets := AuctionSlots(*s), ctx.Random
	if seal != nil {
		tickets = seal.Random("spin", slots)
	}
	spin, err := drawSpin(slots, s.Spin, ctx.Wheel, ctx.Now, tickets, ctx.Random, ctx.NewID)
	if err != nil {
		return nil, err
	}
	spin.Seal = seal
	return []Payload{WheelSpun{Spin: spin, Next: next}}, nil
}

func checkCanSpin(s *Auction, ctx DecideContext, queueEmpty bool) error {
	if s.Timer.State == TimerRunning && !expired(s.Timer, ctx.Now) {
		return errorf(CodeTimerRunning, "stop or pause the timer before spinning")
	}
	if queueEmpty {
		if err := checkQueueEmpty(s); err != nil {
			return err
		}
	}
	if s.Spin != nil && ctx.Now.Before(s.Spin.EndsAt()) {
		return errorf(CodeSpinInProgress, "the previous spin stops at %s", s.Spin.EndsAt().Format("15:04:05.000"))
	}
	return nil
}

// useSeal returns the seal a verifiable spin or game draws from and the one after it; both are
// nil when the streamer does not use verifiable random.
func useSeal(s *Auction, ctx DecideContext) (seal, next *Seal, err error) {
	if !ctx.Wheel.Verifiable {
		return nil, nil, nil
	}
	if s.Seal == nil {
		return nil, nil, errorf(CodeSealRequired, "prepare the verifiable random number first")
	}
	n, err := NewSeal(s.Seal.N+1, ctx.Random, ctx.NewID)
	if err != nil {
		return nil, nil, err
	}
	used := *s.Seal
	return &used, &n, nil
}

func decideWheelStart(s *Auction, c WheelStart, ctx DecideContext) ([]Payload, error) {
	if err := checkCanSpin(s, ctx, true); err != nil {
		return nil, err
	}
	var out []Payload
	if s.Game != nil && !s.Game.Over() {
		if GameCurrent(*s) {
			return nil, errorf(CodeGameRunning, "the wheel game is not over")
		}
		out = append(out, WheelGameCancelled{GameID: s.Game.ID, Format: s.Game.Format, Seal: s.Game.Seal})
	}
	seal, next, err := useSeal(s, ctx)
	if err != nil {
		return nil, err
	}
	g, err := StartGame(AuctionSlots(*s), GameOptions{Format: Format(c.Format), Group: c.Group, Show: c.Show}, seal, ctx.Random, ctx.NewID)
	if err != nil {
		return nil, err
	}
	return append(out, WheelGameStarted{Game: g, Next: next}), nil
}

func decideWheelCancel(s *Auction) ([]Payload, error) {
	if s.Game == nil {
		return nil, errorf(CodeNotFound, "there is no wheel game")
	}
	return []Payload{WheelGameCancelled{GameID: s.Game.ID, Format: s.Game.Format, Seal: s.Game.Seal}}, nil
}

// decideWheelExclude refuses while a game is on, whose lots it would change.
func decideWheelExclude(s *Auction, c WheelExclude) ([]Payload, error) {
	if _, ok := s.Lot(c.LotID); !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	if slices.Contains(s.WheelOut, c.LotID) == c.Out {
		return nil, nil
	}
	if gameOn(s) {
		return nil, errorf(CodeGameRunning, "the wheel game is not over")
	}
	return []Payload{WheelLotExcluded(c)}, nil
}

func decideWheelSeal(s *Auction, ctx DecideContext) ([]Payload, error) {
	if s.Seal != nil {
		return nil, nil
	}
	seal, err := NewSeal(1, ctx.Random, ctx.NewID)
	if err != nil {
		return nil, err
	}
	return []Payload{WheelSealed{Seal: seal}}, nil
}

// decideWheelConfirm ends the auction with the winner of the spin c names, or of the game whose
// last round it is. It checks, in order: spinSeq is a seq (invalid), the queue is empty
// (queue_not_empty with the count), the spin is the latest (spin_stale) and still current, i.e.
// the wheel has not changed since it was drawn (spin_stale), and its game is over
// (game_running). A finished game stands while its winning lot exists. It is allowed before EndsAt: another tab may have revealed it.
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
	if s.Game != nil && !s.Game.Over() {
		return nil, errorf(CodeGameRunning, "the wheel game is not over")
	}
	if !SpinCurrent(*s) {
		return nil, errorf(CodeSpinStale, "the lots changed since spin %d", c.SpinSeq)
	}
	winner := Winner{Method: EndWheel, Effective: sp.Slots[sp.WinnerIndex].Weight, PoolTotal: sp.Total, AtOrBelow: sp.AtOrBelow, SpinSeq: sp.Seq}
	key := sp.Slots[sp.WinnerIndex].Key
	if sp.Game != "" {
		g := s.Game // over: the spin is current
		winner.Method, winner.PoolTotal = EndDropout, g.Total
		if g.Format == FormatBattle {
			winner.Method = EndBattle
		}
		key, winner.Effective, winner.AtOrBelow = g.result()
	}
	lot, _ := s.Lot(key) // exists: the spin is current
	winner.LotID, winner.LotName, winner.Total = lot.ID, lot.Name, lot.Total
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
