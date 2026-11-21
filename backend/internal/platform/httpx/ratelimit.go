package httpx

import (
	"context"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// IPLimiter is an in-process token bucket per client network. IPv6 clients are grouped by
// /64, since one subscriber usually holds a whole /64. With Valkey (Stage 2) limits become
// shared across instances; until then each instance limits on its own (ADR-0006).
//
// Addresses live only in memory and are evicted after IdleTTL (ADR-0013).
type IPLimiter struct {
	rps     rate.Limit
	burst   int
	idleTTL time.Duration
	maxKeys int

	mu      sync.Mutex
	buckets map[netip.Prefix]*bucket
}

type bucket struct {
	lim      *rate.Limiter
	lastSeen time.Time
}

// NewIPLimiter allows rps requests per second with the given burst per client network.
func NewIPLimiter(rps float64, burst int) *IPLimiter {
	return &IPLimiter{
		rps: rate.Limit(rps), burst: burst,
		idleTTL: 3 * time.Minute, maxKeys: 200_000,
		buckets: map[netip.Prefix]*bucket{},
	}
}

// Allow reports whether a request from ip may proceed and, if not, how long to wait.
func (l *IPLimiter) Allow(ip netip.Addr, now time.Time) (bool, time.Duration) {
	key := limitKey(ip)
	l.mu.Lock()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= l.maxKeys {
			l.mu.Unlock()
			return false, time.Second // under a flood, refuse new clients rather than grow
		}
		b = &bucket{lim: rate.NewLimiter(l.rps, l.burst)}
		l.buckets[key] = b
	}
	b.lastSeen = now
	r := b.lim.ReserveN(now, 1)
	l.mu.Unlock()

	if !r.OK() {
		return false, time.Second
	}
	if delay := r.DelayFrom(now); delay > 0 {
		r.CancelAt(now)
		return false, delay
	}
	return true, 0
}

// Run evicts idle entries until ctx is done.
func (l *IPLimiter) Run(ctx context.Context) {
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

func (l *IPLimiter) evict(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, b := range l.buckets {
		if now.Sub(b.lastSeen) > l.idleTTL {
			delete(l.buckets, k)
		}
	}
}

func limitKey(ip netip.Addr) netip.Prefix {
	bits := 32
	if ip.Is6() {
		bits = 64
	}
	p, err := ip.Prefix(bits)
	if err != nil {
		return netip.Prefix{} // unknown address: one shared bucket
	}
	return p
}

// RateLimit rejects requests over the limit with 429 and Retry-After.
func RateLimit(l *IPLimiter) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ok, wait := l.Allow(ClientIP(r.Context()), time.Now())
			if !ok {
				w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
				WriteError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
