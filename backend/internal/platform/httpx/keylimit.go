package httpx

import (
	"context"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// KeyLimiter is an in-process token bucket per key (a user id, a user and auction, a
// broadcaster). Single instance until Stage 2 moves limits to Valkey (ADR-0006). Buckets
// idle for longer than it takes to refill are dropped by Run, and the table holds at most
// maxKeys buckets: a new key at the cap evicts an idle or the least recently seen one (M3
// review M4), like IPLimiter.
type KeyLimiter struct {
	every   time.Duration
	burst   int
	idle    time.Duration
	maxKeys int

	mu      sync.Mutex
	buckets map[string]*bucket
}

// keyLimiterMaxKeys bounds a KeyLimiter's table (a bucket is a few hundred bytes).
const keyLimiterMaxKeys = 100_000

// NewKeyLimiter allows one request per every with the given burst per key. A burst below 1
// would refuse every request, so it is raised to 1.
func NewKeyLimiter(every time.Duration, burst int) *KeyLimiter {
	burst = max(1, burst)
	return &KeyLimiter{
		every: every, burst: burst,
		// A bucket idle this long is full again, so dropping it changes nothing.
		idle:    max(time.Minute, every*time.Duration(burst)),
		maxKeys: keyLimiterMaxKeys,
		buckets: map[string]*bucket{},
	}
}

// Len is the number of buckets held.
func (l *KeyLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// Allow takes a token for key, or reports how long until one is available.
func (l *KeyLimiter) Allow(key string, now time.Time) (bool, time.Duration) {
	return l.AllowN(key, now, 1)
}

// AllowN takes n tokens for key at once, or none and reports how long until they are
// available (n above the burst: never, reported as one refill period).
func (l *KeyLimiter) AllowN(key string, now time.Time, n int) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.maxKeys {
			makeRoom(l.buckets, now, l.idle)
		}
		b = &bucket{lim: rate.NewLimiter(rate.Every(l.every), l.burst)}
		l.buckets[key] = b
	}
	b.lastSeen = now
	r := b.lim.ReserveN(now, n)
	if !r.OK() {
		return false, l.every
	}
	if delay := r.DelayFrom(now); delay > 0 {
		r.CancelAt(now) // under l.mu, so concurrent requests see the returned tokens
		return false, delay
	}
	return true, 0
}

// Run drops idle buckets until ctx is done.
func (l *KeyLimiter) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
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

func (l *KeyLimiter) evict(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) > l.idle {
			delete(l.buckets, k)
		}
	}
}
