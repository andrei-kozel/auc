package engine

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/obs"
	"auc/backend/internal/settings"
)

// Options tune the engine. Zero values get the defaults of m1-design §4.2.
type Options struct {
	InstanceID    string
	OwnerAddr     string        // internal address for Stage 2 forwarding; "" in M1
	LeaseTTL      time.Duration // 10 s
	RenewEvery    time.Duration // 3 s
	IdleAfter     time.Duration // 30 min
	IdleCheck     time.Duration // 1 min
	Mailbox       int           // 256
	Control       int           // 64
	MaxBatch      int           // 64
	SnapshotEvery int           // 200
	TailSize      int           // 1000 events at most in the tail
	TailBytes     int           // 16 MiB: the tail's memory budget (review finding 4)
	TailMinKeep   int           // 100: events kept for undo even above the budget
	IdemTTL       time.Duration // 10 min
	// IdemMax bounds the idempotency map per auction (20,000 entries, about 2 MB). Entries
	// leave by age (IdemTTL); the bound only matters above ~33 commands/s for 10 minutes.
	IdemMax      int
	AcquireRetry time.Duration // 3 s: how long a command waits for a lease held elsewhere
	// HeavyCommands are the wire types that rewrite the whole table (and can write
	// hundreds of KB per event); each auction may run them HeavyBurst times at once and
	// then one per HeavyEvery, else rate_limited (review finding 4).
	HeavyCommands []string
	HeavyEvery    time.Duration // 3 s
	HeavyBurst    int           // 10
	// UndoCommands have a bucket of their own (UndoBurst, then one per UndoEvery), so a
	// spent heavy budget never blocks undoing a clear or a load. Every committed heavy
	// command (and every large event, below) grants one undo credit, used when the undo
	// bucket is empty or the undo itself is large: whatever went through can be undone (QA
	// BUG-02). Credits are spent only by accepted undos.
	UndoCommands []string
	UndoEvery    time.Duration // 1 s
	UndoBurst    int           // 20
	// LargeEventBytes: any other command whose events encode to more than this (lot.delete
	// or lot.merge of lots with thousands of bids, an undo restoring them) takes a heavy token
	// or, for undo, a credit. So large events are written at the heavy rate however they are
	// made, and undo cannot amplify storage (M1 review H6.1).
	LargeEventBytes int // 64 KiB
	// SpinCommands (wheel.spin, wheel.start) have a bucket of their own per auction: SpinBurst at once,
	// then one per SpinEvery (m2-design §4). With spin_in_progress this bounds spins to
	// about one per spin duration. wheel.confirm is not limited.
	SpinCommands []string
	SpinEvery    time.Duration // 2 s
	SpinBurst    int           // 3
	// Rollback (m4-design §6.5): RollbackBurst at once per user, then one per RollbackEvery.
	// A rollback takes no heavy token for its size and earns an undo credit, like the
	// table-wide commands.
	RollbackEvery time.Duration // 10 s
	RollbackBurst int           // 2
	// RollbackPrepareTimeout bounds one rollback preparation (reading the log outside the
	// actor); past it the request answers unavailable. Tests on slow runners raise it.
	RollbackPrepareTimeout time.Duration // 10 s
	Entitlements           auction.Entitlements
	// CheckInvariants runs auction.Check after every event (ENV=dev and tests); a violation
	// is logged at error level and stops the actor.
	CheckInvariants bool
	// OnAuctionChange is told when an auction is created ("live") or ended ("ended"), so
	// every tab of the streamer can follow (the app sends a realtime `auction` message).
	// It must not block.
	OnAuctionChange func(streamerID, auctionID, status string)
	// OnAuctionOpen is told whether the streamer's auction is open for redemptions (live with
	// a running timer), after a commit that changed it and after an activation (m3-design
	// §4.1). It runs off the actor's critical path and must not block.
	OnAuctionOpen func(streamerID, auctionID string, open bool)
	// OnRedemptions is told after a commit that asked for redemption statuses
	// (Decision.Redemptions), so the redemptions job can run. It must not block.
	OnRedemptions func(streamerID string)
	// OnChecks writes the jobs of the AI checks a batch started (Decision.Checks), in the
	// batch's own transaction: a bid is never marked as being checked without its job
	// (m6-design §3). An error rolls the batch back. nil drops them (AI off).
	OnChecks func(ctx context.Context, tx pgx.Tx, streamerID, auctionID string, reqs []auction.CheckRequest) error
	// AIIntake answers the AI part of a streamer's intake rules; the engine reads it before a
	// decision when AIChanged said so and at least every aiTTL. nil = AI is off.
	AIIntake func(ctx context.Context, streamerID string) (auction.AIIntake, error)
	// Rechecks (ai.recheck and ai.choose, which cost a model call) share one bucket per
	// auction: RecheckBurst at once, then one per RecheckEvery.
	RecheckEvery time.Duration // 6 s
	RecheckBurst int           // 10
	// Grants loads the streamer's moderators (m4-design §6.1). nil admits only the streamer.
	Grants Grants
	NewID  func() string
	Now    func() time.Time
	// Random draws wheel tickets and durations: uniform in [0, n). Default
	// auction.RandomFrom(crypto/rand.Reader); tests inject a seeded one (m2-design W1).
	Random func(n int64) (int64, error)
}

