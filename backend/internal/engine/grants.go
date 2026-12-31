package engine

import (
	"context"
	"errors"
	"sync"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/moderators"
)

// Grants loads a streamer's active moderator grants keyed by user id (m4-design §6.1).
// *moderators.Store satisfies it. The map may hold the streamer's own row; access ignores it.
type Grants interface {
	Active(ctx context.Context, streamerID string) (map[string]moderators.Grant, error)
}

// grantsTTL bounds how long a grant set, the cache's or an actor's, is used for admission
// (m4-design §6.2). On this instance GrantsChanged evicts at once; the TTL bounds the lag of
// a change made elsewhere.
const grantsTTL = 30 * time.Second

// grantsCache holds each streamer's grants for access. GrantsChanged evicts the entry and
// bumps gens, the streamer's generation: a load stores its result only if the generation is
// the one it started with, so a revoke is never undone by a slow load that read the grants
// before it.
type grantsCache struct {
	mu      sync.Mutex
	entries map[string]*grantsEntry
	gens    map[string]int64
}

type grantsEntry struct {
	loadedAt time.Time
	grants   map[string]moderators.Grant
}

// access resolves who userID is on streamerID's auctions: the streamer with every
// permission, a moderator with their grant's permissions, or ErrForbidden. A failed load is
// returned as is: it is never an admission and never cached.
func (e *Engine) access(ctx context.Context, streamerID, userID string) (auction.Actor, error) {
	if userID == streamerID {
		return streamerActor(userID), nil
	}
	if e.opts.Grants == nil {
		return auction.Actor{}, ErrForbidden
	}
	grants, err := e.grantsOf(ctx, streamerID)
	if err != nil {
		return auction.Actor{}, err
	}
	who, ok := actorOf(streamerID, userID, grants)
	if !ok {
		return auction.Actor{}, ErrForbidden
	}
	return who, nil
}

// actorOf is who userID is on streamerID's auctions given the streamer's grants: the streamer
// with every permission (whatever grants holds for them), a moderator with their grant's
// permissions, or false. Shared by access and the actor's actorFor.
func actorOf(streamerID, userID string, grants map[string]moderators.Grant) (auction.Actor, bool) {
	if userID == streamerID {
		return streamerActor(userID), true
	}
	g, ok := grants[userID]
	if !ok {
		return auction.Actor{}, false
	}
	return auction.Actor{Kind: auction.ActorModerator, ID: userID, Permissions: g.Permissions}, true
}

// grantsOf returns the streamer's grants from the cache, loading them when missing or older
// than grantsTTL. The returned map is shared: callers must not change it.
func (e *Engine) grantsOf(ctx context.Context, streamerID string) (map[string]moderators.Grant, error) {
	c := &e.grants
	now := e.opts.Now()
	c.mu.Lock()
	ent := c.entries[streamerID]
	gen := c.gens[streamerID]
	c.mu.Unlock()
	if ent != nil && now.Sub(ent.loadedAt) < grantsTTL {
		return ent.grants, nil
	}
	grants, err := e.opts.Grants.Active(ctx, streamerID)
	if err != nil {
		return nil, err
	}
	e.m.grantsReloads.Inc()
	c.mu.Lock()
	if c.gens[streamerID] == gen {
		if c.entries == nil {
			c.entries = map[string]*grantsEntry{}
		}
		c.entries[streamerID] = &grantsEntry{loadedAt: now, grants: grants}
	}
	c.mu.Unlock()
	return grants, nil
}

// GrantsChanged is called after every committed change to a streamer's grants: the next
// access loads them again, and the streamer's live actor reloads its grants before its next
// batch (grantsDirty) or sooner through ctl, so no command is decided with grants older than
// the change (m4-design §6.1). It never blocks.
//
// The generation is bumped before the actors are scanned: an actor registering meanwhile
// either is found by the scan or sees the new generation at registration (get).
func (e *Engine) GrantsChanged(streamerID string) {
	c := &e.grants
	c.mu.Lock()
	if c.gens == nil {
		c.gens = map[string]int64{}
	}
	c.gens[streamerID]++
	delete(c.entries, streamerID)
	c.mu.Unlock()
	for _, a := range e.liveActors() {
		if a.streamerID != streamerID {
			continue
		}
		// The flag is what guarantees the reload: the run loop may take a queued command
		// before the ctl message, and the batch reloads first when the flag is set (ledger
		// R5). The ctl message only makes the reload prompt between batches; it is skipped
		// when a batch already reloaded.
		a.grantsDirty.Store(true)
		select {
		case a.ctl <- func(a *actor) {
			if a.grantsDirty.Load() {
				a.reloadGrants()
			}
		}:
		default:
		}
	}
}

// grantsGen is the streamer's grants generation, bumped by every GrantsChanged.
func (e *Engine) grantsGen(streamerID string) int64 {
	c := &e.grants
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gens[streamerID]
}

// sweep drops entries past grantsTTL (they would be reloaded anyway), so the cache is
// bounded by the streamers accessed recently. gens stay: dropping one could let a load that
// started before the change store its stale result.
func (c *grantsCache) sweep(now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for id, ent := range c.entries {
		if now.Sub(ent.loadedAt) >= grantsTTL {
			delete(c.entries, id)
		}
	}
}

// canRead reports whether a may read the live auction: the streamer or any of their
// moderators. What they see follows their audience (audienceOf, m4-design §6.3).
func canRead(a auction.Actor) bool {
	return a.Kind == auction.ActorStreamer || a.Kind == auction.ActorModerator
}

// canViewAmounts reports whether a sees per-bid amounts: the streamer, or a moderator with
// View amounts.
func canViewAmounts(a auction.Actor) bool {
	return a.Kind == auction.ActorStreamer ||
		(a.Kind == auction.ActorModerator && a.Permissions.Has(auction.PermViewAmounts))
}

// canSettle reports whether a may settle an auction's redemptions: the streamer, or a
// moderator with Refunds (PD-6).
func canSettle(a auction.Actor) bool {
	return a.Kind == auction.ActorStreamer ||
		(a.Kind == auction.ActorModerator && a.Permissions.Has(auction.PermRefunds))
}

// isStreamer reports whether a is the streamer: saves, redemptions and creating auctions are
// theirs alone (m4-design §3.3).
func isStreamer(a auction.Actor) bool { return a.Kind == auction.ActorStreamer }

// readRefused reports whether a read must be refused with ErrForbidden, given who and err as
// get answered them: allow refuses who, or the auction has ended and who is not the streamer
// (moderators see the live auction only in M4, PD-16). Other errors of get are not about
// access and are left to the caller.
func readRefused(who auction.Actor, err error, allow func(auction.Actor) bool) bool {
	ended := errors.Is(err, errEnded)
	if err != nil && !ended {
		return false
	}
	return !allow(who) || (ended && !isStreamer(who))
}
