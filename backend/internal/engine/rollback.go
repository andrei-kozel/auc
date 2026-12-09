package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// Rollback in the engine (M4-06, m4-design §4.5, §6.4–§6.6). A rollback to N needs state(N),
// which only the stored log gives: it is prepared outside the actor (nearest snapshot ≤ N,
// then the events after it, streamed into auction.PrepareRollback), so the auction keeps
// serving commands meanwhile, and bound into the command (auction.BindHistory) before the
// mailbox. Preparations are limited (one per auction, prepareSlots per instance, else busy)
// and cached for rollbackCacheTTL, so a preview and the confirm after it read the log once.

const (
	rollbackCacheTTL = 60 * time.Second
	rollbackCacheMax = 16 // prepared inputs kept; each holds one state (a few MB at the caps)
	prepareSlots     = 2  // preparations at once per instance
	prepareTimeout   = 10 * time.Second
	// readEvery and readBurst limit the rollback preview and the state at a seq per user
	// (m4-design §6.5: one per 2 s; a small burst lets a conflict re-preview at once).
	readEvery = 2 * time.Second
	readBurst = 3
)

// canRollback: the streamer, or a moderator with Roll back and Undo others (PD-1), who may
// preview and send a rollback.
func canRollback(a auction.Actor) bool {
	return a.Kind == auction.ActorStreamer ||
		(a.Kind == auction.ActorModerator && a.Permissions.Has(auction.PermRollback|auction.PermUndoOthers))
}

// canViewHistory: the streamer, or a moderator with Roll back, who may read the state at a
// seq (m4-design §6.6).
func canViewHistory(a auction.Actor) bool {
	return a.Kind == auction.ActorStreamer ||
		(a.Kind == auction.ActorModerator && a.Permissions.Has(auction.PermRollback))
}

// prepared is a prepared rollback input and the humans who acted in (ToSeq, UpToSeq], in the
// order they first appear (for the preview's people; the tail adds the later ones).
type prepared struct {
	in     auction.RollbackInput
	people []auction.Actor
	at     time.Time
}

type prepKey struct {
	auctionID string
	toSeq     int64
}

// preparation is one running preparation; callers for the same key wait for it.
type preparation struct {
	key  prepKey
	done chan struct{}
	res  prepared
	err  error
}

// rollbackPrep limits and caches preparations.
type rollbackPrep struct {
	slots   chan struct{}
	mu      sync.Mutex
	running map[string]*preparation // by auction: one at a time
	cache   map[prepKey]prepared
}

func newRollbackPrep() *rollbackPrep {
	return &rollbackPrep{
		slots: make(chan struct{}, prepareSlots), running: map[string]*preparation{},
		cache: map[prepKey]prepared{},
	}
}

// sweep drops cache entries older than the TTL.
func (p *rollbackPrep) sweep(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for k, c := range p.cache {
		if now.Sub(c.at) >= rollbackCacheTTL {
			delete(p.cache, k)
		}
	}
}

// store keeps res, evicting the oldest entry above rollbackCacheMax. p.mu is held.
func (p *rollbackPrep) store(k prepKey, res prepared) {
	p.cache[k] = res
	for len(p.cache) > rollbackCacheMax {
		var oldest prepKey
		first := true
		for k, c := range p.cache {
			if first || c.at.Before(p.cache[oldest].at) {
				oldest, first = k, false
			}
		}
		delete(p.cache, oldest)
	}
}

// rollbackInput returns the rollback input of auctionID for toSeq, read up to at least
// minUpTo (an older cached one could not be completed from the actor's tail): from the cache,
// from a preparation of the same input already running, or prepared now. Another
// preparation of the same auction running, or every instance slot taken, is ErrBusy.
func (e *Engine) rollbackInput(ctx context.Context, auctionID string, toSeq, minUpTo int64) (prepared, error) {
	p := e.prep
	k := prepKey{auctionID, toSeq}
	p.mu.Lock()
	if c, ok := p.cache[k]; ok && time.Since(c.at) < rollbackCacheTTL && c.in.UpToSeq >= minUpTo {
		p.mu.Unlock()
		e.m.rollbackCache.WithLabelValues("hit").Inc()
		return c, nil
	}
	if run := p.running[auctionID]; run != nil {
		p.mu.Unlock()
		if run.key != k {
			return prepared{}, ErrBusy
		}
		select {
		case <-run.done:
			if run.err == nil && run.res.in.UpToSeq < minUpTo {
				return prepared{}, ErrBusy // read before the tail; the client tries again
			}
			return run.res, run.err
		case <-ctx.Done():
			return prepared{}, ctx.Err()
		}
	}
	select {
	case p.slots <- struct{}{}:
	default:
		p.mu.Unlock()
		return prepared{}, ErrBusy
	}
	run := &preparation{key: k, done: make(chan struct{})}
	p.running[auctionID] = run
	p.mu.Unlock()
	e.m.rollbackCache.WithLabelValues("miss").Inc()

	// The preparation outlives a cancelled request (its result is cached for the retry),
	// but never prepareTimeout.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), prepareTimeout)
	start := time.Now()
	run.res, run.err = e.prepareRollback(pctx, auctionID, toSeq)
	cancel()
	if errors.Is(run.err, context.DeadlineExceeded) {
		run.err = ErrUnavailable
	}
	e.m.rollbackPrepare.Observe(time.Since(start).Seconds())

	<-p.slots
	p.mu.Lock()
	delete(p.running, auctionID)
	if run.err == nil {
		run.res.at = time.Now()
		p.store(k, run.res)
	}
	p.mu.Unlock()
	close(run.done)
	if run.err != nil {
		e.logger.Warn("engine: rollback preparation failed", "auction", auctionID, "toSeq", toSeq, "err", run.err)
	}
	return run.res, run.err
}

