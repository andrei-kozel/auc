package plan

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Options tune a Service.
type Options struct {
	Default       Plan             // PLAN_DEFAULT
	MaxModerators int              // MAX_MODERATORS (until M9)
	AIChecksPro   int              // AI_CHECKS_PRO
	AIChecksTrial int              // AI_CHECKS_TRIAL
	CacheTTL      time.Duration    // default 30 s
	Now           func() time.Time // default time.Now
}

// Service answers entitlements per user. It caches each user's active overrides for
// CacheTTL and computes at read time, so an override's start and end apply on time; a
// change made on another instance is seen within CacheTTL (Invalidate covers this one).
type Service struct {
	pool *pgxpool.Pool
	opts Options

	mu    sync.Mutex
	cache map[string]cached
	gen   uint64 // bumped by Invalidate, so a racing load does not store stale rows
}

type cached struct {
	overrides []Override
	fetched   time.Time
}

const maxCached = 50_000

// NewService returns a Service on pool.
func NewService(pool *pgxpool.Pool, opts Options) *Service {
	if opts.CacheTTL <= 0 {
		opts.CacheTTL = 30 * time.Second
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if !opts.Default.Valid() {
		opts.Default = Free
	}
	return &Service{pool: pool, opts: opts, cache: map[string]cached{}}
}

// Pool is the service's database, for callers that write overrides in their own
// transactions (then Invalidate).
func (s *Service) Pool() *pgxpool.Pool { return s.pool }

// Now is the service's clock.
func (s *Service) Now() time.Time { return s.opts.Now() }

// For returns userID's entitlements now. An unknown user gets the default plan.
func (s *Service) For(ctx context.Context, userID string) (Entitlements, error) {
	m, err := s.ForMany(ctx, []string{userID})
	if err != nil {
		return Entitlements{}, err
	}
	return m[userID], nil
}

// ForMany returns the entitlements of several users (the admin's user list), loading the
// uncached ones in one query.
func (s *Service) ForMany(ctx context.Context, userIDs []string) (map[string]Entitlements, error) {
	now := s.opts.Now()
	found := make(map[string][]Override, len(userIDs))
	var missing []string
	s.mu.Lock()
	gen := s.gen
	for _, id := range userIDs {
		if c, ok := s.cache[id]; ok && now.Sub(c.fetched) <= s.opts.CacheTTL && !c.fetched.After(now) {
			found[id] = c.overrides
		} else {
			missing = append(missing, id)
		}
	}
	s.mu.Unlock()

	if len(missing) > 0 {
		loaded, err := activeOverrides(ctx, s.pool, missing, now)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		if s.gen == gen {
			if len(s.cache)+len(missing) > maxCached {
				clear(s.cache)
			}
			for _, id := range missing {
				s.cache[id] = cached{overrides: loaded[id], fetched: now}
			}
		}
		s.mu.Unlock()
		for _, id := range missing {
			found[id] = loaded[id]
		}
	}

	out := make(map[string]Entitlements, len(userIDs))
	for _, id := range userIDs {
		out[id] = s.compute(found[id], now)
	}
	return out, nil
}

// Compute applies the service's default and limits to overrides (the admin's before/after
// summaries).
func (s *Service) Compute(overrides []Override, now time.Time) Entitlements {
	return s.compute(overrides, now)
}

func (s *Service) compute(overrides []Override, now time.Time) Entitlements {
	return Compute(Input{Default: s.opts.Default, Overrides: overrides, Now: now, MaxModerators: s.opts.MaxModerators,
		AIChecksPro: s.opts.AIChecksPro, AIChecksTrial: s.opts.AIChecksTrial})
}

// Invalidate drops userID's cached overrides after a write on this instance.
func (s *Service) Invalidate(userID string) {
	s.mu.Lock()
	delete(s.cache, userID)
	s.gen++
	s.mu.Unlock()
}
