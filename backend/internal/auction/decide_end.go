package auction

import (
	"fmt"
	"slices"
)

// Ending an auction (M1-08). AuctionEnded is final: nothing before it can be undone and the
// auction accepts no further commands.

// decideEndAuction refuses to end while bids are pending (product rule 2026-11-21): nothing
// carries over to the next auction, so the streamer places or deletes them first.
func decideEndAuction(s *Auction, c EndAuction, ctx DecideContext) ([]Payload, error) {
	if n := len(s.Pending); n > 0 {
		return nil, &Error{Code: CodeQueueNotEmpty, Count: n, Msg: fmt.Sprintf("%d bids are still in the queue", n)}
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
		winner = Winner{LotID: lot.ID, LotName: lot.Name, Total: lot.Total, Effective: eff[i], Method: EndTopBid}
	}
	return []Payload{AuctionEnded{Winner: winner, TimerFrom: s.Timer, TimerTo: stoppedAt(s.Timer, ctx)}}, nil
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
// command's events (m1-design §8.2): the table before clear/replace, the final table at end.
// nil means "leave the slot alone", also when there were no lots.
func autosaveOf(before Auction, cmd Command) []SavedLot {
	if len(before.Lots) == 0 {
		return nil // an empty table would wipe a useful autosave
	}
	switch c := cmd.(type) {
	case ClearLots, EndAuction: // AuctionEnded does not change the lots: before = after
		return TableOf(before)
	case ReplaceLots:
		if c.Mode == ReplaceModeReplace {
			return TableOf(before)
		}
	}
	return nil
}