// prepareRollback reads the nearest snapshot at or before toSeq (or starts from the zero
// state) and streams every event after it into auction.PrepareRollback.
func (e *Engine) prepareRollback(ctx context.Context, auctionID string, toSeq int64) (prepared, error) {
	start, _, err := e.st.snapshotAtOrBefore(ctx, auctionID, toSeq)
	if err != nil {
		return prepared{}, err
	}
	var res prepared
	seen := map[auction.Actor]bool{}
	events := e.st.eventSeq(ctx, auctionID, start.Seq, 0, func(ev auction.Event) {
		who := auction.Actor{Kind: ev.Actor.Kind, ID: ev.Actor.ID}
		if ev.Seq > toSeq && isHumanActor(who) && !seen[who] {
			seen[who] = true
			res.people = append(res.people, who)
		}
	})
	res.in, err = auction.PrepareRollback(start, toSeq, events)
	if err != nil {
		return prepared{}, err
	}
	return res, nil
}

func isHumanActor(a auction.Actor) bool {
	return a.Kind == auction.ActorStreamer || a.Kind == auction.ActorModerator
}

// tailFloor is the oldest seq a rollback input may have been read up to for this actor to
// complete it from its tail: the events after it up to the state's seq must all be there.
func (a *actor) tailFloor() int64 {
	if len(a.tail.entries) == 0 {
		return a.state.Seq
	}
	return a.tail.entries[0].event.Seq - 1
}

// bindHistory prepares the input of a rollback (cmd, to toSeq) and binds it, outside the
// actor (m4-design §6.4). who is the sender as access resolved them: a sender who may not
// roll back, or whose rollback bucket is empty, is sent on unbound (the batch refuses it with
// the actual grants and buckets) and costs no preparation.
func (e *Engine) bindHistory(ctx context.Context, a *actor, who auction.Actor, userID, clientCmdID string, cmd auction.Command, toSeq int64) (auction.Command, error) {
	if !canRollback(who) {
		return cmd, nil
	}
	var (
		floor, seq int64
		wait       time.Duration
		dup        bool
	)
	err := a.query(ctx, func(a *actor) {
		if clientCmdID != "" {
			if _, hit := a.idem.get(userID, clientCmdID, e.now()); hit {
				dup = true
				return
			}
		}
		floor, seq = a.tailFloor(), a.state.Seq
		if b := a.users[userID]; b != nil {
			l := limits{user: b}
			if who.Kind == auction.ActorModerator {
				l.ceiling = &a.ceiling
			}
			wait = l.wait(rollbackBucket)
		}
	})
	if err != nil {
		return nil, err
	}
	if dup {
		return cmd, nil // the actor returns the cached reply after its grant check
	}
	if wait > 0 {
		return nil, &RateLimitedError{RetryAfter: wait}
	}
	if toSeq >= seq {
		return cmd, nil // the domain refuses it (invalid) or finds nothing to do
	}
	res, err := e.rollbackInput(ctx, a.id, toSeq, floor)
	if err != nil {
		return nil, err
	}
	return auction.BindHistory(cmd, res.in), nil
}

