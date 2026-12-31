package engine

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/history"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/profanity"
)

// The public live board (m5-design §3.3): a snapshot per live auction, built from the
// actor's state and cached in the actor, rebuilt at most twice a second however many
// viewers poll it (Cloudflare caches it for 1 s in front of this).

const (
	// publicStale: a cached board younger than this is served even when the auction moved
	// on or the rules changed (at most two builds per second per auction, ADR-0005).
	publicStale = 500 * time.Millisecond
	// publicMaxAge: a board older than this is rebuilt even when nothing the actor knows
	// changed, so redactions and erasures made elsewhere (which the actor is not told of)
	// reach the board within the handle resolution's own 5 s.
	publicMaxAge = 5 * time.Second
	// publicLots is the number of lots on the board (PD5-22); publicContributors the
	// nicknames per lot.
	publicLots         = 100
	publicContributors = 20
	// publicBuildTimeout bounds a build, which waiters share, whoever started it.
	publicBuildTimeout = 3 * time.Second
)

// publicCache is a built board. The body is stored split around serverTimeMs, which is the
// time of the request while the timer runs (the client counts down from it with the Age
// header); otherwise the body is fixed and has an ETag.
type publicCache struct {
	seq, rules int64
	builtAt    time.Time
	running    bool
	head, tail []byte // body = head + serverTimeMs + tail
	body       []byte // fixed body (timer not running)
	etag       string
}

// publicCall is a build in flight; concurrent misses with the same rules and pubGen wait for it.
type publicCall struct {
	rules int64
	gen   int64
	done  chan struct{}
	c     *publicCache
	err   error
}

func (c *publicCache) serve(now time.Time) PublicSnapshot {
	if !c.running {
		return PublicSnapshot{Body: c.body, ETag: c.etag, Seq: c.seq}
	}
	return PublicSnapshot{Body: c.assemble(now), Seq: c.seq}
}

// assemble is the body with serverTimeMs = now.
func (c *publicCache) assemble(now time.Time) []byte {
	b := make([]byte, 0, len(c.head)+len(c.tail)+13)
	b = append(b, c.head...)
	b = strconv.AppendInt(b, now.UnixMilli(), 10)
	return append(b, c.tail...)
}

// PublicLive returns the public board of a live auction, activating its actor as State does
// (one live auction per streamer bounds this). ErrNotFound: unknown or no longer live (the
// caller shows "no live auction"); ErrBlocked: the streamer is blocked; ErrUnavailable: try
// again (draining, the lease is elsewhere).
func (e *Engine) PublicLive(ctx context.Context, auctionID string, r PublicRules) (PublicSnapshot, error) {
	for range attempts {
		a, _, _, err := e.getRetry(ctx, auctionID, "")
		if errors.Is(err, errEnded) {
			return PublicSnapshot{}, ErrNotFound
		}
		if err != nil {
			return PublicSnapshot{}, err
		}
		if a.pubEnded.Load() {
			// Ended, but the actor has not left the registry yet: answer as get will.
			return PublicSnapshot{}, ErrNotFound
		}
		now := e.opts.Now()
		a.pubRead.Store(now.UnixNano())
		snap, err := e.publicFrom(ctx, a, r, now)
		if errors.Is(err, errActorGone) {
			continue
		}
		return snap, err
	}
	return PublicSnapshot{}, ErrUnavailable
}

// publicCached returns an eligible cached snapshot (fresh hit or stale under publicStale).
func (e *Engine) publicCached(a *actor, r PublicRules, now time.Time) (PublicSnapshot, bool) {
	c := a.pub.Load()
	if c == nil {
		return PublicSnapshot{}, false
	}
	age := now.Sub(c.builtAt)
	if c.seq == a.pubSeq.Load() && c.rules == r.Version && age < publicMaxAge {
		e.m.publicRequests.WithLabelValues("hit").Inc()
		return c.serve(now), true
	}
	if age < publicStale {
		e.m.publicRequests.WithLabelValues("stale").Inc()
		return c.serve(now), true
	}
	return PublicSnapshot{}, false
}

