package auction

import (
	"maps"
	"slices"
	"time"
)

// Timer commands (M1-03, m1-design §2.5 "Timer semantics"). Decide computes the full new
// timer; Apply only assigns it, so replay never reads a clock.

const maxTimer = time.Duration(MaxTimerMs) * time.Millisecond

func decideTimer(s *Auction, cmd Command, ctx DecideContext) ([]Payload, error) {
	now, from := ctx.Now, s.Timer
	if _, ok := cmd.(expireTimer); ok {
		if !expired(from, now) {
			return nil, nil // not running, or the deadline moved; the actor re-arms its timer
		}
		return []Payload{endedPayload(from)}, nil
	}

	// A command that arrives after the deadline but before the actor's expiry first records
	// the end (TimerEnded, as the system), then applies to the stopped timer: the end is
	// never lost and run time never counts past the deadline.
	var out []Payload
	if _, undo := cmd.(restoreTimer); !undo && expired(from, now) {
		ended := endedPayload(from)
		out = append(out, ended)
		from = ended.To
		if _, ok := cmd.(PauseTimer); ok {
			return out, nil // nothing left to pause
		}
	}
	running := from.State == TimerRunning
	to := from
	var reason TimerReason

	switch c := cmd.(type) {
	case StartTimer:
		if running {
			return out, nil
		}
		if gameOn(s) { // the wheel needs a stopped timer, and bids wait until the game ends
			return nil, errorf(CodeGameRunning, "finish the wheel game or give it up first")
		}
		rem := from.RemainingMs
		if rem <= 0 {
			rem = ctx.Rules.initialMs()
		}
		reason = TimerReasonStart
		to = Timer{State: TimerRunning, EndsAt: now.Add(ms(rem)), RunMs: from.RunMs, RunningSince: now}

	case PauseTimer:
		if !running {
			return nil, errorf(CodeConflict, "the timer is not running")
		}
		reason = TimerReasonPause
		to = Timer{State: TimerPaused, RemainingMs: remainingAt(from, now), RunMs: runUntil(from, now)}

	case ResetTimer:
		reason = TimerReasonReset
		to = Timer{State: TimerStopped, RemainingMs: ctx.Rules.initialMs(), RunMs: runUntil(from, now)}

	case AddTime:
		if c.DeltaMs == 0 || c.DeltaMs > MaxTimerMs || c.DeltaMs < -MaxTimerMs {
			return nil, errorf(CodeInvalid, "deltaMs must be non-zero and within ±%d", MaxTimerMs)
		}
		reason = TimerReasonAdd
		if running {
			// Never below now: a deadline of now makes the actor's timer fire at once.
			to.EndsAt = capDeadline(latest(from.EndsAt.Add(ms(c.DeltaMs)), now), now)
		} else {
			to.RemainingMs = min(max(from.RemainingMs+c.DeltaMs, 0), MaxTimerMs)
		}

	case SetTime:
		if c.RemainingMs < 0 || c.RemainingMs > MaxTimerMs {
			return nil, errorf(CodeInvalid, "remainingMs must be 0..%d", MaxTimerMs)
		}
		reason = TimerReasonSet
		if running {
			to.EndsAt = now.Add(ms(c.RemainingMs))
		} else {
			to.RemainingMs = c.RemainingMs
		}

	case restoreTimer:
		if !running && c.To.State == TimerRunning && gameOn(s) {
			return nil, errorf(CodeGameRunning, "finish the wheel game or give it up first")
		}
		reason = TimerReasonUndo
		to = restorable(c.To, now)

	default:
		return nil, errorf(CodeInvalid, "%s is not a timer command", commandName(cmd))
	}
	if to.Equal(from) {
		return out, nil
	}
	return append(out, TimerChanged{Reason: reason, From: from, To: to}), nil
}

// expired reports whether a running timer has reached its deadline at now.
func expired(t Timer, now time.Time) bool {
	return t.State == TimerRunning && !t.EndsAt.After(now)
}

// endedPayload is the TimerEnded of a running timer: stopped at 0, run time up to EndsAt.
func endedPayload(from Timer) TimerEnded {
	to := Timer{State: TimerStopped, RunMs: runUntil(from, from.EndsAt)}
	return TimerEnded{EndsAt: from.EndsAt, From: from, To: to}
}

// runUntil is the total run time of t at time at, never counting past the deadline.
func runUntil(t Timer, at time.Time) int64 {
	if t.State != TimerRunning {
		return t.RunMs
	}
	if t.EndsAt.Before(at) {
		at = t.EndsAt
	}
	return t.RunMs + since(t.RunningSince, at)
}

// restorable is the timer an undo puts back. A running timer whose deadline passed in the
// meantime comes back as ended (stopped at 0, run time up to that deadline) instead of
// firing at once and counting the time since as run time.
func restorable(t Timer, now time.Time) Timer {
	if !expired(t, now) {
		return t
	}
	return endedPayload(t).To
}

