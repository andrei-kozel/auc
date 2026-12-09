package auction

import "slices"

// Ending an auction (M1-08). AuctionEnded is final: nothing before it can be undone and the
// auction accepts no further commands.

// decideEndAuction refuses to end while bids are pending (product rule 2026-11-21): nothing
// carries over to the next auction, so the streamer places or deletes them first.
func decideEndAuction(s *Auction, c EndAuction, ctx DecideContext) ([]Payload, error) {
	if err := checkQueueEmpty(s); err != nil {
		return nil, err
	}
	winner := Winner{Method: EndNone}
	if c.WinnerLotID != nil {
		i := s.LotIndex(*c.WinnerLotID)
		if i < 0 {
			return nil, errorf(CodeNotFound, "lot %s", *c.WinnerLotID)
		}
		eff := Effective(s.Lots)
		top := slices.Max(eff)
		if top <= 0 || eff[i] != top {
			return nil, errorf(CodeConflict, "lot %s does not have the top amount", *c.WinnerLotID)
		}
		lot := s.Lots[i]
		// The top lot's chance: every lot that could win is at or below it (m2-design §2.1).
		pool := poolTotal(eff)
		winner = Winner{LotID: lot.ID, LotName: lot.Name, Total: lot.Total, Effective: eff[i], Method: EndTopBid,
			PoolTotal: pool, AtOrBelow: pool}
	}
	return []Payload{AuctionEnded{Winner: winner, TimerFrom: s.Timer, TimerTo: stoppedAt(s.Timer, ctx)}}, nil
}

// poolTotal is Σ of the positive effective amounts (the lots that could win), saturated.
func poolTotal(eff []int64) int64 {
	var sum int64
	for _, e := range eff {
		if e > 0 {
			sum = satAdd(sum, e)
		}
	}
	return sum
}

// stoppedAt is the timer stopped at ctx.Now with the remaining time kept; run time counts
// only up to the deadline.
func stoppedAt(t Timer, ctx DecideContext) Timer {
	if t.State != TimerRunning {
		return Timer{State: TimerStopped, RemainingMs: t.RemainingMs, RunMs: t.RunMs}
	}
	return Timer{State: TimerStopped, RemainingMs: remainingAt(t, ctx.Now), RunMs: runUntil(t, ctx.Now)}
}

// autosaveOf is the lot table the engine writes to the streamer's autosave slot with the
// command's events (m1-design §8.2): the table before clear/replace/rollback, the final table
// at end.
// nil means "leave the slot alone", also when there were no lots.
func autosaveOf(before Auction, cmd Command) []SavedLot {
	if len(before.Lots) == 0 {
		return nil // an empty table would wipe a useful autosave
	}
	switch c := cmd.(type) {
	case ClearLots, EndAuction, WheelConfirm, Rollback: // AuctionEnded does not change the lots: before = after
		return TableOf(before)
	case ReplaceLots:
		if c.Mode == ReplaceModeReplace {
			return TableOf(before)
		}
	}
	return nil
}