func (o Options) withDefaults() Options {
	def := func(d *time.Duration, v time.Duration) {
		if *d <= 0 {
			*d = v
		}
	}
	defInt := func(d *int, v int) {
		if *d <= 0 {
			*d = v
		}
	}
	if o.InstanceID == "" {
		o.InstanceID = "local"
	}
	def(&o.LeaseTTL, 10*time.Second)
	def(&o.RenewEvery, 3*time.Second)
	def(&o.IdleAfter, 30*time.Minute)
	def(&o.IdleCheck, time.Minute)
	def(&o.IdemTTL, 10*time.Minute)
	def(&o.AcquireRetry, 3*time.Second)
	def(&o.HeavyEvery, 3*time.Second)
	def(&o.UndoEvery, time.Second)
	def(&o.SpinEvery, 2*time.Second)
	defInt(&o.SpinBurst, 3)
	def(&o.RollbackEvery, 10*time.Second)
	defInt(&o.RollbackBurst, 2)
	def(&o.RecheckEvery, 6*time.Second)
	defInt(&o.RecheckBurst, 10)
	def(&o.RollbackPrepareTimeout, 10*time.Second)
	defInt(&o.UndoBurst, 20)
	defInt(&o.Mailbox, 256)
	defInt(&o.Control, 64)
	defInt(&o.MaxBatch, 64)
	defInt(&o.SnapshotEvery, 200)
	defInt(&o.TailSize, 1000)
	defInt(&o.TailBytes, 16<<20)
	defInt(&o.TailMinKeep, 100)
	defInt(&o.IdemMax, 20_000)
	defInt(&o.HeavyBurst, 10)
	defInt(&o.LargeEventBytes, 64<<10)
	if o.HeavyCommands == nil {
		o.HeavyCommands = []string{auction.CmdLotsClear, auction.CmdLotsReplace}
	}
	if o.UndoCommands == nil {
		o.UndoCommands = []string{auction.CmdUndo}
	}
	if o.SpinCommands == nil {
		o.SpinCommands = []string{auction.CmdWheelSpin, auction.CmdWheelStart}
	}
	if o.Entitlements.MaxBids <= 0 {
		o.Entitlements.MaxBids = auction.DefaultMaxBids
	}
	if o.Entitlements.MaxLots <= 0 {
		o.Entitlements.MaxLots = auction.DefaultMaxLots
	}
	if o.NewID == nil {
		o.NewID = func() string { return uuid.Must(uuid.NewV7()).String() }
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Random == nil {
		o.Random = auction.RandomFrom(rand.Reader)
	}
	return o
}

// Engine owns the actors of the live auctions on this instance (ADR-0003).
type Engine struct {
	st       *store
	settings *settings.Store
	logger   *slog.Logger
	m        *engineMetrics
	opts     Options

	mu          sync.Mutex
	actors      map[string]*actor
	loading     map[string]*activation
	draining    bool             // guarded by mu, so no activation starts after Drain begins
	blocked     map[string]bool  // streamers blocked on this instance (Block), guarded by mu
	erasedGen   map[string]int64 // per-streamer erasure generation, guarded by mu
	activations sync.WaitGroup   // in-flight activations; Drain waits for them

	drainFlag    atomic.Bool // lock-free copy of draining for hot paths
	quit         chan struct{}
	quitCtx      context.Context // cancelled with quit: in-flight activations stop on Drain
	quitCancel   context.CancelFunc
	quitOnce     sync.Once
	leaseHealthy atomic.Bool
	background   sync.WaitGroup // snapshot writers

	// rules is the newest settings version seen per streamer, so an actor that registers
	// after a change (or receives changes out of order) applies the newest one.
	rulesMu sync.Mutex
	rules   map[string]versionedRules

	// selfParticipants caches each user's own manual participant: "streamerID/userID" → id.
	selfParticipants sync.Map

	grants grantsCache // per-streamer grants for access
	ai     aiGens

	prep       *rollbackPrep // rollback preparations: limits and cache (rollback.go)
	readMu     sync.Mutex
	readLimits map[string]*readLimiter // per user: rollback preview and state at a seq

	hooks  hooks     // test seams; zero in production
	notify *notifier // OnAuctionOpen and OnRedemptions, off the actors' goroutines
}

type versionedRules struct {
	version int
	rules   auction.TimerRules
	wheel   auction.WheelRules
	intake  auction.IntakeRules
	at      time.Time // when it arrived, for sweepCaches
}

// cacheTTL bounds the engine's per-streamer caches (M1 review M10): a user's own participant
// is looked up again after it (so a changed or erased nickname shows), and a settings
// version is kept that long for actors that register after the change.
const cacheTTL = 10 * time.Minute

// sweepCaches drops cache entries older than cacheTTL, so the caches are bounded by the
// streamers active in the last cacheTTL instead of growing with every streamer ever seen.
func (e *Engine) sweepCaches(now time.Time) {
	e.selfParticipants.Range(func(k, v any) bool {
		if now.Sub(v.(selfParticipant).at) >= cacheTTL {
			e.selfParticipants.CompareAndDelete(k, v)
		}
		return true
	})
	e.rulesMu.Lock()
	for id, r := range e.rules {
		if now.Sub(r.at) >= cacheTTL {
			delete(e.rules, id)
		}
	}
	e.rulesMu.Unlock()
	e.grants.sweep(e.opts.Now()) // on the engine clock, like the entries' loadedAt
	e.prep.sweep(now)
	e.sweepReadLimits(now)
}

// hooks let tests inject failures into the database paths.
type hooks struct {
	commit func(ctx context.Context, b commitBatch, real func(context.Context, commitBatch) error) error
	renew  func(ctx context.Context) error // runs inside the renewal's deadline, before the query
	// renewLoading is renew for the renewals of an activation (renewWhileLoading).
	renewLoading func(ctx context.Context) error
	load         func() error
}

type activation struct {
	done chan struct{}
	a    *actor
	err  error
}

// New creates an engine. metrics may be nil (tests); its collectors then go to a private
// registry.
func New(pool *pgxpool.Pool, logger *slog.Logger, metrics *obs.Metrics, opts Options) *Engine {
	e := &Engine{
		st: &store{pool: pool, onChecks: opts.OnChecks}, settings: settings.NewStore(pool), logger: logger,
		m: newEngineMetrics(metrics), opts: opts.withDefaults(),
		actors: map[string]*actor{}, loading: map[string]*activation{}, blocked: map[string]bool{}, erasedGen: map[string]int64{}, quit: make(chan struct{}),
		rules: map[string]versionedRules{}, prep: newRollbackPrep(), readLimits: map[string]*readLimiter{},
	}
	e.quitCtx, e.quitCancel = context.WithCancel(context.Background())
	e.notify = newNotifier(e.opts.OnAuctionOpen, e.opts.OnRedemptions)
	e.leaseHealthy.Store(true)
	return e
}

// now is the engine clock in UTC with microsecond precision, as PostgreSQL stores it.
func (e *Engine) now() time.Time { return e.opts.Now().UTC().Truncate(time.Microsecond) }

func (e *Engine) commit(ctx context.Context, b commitBatch) error {
	if e.hooks.commit != nil {
		return e.hooks.commit(ctx, b, e.st.commit)
	}
	return e.st.commit(ctx, b)
}

func (e *Engine) isHeavy(typ string) bool { return slices.Contains(e.opts.HeavyCommands, typ) }

func (e *Engine) isUndo(typ string) bool { return slices.Contains(e.opts.UndoCommands, typ) }

func (e *Engine) isSpin(typ string) bool { return slices.Contains(e.opts.SpinCommands, typ) }

func isRecheck(typ string) bool { return typ == auction.CmdAIRecheck || typ == auction.CmdAIChoose }

func isRollback(typ string) bool { return typ == auction.CmdRollback }

// Start runs the batched lease renewal and cross-instance notification listener until ctx
// is done or Drain is called.
func (e *Engine) Start(ctx context.Context) {
	go e.renewLoop(ctx)
	go e.listenLoop(ctx)
}

func (e *Engine) renewLoop(ctx context.Context) {
	t := time.NewTicker(e.opts.RenewEvery)
	defer t.Stop()
	lastOK := time.Now()
	lastEraseAt := time.Now().UTC().Add(-time.Second)
	unhealthyAfter := e.unhealthyAfter()
	for {
		select {
		case <-ctx.Done():
			return
		case <-e.quit:
			return
		case <-t.C:
		}
		e.sweepCaches(time.Now())
		actors := e.liveActors()
		if len(actors) == 0 {
			lastOK = time.Now()
			e.leaseHealthy.Store(true)
			continue
		}
		ids := make([]string, len(actors))
		epochs := make([]int64, len(actors))
		streamerSet := map[string]struct{}{}
		streamerIDs := make([]string, 0, len(actors))
		for i, a := range actors {
			ids[i], epochs[i] = a.id, a.epoch
			if _, ok := streamerSet[a.streamerID]; !ok {
				streamerSet[a.streamerID] = struct{}{}
				streamerIDs = append(streamerIDs, a.streamerID)
			}
		}
		var (
			held    map[string]int64
			blocked map[string]bool
			err     error
		)
		// The new expiry is counted from when the query runs, never before it starts: health
		// is measured from the start, so a slow answer cannot stretch it past the leases
		// (M3 review M2).
		started := time.Now()
		rctx, cancel := context.WithDeadline(ctx, e.renewDeadline(lastOK))
		if e.hooks.renew != nil {
			err = e.hooks.renew(rctx)
		}
		if err == nil {
			held, blocked, err = e.st.renewLeases(rctx, e.opts.InstanceID, ids, epochs, e.opts.LeaseTTL)
		}
		cancel()
		if err != nil {
			e.logger.Warn("engine: lease renewal failed", "err", err, "actors", len(ids))
			if time.Since(lastOK) > unhealthyAfter {
				// Commands answer unavailable until a renewal succeeds (m1-design §4.6).
				e.leaseHealthy.Store(false)
			}
			continue
		}
		lastOK = started
		e.leaseHealthy.Store(true)
		for _, a := range actors {
			if blocked[a.id] {
				a.requestStop(stopBlocked)
				continue
			}
			if epoch, ok := held[a.id]; !ok || epoch != a.epoch {
				if a.exiting.Load() {
					continue // released on purpose a moment ago
				}
				e.m.leaseLost.Inc()
				e.logger.Warn("engine: lease lost", "auction", a.id, "epoch", a.epoch)
				a.requestStop(stopFenced)
			}
		}
		// Fallback for cross-instance erasures in case a LISTEN/NOTIFY message was missed.
		ectx, ecancel := context.WithTimeout(ctx, 2*time.Second)
		erasedByStreamer, latest, eerr := e.st.recentErasures(ectx, streamerIDs, lastEraseAt)
		if eerr == nil {
			lastEraseAt = latest
			for sid, pids := range erasedByStreamer {
				e.applyErased(ectx, sid, pids)
			}
		}
		ecancel()
	}
}

// unhealthyAfter is how long renewals may fail before commands answer unavailable: a margin
// before the leases expire (m1-design §4.6).
func (e *Engine) unhealthyAfter() time.Duration {
	return e.opts.LeaseTTL - min(3*time.Second, e.opts.LeaseTTL/3)
}

// renewDeadline bounds one renewal. A slow database must not fail a renewal while the leases
// are still well within their validity: the query may run until the health budget since the
// last success is used up (lastOK + unhealthyAfter), and at least one RenewEvery. It used to
// be RenewEvery alone, so a single response slower than the tick (common under -race on a
// loaded test database, where RenewEvery is 500 ms) failed renewals back to back and made
// commands answer unavailable although every lease was valid. A late renewal never revives an
// expired lease: the UPDATE checks expires_at > now() itself.
func (e *Engine) renewDeadline(lastOK time.Time) time.Time {
	d := lastOK.Add(e.unhealthyAfter())
	if floor := time.Now().Add(e.opts.RenewEvery); d.Before(floor) {
		d = floor
	}
	return d
}

func (e *Engine) liveActors() []*actor {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]*actor, 0, len(e.actors))
	for _, a := range e.actors {
		out = append(out, a)
	}
	return out
}

