package engine

import (
	"time"

	"golang.org/x/time/rate"
)

// buckets are one user's rate limits on an auction (m4-design §6.5): table-wide commands,
// undo and wheel spins, and the undo credits that user's heavy commands earned. Each user the
// actor admitted has their own, so a moderator cannot empty the streamer's buckets.
//
// The actor's ceiling is a buckets too (its undoCredits unused): every moderator's command
// also takes a token from it, so the moderators together get at most ceilingScale times one
// user's burst and rate. The streamer's commands never touch it.
type buckets struct {
	heavy, undo, spin, rollback *rate.Limiter
	undoCredits                 int // one per successful heavy command, for when undo is empty
}

// ceilingScale: the ceiling's burst and rate, in multiples of one user's.
const ceilingScale = 3

// newBuckets makes full buckets scale times the sizes in o.
func newBuckets(o *Options, scale int) buckets {
	lim := func(every time.Duration, burst int) *rate.Limiter {
		return rate.NewLimiter(rate.Every(every)*rate.Limit(scale), burst*scale)
	}
	return buckets{
		heavy:    lim(o.HeavyEvery, o.HeavyBurst),
		undo:     lim(o.UndoEvery, o.UndoBurst),
		spin:     lim(o.SpinEvery, o.SpinBurst),
		rollback: lim(o.RollbackEvery, o.RollbackBurst),
	}
}

type bucketKind int

const (
	heavyBucket bucketKind = iota
	undoBucket
	spinBucket
	rollbackBucket
)

func (b *buckets) of(k bucketKind) *rate.Limiter {
	if b == nil {
		return nil
	}
	switch k {
	case heavyBucket:
		return b.heavy
	case undoBucket:
		return b.undo
	case rollbackBucket:
		return b.rollback
	default:
		return b.spin
	}
}

// limits are the buckets a client command draws from: its sender's, and for a moderator the
// ceiling too (nil for the streamer).
type limits struct{ user, ceiling *buckets }

// take takes one token of kind k from the sender's bucket and the ceiling, or from neither:
// when either has none now, both reservations are cancelled (a ceiling refusal gives the
// user's token back) and wait is the longer of the two waits.
//
// Every reservation and cancellation uses one instant: a reservation granted at once is in
// the past for a later Cancel, which would then give nothing back.
func (l limits) take(k bucketKind) (wait time.Duration, ok bool) {
	now := time.Now()
	var rs [2]*rate.Reservation
	n := 0
	for _, lim := range [2]*rate.Limiter{l.user.of(k), l.ceiling.of(k)} {
		if lim == nil {
			continue
		}
		r := lim.ReserveN(now, 1)
		rs[n], n = r, n+1
		wait = max(wait, r.DelayFrom(now))
	}
	if wait == 0 {
		return 0, true
	}
	for _, r := range rs[:n] {
		r.CancelAt(now)
	}
	return wait, false
}

// wait is how long until take(k) could succeed, without taking anything.
func (l limits) wait(k bucketKind) time.Duration {
	var w time.Duration
	for _, lim := range [2]*rate.Limiter{l.user.of(k), l.ceiling.of(k)} {
		if lim != nil {
			w = max(w, nextToken(lim))
		}
	}
	return w
}

// nextToken is the wait until l allows one event, without taking it.
func nextToken(l *rate.Limiter) time.Duration {
	now := time.Now()
	r := l.ReserveN(now, 1)
	defer r.CancelAt(now)
	return r.DelayFrom(now)
}