// RollbackPreview is what rollback{toSeq} would do now (m4-design §6.4, §7.2): the summary
// of the domain, the names of the people whose actions it reverts (joined now, P4; a deleted
// user is ""), and seenSeq for the confirm. Who may: as the rollback itself (canRollback), on
// a live auction.
func (e *Engine) RollbackPreview(ctx context.Context, userID, auctionID string, toSeq int64) (dto.RollbackPreview, error) {
	if toSeq < 1 {
		return dto.RollbackPreview{}, badRequest("toSeq must be a positive integer")
	}
	var floor, seq int64
	err := e.onLive(ctx, userID, auctionID, canRollback, func(a *actor, _ auction.Actor) {
		floor, seq = a.tailFloor(), a.state.Seq
	})
	if err != nil {
		return dto.RollbackPreview{}, err
	}
	if err := e.readAllowed(userID); err != nil {
		return dto.RollbackPreview{}, err
	}
	if toSeq >= seq {
		return dto.RollbackPreview{}, &auction.Error{Code: auction.CodeInvalid, Msg: fmt.Sprintf("toSeq must be 1..%d", seq-1)}
	}
	var (
		sum      auction.RollbackSummary
		seenSeq  int64
		derr     error
		prepared prepared
	)
	for try := 0; ; try++ {
		prepared, err = e.rollbackInput(ctx, auctionID, toSeq, floor)
		if err != nil {
			return dto.RollbackPreview{}, err
		}
		err = e.onLive(ctx, userID, auctionID, canRollback, func(a *actor, _ auction.Actor) {
			seenSeq, floor = a.state.Seq, a.tailFloor()
			sum, derr = auction.DescribeRollback(a.state, prepared.in, a.tail.events(), e.opts.Entitlements)
		})
		if err != nil {
			return dto.RollbackPreview{}, err
		}
		// The tail moved past the input between the two reads: prepare once more.
		if auction.CodeOf(derr) == auction.CodeConflict && prepared.in.UpToSeq < floor && try == 0 {
			continue
		}
		break
	}
	if derr != nil {
		return dto.RollbackPreview{}, derr
	}
	people := mergePeople(prepared.people, sum.People)
	ids := make([]string, 0, len(people))
	for _, p := range people {
		ids = append(ids, p.ID)
	}
	names := map[string]string{}
	if err := e.st.userNames(ctx, onlyUUIDs(ids), names); err != nil {
		return dto.RollbackPreview{}, err
	}
	out := dto.RollbackPreview{
		ToSeq: toSeq, SeenSeq: seenSeq,
		LotsRestored: sum.LotsRestored, LotsRemoved: sum.LotsRemoved, LotsChanged: sum.LotsChanged,
		ManualBidsRestored: sum.ManualBidsRestored, ManualBidsRemoved: sum.ManualBidsRemoved,
		Requeued: sum.Requeued, KeptRemoved: sum.KeptRemoved, MetaChanged: sum.MetaChanged,
		QueueChanged: sum.QueueChanged, People: make([]string, 0, len(people)), Blocked: sum.Blocked,
	}
	for _, p := range people {
		out.People = append(out.People, names[p.ID])
	}
	return out, nil
}