// Drain stops activations (and waits for the ones in flight), lets every actor finish its
// batch, write a snapshot and release its lease, and waits for them (ADR-0010 step 3,
// m1-design §4.8).
func (e *Engine) Drain(ctx context.Context) (err error) {
	// The hooks goroutine stops last, after the actors (their last signals are told), and
	// also when Drain gives up early; it never waits past ctx.
	defer func() {
		if cerr := e.notify.close(ctx); cerr != nil && err == nil {
			err = fmt.Errorf("engine: drain: hooks: %w", cerr)
		}
	}()
	e.mu.Lock()
	e.draining = true
	e.drainFlag.Store(true)
	e.mu.Unlock()
	e.quitOnce.Do(func() { close(e.quit); e.quitCancel() })
	// Live actors are told at once, before waiting for activations: a hung activation must
	// not keep them from snapshotting and releasing their leases (M1 review M8). Activations
	// still in flight are cancelled (quitCtx) and never register (draining).
	actors := e.liveActors()
	for _, a := range actors {
		a.requestStop(stopDrain)
	}
	if err := waitGroup(ctx, &e.activations); err != nil {
		return fmt.Errorf("engine: drain: activations: %w", err)
	}
	for _, a := range actors {
		select {
		case <-a.done:
		case <-ctx.Done():
			return fmt.Errorf("engine: drain: %w", ctx.Err())
		}
	}
	if err := waitGroup(ctx, &e.background); err != nil {
		return fmt.Errorf("engine: drain: %w", err)
	}
	return nil
}