// publicFrom serves a's board from its cache (hit, or stale under publicStale) or builds
// it, sharing a build in flight with the same rules and erasure generation.
func (e *Engine) publicFrom(ctx context.Context, a *actor, r PublicRules, now time.Time) (PublicSnapshot, error) {
	if snap, ok := e.publicCached(a, r, now); ok {
		return snap, nil
	}
	a.pubMu.Lock()
	// Recheck cache under pubMu: a preceding build may have just published and cleared pubCalls.
	if snap, ok := e.publicCached(a, r, now); ok {
		a.pubMu.Unlock()
		return snap, nil
	}
	call := a.pubCalls[r.Version]
	if call == nil || call.gen != a.pubGen {
		call = &publicCall{rules: r.Version, gen: a.pubGen, done: make(chan struct{})}
		if a.pubCalls == nil {
			a.pubCalls = map[int64]*publicCall{}
		}
		a.pubCalls[r.Version] = call
		a.pubMu.Unlock()
		bctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), publicBuildTimeout)
		call.c, call.err = e.buildPublic(bctx, a, r)
		cancel()
		a.pubMu.Lock()
		if a.pubCalls[r.Version] == call {
			delete(a.pubCalls, r.Version)
		}
		a.pubMu.Unlock()
		close(call.done)
	} else {
		a.pubMu.Unlock()
	}
	select {
	case <-call.done:
	case <-ctx.Done():
		return PublicSnapshot{}, ctx.Err()
	}
	if call.err != nil {
		return PublicSnapshot{}, call.err
	}
	e.m.publicRequests.WithLabelValues("build").Inc()
	return call.c.serve(e.opts.Now()), nil
}

// dropPublic forgets the cached board and detaches in-flight builds so any read starting
// after dropPublic builds fresh against the updated state. Called in the actor goroutine
// whenever the board's inputs change outside a seq (reload, erasure).
func (a *actor) dropPublic() {
	a.pubMu.Lock()
	a.pubGen++
	a.pub.Store(nil)
	clear(a.pubCalls)
	a.pubMu.Unlock()
}

// publicInput is what a build copies out of the actor; the rest runs outside it.
type publicInput struct {
	gen     int64
	live    bool
	seq     int64
	auction dto.PublicLiveAuction
	timer   dto.Timer
	running bool
	lots    []publicLotIn // the top publicLots by effective amount, ties by number
	more    int
	pool    int64             // Σ max(0, effective) over every lot
	names   map[string]string // the bidders' nicknames (with nicknames shown)
}

type publicLotIn struct {
	lot     dto.PublicLot // number, name, type, links, total
	id      string
	eff     int64
	bidders []string // distinct participant ids by first bid (with nicknames shown)
}

// publicInput runs in the actor goroutine.
func (a *actor) publicInput(nicknames bool) publicInput {
	s := &a.state
	a.pubMu.Lock()
	in := publicInput{gen: a.pubGen}
	a.pubMu.Unlock()
	in.live, in.seq = s.Status == auction.StatusLive, s.Seq
	in.auction = dto.PublicLiveAuction{ID: s.ID, Name: s.Name, Type: s.Type, TypeLabel: s.TypeLabel, CreatedAt: s.CreatedAt}
	in.timer, in.running = timerDTO(s.Timer), s.Timer.State == auction.TimerRunning
	eff := auction.Effective(s.Lots)
	order := make([]int, len(s.Lots))
	for i := range order {
		order[i] = i
		in.pool += max(0, eff[i])
	}
	slices.SortFunc(order, func(i, j int) int {
		return cmp.Or(cmp.Compare(eff[j], eff[i]), cmp.Compare(s.Lots[i].Number, s.Lots[j].Number))
	})
	if len(order) > publicLots {
		in.more, order = len(order)-publicLots, order[:publicLots]
	}
	if nicknames {
		in.names = map[string]string{}
	}
	in.lots = make([]publicLotIn, len(order))
	for k, i := range order {
		l := s.Lots[i]
		p := publicLotIn{lot: dto.NewPublicLot(l, dto.PublicView{ShowTotals: true}), id: l.ID, eff: eff[i]}
		if nicknames {
			type firstBid struct {
				at  time.Time
				idx int
			}
			first := map[string]firstBid{}
			for bi, b := range l.Bids {
				id := b.ParticipantID
				if id == "" {
					continue
				}
				if prev, ok := first[id]; !ok || b.CreatedAt.Before(prev.at) {
					if !ok {
						p.bidders = append(p.bidders, id)
						in.names[id] = a.view.names[id]
						first[id] = firstBid{at: b.CreatedAt, idx: bi}
					} else {
						first[id] = firstBid{at: b.CreatedAt, idx: prev.idx}
					}
				}
			}
			slices.SortFunc(p.bidders, func(x, y string) int {
				fx, fy := first[x], first[y]
				return cmp.Or(fx.at.Compare(fy.at), cmp.Compare(fx.idx, fy.idx))
			})
		}
		in.lots[k] = p
	}
	return in
}