func latest(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func ms(v int64) time.Duration { return time.Duration(v) * time.Millisecond }

// since is the whole milliseconds from a to b, never negative.
func since(a, b time.Time) int64 { return max(b.Sub(a).Milliseconds(), 0) }

// remainingAt is what a running timer shows at now, within 0..MaxTimerMs.
func remainingAt(t Timer, now time.Time) int64 {
	return min(since(now, t.EndsAt), MaxTimerMs)
}

// capDeadline keeps a running deadline at most 24 h ahead of now.
func capDeadline(endsAt, now time.Time) time.Time {
	if limit := now.Add(maxTimer); endsAt.After(limit) {
		return limit
	}
	return endsAt
}

// autoExtend evaluates the auto-extend rules after a command's primary events (m1-design
// §2.7). It fires only if the timer was running before the command and is not past its
// deadline; it extends by the largest rule that fired, as one TimerChanged{extend} by the
// system actor with no causation.
func autoExtend(before Auction, cmd Command, events []Event, ctx DecideContext) (Event, bool) {
	from, r, now := before.Timer, ctx.Rules, ctx.Now
	if from.State != TimerRunning {
		return Event{}, false
	}
	// Rules beyond 24 h are clamped before they become durations, which would overflow for
	// absurd values (M1 review L23; settings already bound them).
	r.SkipAboveMs = min(r.SkipAboveMs, MaxTimerMs)
	r.ExtendOnNewLotMs = min(r.ExtendOnNewLotMs, MaxTimerMs)
	r.ExtendOnBidMs = min(r.ExtendOnBidMs, MaxTimerMs)
	r.ExtendOnLeaderChangeMs = min(r.ExtendOnLeaderChangeMs, MaxTimerMs)
	remaining := from.EndsAt.Sub(now)
	if remaining <= 0 || (r.SkipAboveMs > 0 && remaining > ms(r.SkipAboveMs)) {
		return Event{}, false
	}

	if slices.ContainsFunc(events, func(e Event) bool { return e.Type == EventPaidBidsRemoved }) {
		return Event{}, false // removing paid bids never extends (m3-design §2.2)
	}
	var ext int64
	switch cmd.(type) {
	case AddLot, CreateLotFromBid:
		if addsLot(events) {
			ext = max(ext, r.ExtendOnNewLotMs)
		}
	case AddPendingBid:
		ext = max(ext, r.ExtendOnBidMs)
	case applyCheck: // the bid itself counted when it arrived
		if addsLot(events) {
			ext = max(ext, r.ExtendOnNewLotMs)
		}
	case receiveBid:
		ext = max(ext, r.ExtendOnBidMs)
		if addsLot(events) {
			ext = max(ext, r.ExtendOnNewLotMs)
		}
	}
	if r.ExtendOnLeaderChangeMs > ext && mayChangeLeader(cmd) && leaderChanged(before, events) {
		ext = r.ExtendOnLeaderChangeMs
	}
	if ext <= 0 {
		return Event{}, false
	}
	to := from
	to.EndsAt = capDeadline(from.EndsAt.Add(ms(ext)), now)
	if !to.EndsAt.After(from.EndsAt) {
		return Event{}, false
	}
	ctx.Actor = Actor{Kind: ActorSystem}
	last := events[len(events)-1].Seq
	return newEvent(last+1, TimerChanged{Reason: TimerReasonExtend, From: from, To: to}, ctx), true
}

func addsLot(events []Event) bool {
	for _, e := range events {
		if e.Type == EventLotAdded {
			return true
		}
	}
	return false
}

// mayChangeLeader lists the commands for which the leader-change rule is evaluated: not
// timer, auction, clear/replace or undo (m1-design §2.7), and not commands that cannot move
// an amount between lots (to skip the scratch apply).
func mayChangeLeader(cmd Command) bool {
	switch cmd.(type) {
	case AddLot, DeleteLot, AddCost, SetLotAmount, RemoveBid, PlacePendingBid, CreateLotFromBid,
		SplitBid, MergeLots, LockLot, receiveBid, applyCheck:
		return true
	}
	return false
}

// leaderChanged applies events to a scratch state and reports whether a new unique leader
// emerged (a tie or no leader never extends).
func leaderChanged(before Auction, events []Event) bool {
	after := scratchFor(before, events)
	for _, e := range events {
		if err := after.ApplyInPlace(e); err != nil {
			return false
		}
	}
	lead := Leader(after)
	return lead != "" && lead != Leader(before)
}

// scratchFor returns a copy of s that events can be applied to without changing s, copying
// only what they can change: the lot list, the lots they touch (deep), the queue if one of
// its bids is touched, and the AI checks if there are any. Untouched lots share their bid slices; Apply never changes an untouched
// lot, which the touches-completeness property guarantees. Shared slices are clipped, so an
// append can never write into s's backing arrays.
func scratchFor(s Auction, events []Event) Auction {
	lots, bids := map[string]bool{}, map[string]bool{}
	for _, e := range events {
		for _, r := range e.Touches() {
			switch r.Kind {
			case EntityLot:
				lots[r.ID] = true
			case EntityBid:
				bids[r.ID] = true
			}
		}
	}
	out := s
	out.Lots = make([]Lot, len(s.Lots), len(s.Lots)+len(events))
	for i, l := range s.Lots {
		if lots[l.ID] {
			out.Lots[i] = l.clone()
		} else {
			out.Lots[i] = l
			out.Lots[i].Bids = slices.Clip(l.Bids)
		}
	}
	out.Pending = slices.Clip(s.Pending)
	if slices.ContainsFunc(s.Pending, func(b Bid) bool { return bids[b.ID] }) {
		out.Pending = cloneBids(s.Pending)
	}
	out.Checks = maps.Clone(s.Checks) // entries are replaced, never changed in place
	return out
}
