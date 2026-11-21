package wheel

import (
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// limiter is a token bucket per user, in memory (single instance in M2; Stage 2 moves it to
// Valkey). Buckets idle for a minute are full again and are dropped by Run.
type limiter struct {
	every time.Duration
	burst int

	mu      sync.Mutex
	buckets map[string]*userBucket
}

type userBucket struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

const limiterIdle = time.Minute

func newLimiter(every time.Duration, burst int) *limiter {
	return &limiter{every: every, burst: max(1, burst), buckets: map[string]*userBucket{}}
}

// allow takes a token for user, or reports how long until one is available.
func (l *limiter) allow(user string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[user]
	if !ok {
		b = &userBucket{lim: rate.NewLimiter(rate.Every(l.every), l.burst)}
		l.buckets[user] = b
	}
	b.lastSeen = now
	r := b.lim.ReserveN(now, 1)
	if delay := r.DelayFrom(now); delay > 0 {
		r.CancelAt(now)
		return false, delay
	}
	return true, 0
}

// Run drops idle buckets until ctx is done.
func (l *limiter) Run(ctx context.Context) {
	t := time.NewTicker(limiterIdle)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			l.evict(now)
		}
	}
}

func (l *limiter) evict(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) > limiterIdle {
			delete(l.buckets, k)
		}
	}
}
