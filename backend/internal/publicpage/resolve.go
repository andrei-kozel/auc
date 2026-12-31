// Package publicpage holds the streamer's public page: handle resolution for the anonymous
// /api/public routes, and the streamer's settings, auction visibility and hidden nicknames
// (docs/architecture/m5-design.md §3.1, §3.2). Every write here queues the page's purge tag
// in its own transaction (V3) and drops the local resolution cache.
package publicpage

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// ErrNotFound: no streamer holds the handle.
var ErrNotFound = errors.New("publicpage: no such streamer")

// Page is what every public handler needs to know about a handle before it reads anything
// else (§3.1): who the streamer is, whether they are blocked, their public settings (the
// defaults when none are stored) and their live auction.
type Page struct {
	StreamerID  string
	Handle      string
	DisplayName string
	Blocked     bool
	Settings    dto.PublicSettings
	// SettingsVersion is streamer_settings.version (0 without a row); with Settings.Version it
	// makes the live snapshot's rules version (§3.3). HideAmounts and ShowChances are the
	// board's display switches, which gate the live totals and chances.
	SettingsVersion int
	HideAmounts     bool
	ShowChances     bool
	// LiveAuctionID is the running auction ("" when none); LiveHidden: the streamer hid it.
	LiveAuctionID string
	LiveHidden    bool
}

// resolveTTL is how long a resolution is reused by this process (§3.1). Writes through this
// package drop it at once; other instances follow within the TTL.
const resolveTTL = 5 * time.Second

// maxCached bounds the cache; past it the whole map is dropped (handles are cheap to load).
const maxCached = 10_000

type cached struct {
	page Page
	err  error // nil or ErrNotFound
	at   time.Time
}

// Resolver loads Pages by handle with a short in-process cache.
type Resolver struct {
	pool *pgxpool.Pool
	now  func() time.Time

	mu    sync.Mutex
	gen   uint64
	cache map[string]cached
}

// NewResolver returns a Resolver on pool.
func NewResolver(pool *pgxpool.Pool) *Resolver {
	return &Resolver{pool: pool, now: time.Now, cache: map[string]cached{}}
}

// Resolve returns the Page of a canonical handle, or ErrNotFound.
func (r *Resolver) Resolve(ctx context.Context, handle string) (Page, error) {
	now := r.now()
	r.mu.Lock()
	c, ok := r.cache[handle]
	gen := r.gen
	r.mu.Unlock()
	if ok && now.Sub(c.at) < resolveTTL {
		return c.page, c.err
	}
	p, err := r.load(ctx, handle)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Page{}, err
	}
	r.mu.Lock()
	// Skip the insert when Invalidate ran during the load: p may predate the change.
	if gen == r.gen {
		if len(r.cache) >= maxCached {
			clear(r.cache)
		}
		r.cache[handle] = cached{page: p, err: err, at: now}
	}
	r.mu.Unlock()
	return p, err
}

// Invalidate drops the cached resolution of a handle (the local purge hook).
func (r *Resolver) Invalidate(handle string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.gen++
	delete(r.cache, handle)
	r.mu.Unlock()
}

// InvalidateStreamer is Invalidate for a caller that knows the streamer, not the handle.
func (r *Resolver) InvalidateStreamer(streamerID string) {
	r.mu.Lock()
	r.gen++
	for handle, c := range r.cache {
		if c.page.StreamerID == streamerID {
			delete(r.cache, handle)
		}
	}
	r.mu.Unlock()
}

func (r *Resolver) load(ctx context.Context, handle string) (Page, error) {
	p := Page{Settings: dto.DefaultPublicSettings()}
	var (
		psVersion                                             *int
		private, nicknames, liveTotals, histTotals, profanity *bool
		liveID                                                *string
		liveHidden                                            *bool
	)
	err := r.pool.QueryRow(ctx, `
		SELECT s.user_id::text, s.handle,
		       COALESCE((SELECT display_name FROM user_logins l WHERE l.user_id = s.user_id ORDER BY last_login_at DESC LIMIT 1), s.handle),
		       u.blocked_at IS NOT NULL,
		       ps.version, ps.private, ps.show_nicknames, ps.show_live_totals, ps.show_history_totals, ps.profanity_filter,
		       COALESCE(ss.version, 0),
		       COALESCE((ss.settings -> 'display' ->> 'hideAmounts')::boolean, false),
		       COALESCE((ss.settings -> 'display' ->> 'showChances')::boolean, true),
		       la.id::text, la.public_hidden
		  FROM streamers s
		  JOIN users u ON u.id = s.user_id
		  LEFT JOIN public_settings ps ON ps.streamer_id = s.user_id
		  LEFT JOIN streamer_settings ss ON ss.streamer_id = s.user_id
		  LEFT JOIN LATERAL (SELECT a.id, a.public_hidden FROM auctions a
		                      WHERE a.streamer_id = s.user_id AND a.status = 'live' LIMIT 1) la ON true
		 WHERE s.handle = $1`, handle).Scan(&p.StreamerID, &p.Handle, &p.DisplayName, &p.Blocked,
		&psVersion, &private, &nicknames, &liveTotals, &histTotals, &profanity,
		&p.SettingsVersion, &p.HideAmounts, &p.ShowChances, &liveID, &liveHidden)
	if db.IsNoRows(err) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("publicpage: resolve: %w", err)
	}
	if psVersion != nil {
		p.Settings = dto.PublicSettings{Version: *psVersion, Private: *private, ShowNicknames: *nicknames,
			ShowLiveTotals: *liveTotals, ShowHistoryTotals: *histTotals, ProfanityFilter: *profanity}
	}
	if liveID != nil {
		p.LiveAuctionID, p.LiveHidden = *liveID, *liveHidden
	}
	return p, nil
}