// mergePeople is a followed by the people of b not in a, each once.
func mergePeople(a, b []auction.Actor) []auction.Actor {
	seen := map[auction.Actor]bool{}
	var out []auction.Actor
	for _, list := range [][]auction.Actor{a, b} {
		for _, p := range list {
			p = auction.Actor{Kind: p.Kind, ID: p.ID}
			if !seen[p] && p.ID != "" {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

// StateAt returns state(atSeq) of the auction in the caller's audience (m4-design §6.6), for
// the log's "as it was" view and QA: the streamer (also of an ended auction) and moderators
// with Roll back. Read with the rollback's preparation (and its cache), so a preview of
// the same seq after it reads nothing again.
func (e *Engine) StateAt(ctx context.Context, userID, auctionID string, atSeq int64) (dto.AuctionState, error) {
	if atSeq < 1 {
		return dto.AuctionState{}, badRequest("atSeq must be a positive integer")
	}
	var (
		seq  int64
		who  auction.Actor
		team []dto.TeamMember
	)
	err := e.withState(ctx, userID, auctionID, canViewHistory, func(s *auction.Auction, _ *view, r reader) {
		seq, who, team = s.Seq, r.who, r.team(ctx)
	})
	if err != nil {
		return dto.AuctionState{}, err
	}
	if err := e.readAllowed(userID); err != nil {
		return dto.AuctionState{}, err
	}
	if atSeq > seq {
		return dto.AuctionState{}, badRequest("atSeq must be 1..%d", seq)
	}
	res, err := e.rollbackInput(ctx, auctionID, atSeq, 0)
	if err != nil {
		return dto.AuctionState{}, err
	}
	s := res.in.Target // shared with the cache: read only
	v, err := e.newView(ctx, &s, nil)
	if err != nil {
		return dto.AuctionState{}, err
	}
	out := v.stateIn(&s, audienceOf(who))
	out.Viewer, out.Team = viewerOf(who), team
	return out, nil
}

// --- read rate limit --------------------------------------------------------------------

type readLimiter struct {
	lim *rate.Limiter
	at  time.Time // last use, for sweepCaches
}

// readAllowed takes a token of userID's rollback-read bucket (preview and state at a seq),
// or returns RateLimitedError.
func (e *Engine) readAllowed(userID string) error {
	now := time.Now()
	e.readMu.Lock()
	r := e.readLimits[userID]
	if r == nil {
		r = &readLimiter{lim: rate.NewLimiter(rate.Every(readEvery), readBurst)}
		e.readLimits[userID] = r
	}
	r.at = now
	res := r.lim.ReserveN(now, 1)
	wait := res.DelayFrom(now)
	if wait > 0 {
		res.CancelAt(now)
	}
	e.readMu.Unlock()
	if wait > 0 {
		return &RateLimitedError{RetryAfter: wait}
	}
	return nil
}

func (e *Engine) sweepReadLimits(now time.Time) {
	e.readMu.Lock()
	defer e.readMu.Unlock()
	for id, r := range e.readLimits {
		if now.Sub(r.at) >= time.Duration(readBurst)*readEvery {
			delete(e.readLimits, id) // full again: forgetting it changes nothing
		}
	}
}

// --- /verify ----------------------------------------------------------------------------

// verifyRollback re-decides the RolledBack ev against before (the replayed state right
// before it) with an input prepared from the log, and reports a problem when the result
// differs from after (the replayed state with ev applied): m4-design §6.6, P6 in production.
func (e *Engine) verifyRollback(ctx context.Context, auctionID string, ev auction.Event, before, after *auction.Auction) (string, error) {
	p := ev.Payload.(auction.RolledBack)
	problem := func(format string, args ...any) string {
		return fmt.Sprintf("rollback #%d does not reproduce: ", ev.Seq) + fmt.Sprintf(format, args...)
	}
	start, _, err := e.st.snapshotAtOrBefore(ctx, auctionID, p.ToSeq)
	if err != nil {
		return "", err
	}
	in, err := auction.PrepareRollback(start, p.ToSeq, e.st.eventSeq(ctx, auctionID, start.Seq, ev.Seq-1, nil))
	if err != nil {
		if auction.CodeOf(err) == "" {
			return "", err // the database, not the log
		}
		return problem("prepare: %v", err), nil
	}
	cmd := auction.BindHistory(auction.Rollback{ToSeq: p.ToSeq, SeenSeq: before.Seq}, in)
	d, err := auction.DecideCommand(*before, cmd, auction.DecideContext{
		Now: ev.At, Actor: e.verifyActor(before), Entitlements: e.opts.Entitlements,
		NewID: e.opts.NewID, Random: e.opts.Random,
	})
	if err != nil {
		return problem("decide: %v", err), nil
	}
	if len(d.Events) != 1 || d.Events[0].Type != auction.EventRolledBack {
		return problem("decide gives %d events", len(d.Events)), nil
	}
	got := before.Clone()
	if err := got.ApplyInPlace(d.Events[0]); err != nil {
		return problem("apply: %v", err), nil
	}
	if !sameState(got, *after) {
		return problem("the result differs from the log"), nil
	}
	return "", nil
}

func (e *Engine) verifyActor(s *auction.Auction) auction.Actor { return streamerActor(s.StreamerID) }

// --- SQL --------------------------------------------------------------------------------

// snapshotAtOrBefore returns the newest snapshot at or before seq, or the zero state (ok
// false) when there is none.
func (s *store) snapshotAtOrBefore(ctx context.Context, id string, seq int64) (auction.Auction, bool, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT state FROM auction_snapshots WHERE auction_id = $1 AND seq <= $2
		 ORDER BY seq DESC LIMIT 1`, id, seq).Scan(&raw)
	if db.IsNoRows(err) {
		return auction.Auction{}, false, nil
	}
	if err != nil {
		return auction.Auction{}, false, fmt.Errorf("engine: load snapshot: %w", err)
	}
	var st auction.Auction
	if err := json.Unmarshal(raw, &st); err != nil {
		return auction.Auction{}, false, fmt.Errorf("engine: decode snapshot: %w", err)
	}
	return st, true, nil
}

// eventSeq streams the events (afterSeq, upTo] (upTo 0 = to the end) as an iterator, one row
// at a time; seen, if set, sees each event first. A database error is yielded last.
func (s *store) eventSeq(ctx context.Context, id string, afterSeq, upTo int64, seen func(auction.Event)) iter.Seq2[auction.Event, error] {
	return func(yield func(auction.Event, error) bool) {
		errStop := errors.New("stop")
		err := s.eachEvent(ctx, id, afterSeq, upTo, func(se storedEvent) error {
			if seen != nil {
				seen(se.Event)
			}
			if !yield(se.Event, nil) {
				return errStop
			}
			return nil
		})
		if err != nil && !errors.Is(err, errStop) {
			yield(auction.Event{}, err)
		}
	}
}