func waitGroup(ctx context.Context, wg *sync.WaitGroup) error {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// --- settings -----------------------------------------------------------------------------

// SettingsChanged hands new timer, wheel and intake rules (settings version) to the
// streamer's live actor. Older versions than the actor already has are ignored; an actor that
// registers later picks the newest version up when it starts (review finding 8).
func (e *Engine) SettingsChanged(streamerID string, version int, timer auction.TimerRules, wheel auction.WheelRules, intake auction.IntakeRules) {
	r := versionedRules{version: version, rules: timer, wheel: wheel, intake: intake, at: time.Now()}
	e.rulesMu.Lock()
	if cur, ok := e.rules[streamerID]; !ok || version > cur.version {
		e.rules[streamerID] = r
	}
	e.rulesMu.Unlock()
	for _, a := range e.liveActors() {
		if a.streamerID != streamerID {
			continue
		}
		select {
		case a.ctl <- func(a *actor) { a.applyRules(r) }:
		case <-a.done:
		case <-time.After(time.Second):
			// The actor re-reads e.rules after its next batch; nothing is lost.
			e.logger.Warn("engine: settings change not delivered at once", "auction", a.id)
		}
	}
}

func (e *Engine) latestRules(streamerID string) (versionedRules, bool) {
	e.rulesMu.Lock()
	defer e.rulesMu.Unlock()
	r, ok := e.rules[streamerID]
	return r, ok
}

// --- registry ---------------------------------------------------------------------------

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// get returns the auction's actor and who userID is on it (access), activating the actor if
// needed. Access is checked on the auction row first, so a request from someone without a
// grant never activates an actor or takes a lease (review finding 6); it gets ErrForbidden.
// An ended auction returns errEnded with its row and the user's actor; a lease held
// elsewhere returns errNotOwner. userID "" skips the access check and returns a zero actor
// (internal callers).
func (e *Engine) get(ctx context.Context, id, userID string) (*actor, auctionRow, auction.Actor, error) {
	if !uuidPattern.MatchString(id) {
		return nil, auctionRow{}, auction.Actor{}, ErrNotFound
	}
	check := func(streamerID string) (auction.Actor, error) {
		if userID == "" {
			return auction.Actor{}, nil
		}
		return e.access(ctx, streamerID, userID)
	}
	for {
		if e.drainFlag.Load() {
			return nil, auctionRow{}, auction.Actor{}, ErrUnavailable
		}
		e.mu.Lock()
		a, l := e.actors[id], e.loading[id]
		e.mu.Unlock()
		switch {
		case a != nil && a.exiting.Load():
			// Stopping (idle unload, end, fence): wait until it is gone, then look again.
			select {
			case <-a.done:
				continue
			case <-ctx.Done():
				return nil, auctionRow{}, auction.Actor{}, ctx.Err()
			}
		case a != nil:
			row := auctionRow{ID: id, StreamerID: a.streamerID, Status: auction.StatusLive}
			who, err := check(a.streamerID)
			if err != nil {
				return nil, row, auction.Actor{}, err
			}
			if e.isBlocked(a.streamerID) {
				return nil, row, who, ErrBlocked
			}
			if blocked, err := e.st.isUserBlocked(ctx, a.streamerID); err != nil {
				return nil, row, auction.Actor{}, err
			} else if blocked {
				a.requestStop(stopBlocked)
				return nil, row, who, ErrBlocked
			}
			if !e.leaseHealthy.Load() {
				// The leases may have passed to another instance: no stale reads either
				// (M1 review H5; commands are refused in the batch as before).
				return nil, row, auction.Actor{}, ErrUnavailable
			}
			return a, row, who, nil
		}

		row, err := e.st.auction(ctx, id)
		if err != nil {
			return nil, row, auction.Actor{}, err
		}
		who, err := check(row.StreamerID)
		if err != nil {
			return nil, row, auction.Actor{}, err
		}
		// Blocked in the database (any instance) or on this one since Block: no reads, no
		// commands, no activation (m5-design §7.5).
		if row.Blocked || e.isBlocked(row.StreamerID) {
			return nil, row, who, ErrBlocked
		}
		if row.Status == auction.StatusEnded {
			return nil, row, who, errEnded
		}
		if l != nil {
			select {
			case <-l.done:
				if l.err != nil {
					return nil, row, auction.Actor{}, l.err
				}
				continue // registered (or already stopped again): look it up
			case <-ctx.Done():
				return nil, row, auction.Actor{}, ctx.Err()
			}
		}

		if !e.leaseHealthy.Load() {
			return nil, row, auction.Actor{}, ErrUnavailable
		}
		e.mu.Lock()
		if e.draining {
			e.mu.Unlock()
			return nil, row, auction.Actor{}, ErrUnavailable
		}
		if e.actors[id] != nil || e.loading[id] != nil {
			e.mu.Unlock()
			continue // someone else got there first
		}
		l = &activation{done: make(chan struct{})}
		e.loading[id] = l
		e.activations.Add(1)
		e.mu.Unlock()

		// Loading is shared by every waiter, so it must not die with the first request; it
		// does stop when the engine drains (M8). activate renews the lease last, so a slow
		// load never registers an actor whose lease already expired (H5).
		lctx, cancel := context.WithTimeout(e.quitCtx, activateTimeout)
		l.a, l.err = e.activate(lctx, row)

		e.mu.Lock()
		for l.err == nil && !e.draining && !e.blocked[l.a.streamerID] && e.erasedGen[l.a.streamerID] != l.a.erasedGen {
			gen := e.erasedGen[l.a.streamerID]
			e.mu.Unlock()
			if err := l.a.refreshViewAfterErasure(lctx); err != nil {
				l.err = err
			} else {
				l.a.erasedGen = gen
			}
			e.mu.Lock()
		}
		cancel()
		delete(e.loading, id)
		if l.err != nil && e.draining {
			l.err = ErrUnavailable // cancelled by the drain
		}
		if l.err == nil {
			if e.draining {
				l.err = ErrUnavailable
			} else if e.blocked[l.a.streamerID] {
				l.err = ErrBlocked // Block ran while this activation loaded
			} else {
				e.actors[id] = l.a
				// A grant change committed after the activation load found no actor to tell:
				// reload before the first batch (GrantsChanged bumps the generation first).
				if e.grantsGen(l.a.streamerID) != l.a.grantsGen {
					l.a.grantsDirty.Store(true)
				}
				e.m.actorsLive.Inc()
				go l.a.run()
			}
		}
		e.mu.Unlock()
		if l.err != nil && l.a != nil {
			l.a.releaseLease() // loaded during a drain: let the next owner have it
			l.a = nil
		}
		close(l.done)
		e.activations.Done()
		if l.err != nil {
			return nil, row, auction.Actor{}, l.err
		}
		return l.a, row, who, nil
	}
}

// activateTimeout bounds an activation (lease, load, settings, final renewal).
const activateTimeout = 15 * time.Second

// getRetry is get with the M1 blue/green rule: a lease held elsewhere is retried every
// 250 ms for up to AcquireRetry, then ErrUnavailable (m1-design §4.3 step 3).
func (e *Engine) getRetry(ctx context.Context, id, userID string) (*actor, auctionRow, auction.Actor, error) {
	deadline := time.Now().Add(e.opts.AcquireRetry)
	for {
		a, row, who, err := e.get(ctx, id, userID)
		if !errors.Is(err, errNotOwner) {
			return a, row, who, err
		}
		if time.Now().After(deadline) {
			return nil, row, auction.Actor{}, ErrUnavailable
		}
		select {
		case <-time.After(250 * time.Millisecond):
		case <-ctx.Done():
			return nil, row, auction.Actor{}, ctx.Err()
		}
	}
}

func (e *Engine) forget(a *actor) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.actors[a.id] == a {
		delete(e.actors, a.id)
		e.m.actorsLive.Dec()
	}
}

func (e *Engine) auctionChanged(streamerID, auctionID string, status auction.Status) {
	if e.opts.OnAuctionChange != nil {
		e.opts.OnAuctionChange(streamerID, auctionID, string(status))
	}
}