// buildPublic copies the actor's state, reads what the actor does not know (who is erased,
// staff or redacted; which lot names an admin hid) and builds, encodes and caches the board.
func (e *Engine) buildPublic(ctx context.Context, a *actor, r PublicRules) (*publicCache, error) {
	var in publicInput
	if err := a.query(ctx, func(a *actor) { in = a.publicInput(r.ShowNicknames) }); err != nil {
		return nil, err
	}
	if !in.live {
		return nil, ErrNotFound // ended; the actor is stopping
	}
	ids := make([]string, 0, len(in.names))
	for id := range in.names {
		if uuidPattern.MatchString(id) {
			ids = append(ids, id)
		}
	}
	hidden, hiddenLots, err := e.st.publicHidden(ctx, a.streamerID, a.id, ids)
	if err != nil {
		return nil, err
	}
	clean := func(s string) string { return s }
	if r.Profanity {
		clean = profanity.Default().Clean
	}
	now := e.opts.Now()
	out := dto.PublicLive{
		State: dto.PublicLiveRunning, Seq: in.seq, Auction: &in.auction, Timer: &in.timer,
		Lots: make([]dto.PublicLot, len(in.lots)), MoreLots: in.more,
		TotalsHidden: !r.ShowTotals, ChancesHidden: !r.ShowChances,
	}
	out.Auction.Name, out.Auction.TypeLabel = clean(in.auction.Name), clean(in.auction.TypeLabel)
	for k, p := range in.lots {
		l := p.lot
		if hiddenLots[p.id] {
			l.Name, l.NameHidden = "", true
		} else {
			l.Name = clean(l.Name)
		}
		if !r.ShowTotals {
			l.Total = nil
		}
		if r.ShowChances && in.pool > 0 {
			l.ChanceBp = history.ChanceBp(max(0, p.eff), in.pool)
		}
		if r.ShowNicknames {
			for _, id := range p.bidders {
				if len(l.Contributors) == publicContributors {
					break
				}
				if !uuidPattern.MatchString(id) || hidden[id] {
					continue // no participant row, or erased, staff or redacted
				}
				l.Contributors = append(l.Contributors, clean(cmp.Or(in.names[id], dto.Anonymous)))
			}
		}
		out.Lots[k] = l
	}
	c, err := encodePublic(out, in, r, now)
	if err != nil {
		return nil, err
	}
	e.m.publicBuilds.Inc()
	a.pubMu.Lock()
	if a.pubGen == in.gen {
		a.pub.Store(c)
	}
	a.pubMu.Unlock()
	return c, nil
}

// publicHead is how every live board's JSON starts when encoded with serverTimeMs 0.
var publicHead = []byte(`{"state":"live","serverTimeMs":0,`)

// encodePublic encodes the board once with serverTimeMs 0 and splits it around that value.
// With the timer running every response gets the time it is served (and no validator);
// otherwise the body is fixed at the build time, with a weak ETag over everything but
// serverTimeMs, which the client does not use then (so a rebuild that changed nothing keeps
// answering 304).
func encodePublic(out dto.PublicLive, in publicInput, r PublicRules, now time.Time) (*publicCache, error) {
	c := &publicCache{seq: in.seq, rules: r.Version, builtAt: now, running: in.running}
	out.ServerTimeMs = 0
	b, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(b, publicHead) {
		return nil, fmt.Errorf("engine: public board encodes as %.40q", b)
	}
	n := len(publicHead) - len(`0,`)
	c.head, c.tail = b[:n:n], b[n+1:]
	if c.running {
		return c, nil
	}
	h := fnv.New64a()
	h.Write(b)
	c.etag = fmt.Sprintf(`W/"%s-%d-%d-%x"`, in.auction.ID, in.seq, r.Version, h.Sum64())
	c.body = c.assemble(now)
	return c, nil
}

// publicHidden returns, among ids, the participants a public list leaves out (erased,
// staff, redacted by the streamer or an admin), and the lots of the auction whose names an
// admin hid.
func (s *store) publicHidden(ctx context.Context, streamerID, auctionID string, ids []string) (map[string]bool, map[string]bool, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT 'p', p.id::text FROM participants p
		 WHERE p.id = ANY($3::uuid[]) AND p.streamer_id = $1
		   AND (p.erased_at IS NOT NULL
		        OR (p.source = 'manual' AND p.source_user_key LIKE 'user:%')
		        OR EXISTS (SELECT 1 FROM public_redactions r WHERE r.streamer_id = $1
		                     AND r.kind = 'participant' AND r.participant_id = p.id))
		UNION ALL
		SELECT 'l', r.lot_id::text FROM public_redactions r WHERE r.auction_id = $2 AND r.kind = 'lot'`,
		streamerID, auctionID, ids)
	if err != nil {
		return nil, nil, fmt.Errorf("engine: public hidden: %w", err)
	}
	people, lots := map[string]bool{}, map[string]bool{}
	var kind, id string
	_, err = pgx.ForEachRow(rows, []any{&kind, &id}, func() error {
		if kind == "p" {
			people[id] = true
		} else {
			lots[id] = true
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("engine: public hidden: %w", err)
	}
	return people, lots, nil
}
