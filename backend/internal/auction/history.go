package auction

import "iter"

// Rollback needs the auction's state at an earlier seq, which only the stored log can give.
// The engine reads it outside the actor and binds it into the command, like participants
// (ParticipantRefs/BindParticipants): HistoryNeeded says which seq, PrepareRollback computes
// the input from a snapshot and the events after it, BindHistory puts it into the command
// (m4-design §4.5, §6.4).

// RollbackInput is what a rollback to ToSeq needs from the log, computed by PrepareRollback.
type RollbackInput struct {
	ToSeq   int64 // the seq rolled back to; Target.Seq == ToSeq
	UpToSeq int64 // the last event read; DecideCommand reads (UpToSeq, state.Seq] from ctx.Log
	Target  Auction
	// Arrivals: inbox id → the record BidQueued brought in, for paid bids that arrived in
	// (ToSeq, UpToSeq].
	Arrivals map[string]Bid
}

// HistoryNeeded reports whether cmd needs the state at an earlier seq, and which: only
// rollback does. A rollback to a seq below 1 needs nothing; DecideCommand refuses it.
func HistoryNeeded(cmd Command) (toSeq int64, ok bool) {
	if c, ok := cmd.(Rollback); ok && c.ToSeq >= 1 {
		return c.ToSeq, true
	}
	return 0, false
}

// BindHistory returns cmd with in bound, for a command HistoryNeeded asked for; any other
// command is returned unchanged.
func BindHistory(cmd Command, in RollbackInput) Command {
	if c, ok := cmd.(Rollback); ok {
		c.in = &in
		return c
	}
	return cmd
}

// PrepareRollback replays from start (a snapshot at or before toSeq, or the zero state) to
// toSeq, then reads the events after toSeq up to the last one yielded, collecting Arrivals.
// Pure.
//
// Not implemented yet (m4-design §4.5; M4 PR 10): it returns CodeInvalid.
func PrepareRollback(start Auction, toSeq int64, events iter.Seq2[Event, error]) (RollbackInput, error) {
	return RollbackInput{}, errRollbackNotImplemented()
}

func errRollbackNotImplemented() error { return errorf(CodeInvalid, "rollback is not implemented yet") }

// decideRollback decides a rollback (m4-design §4.5). DecideCommand has checked that the
// auction is live and that the actor holds Roll back and Undo others.
//
// Not implemented yet (M4 PR 10): every rollback is refused with CodeInvalid.
func decideRollback(_ *Auction, _ Rollback, _ DecideContext) ([]Payload, error) {
	return nil, errRollbackNotImplemented()
}
