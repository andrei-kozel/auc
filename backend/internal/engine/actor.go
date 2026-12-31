package engine

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/time/rate"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/moderators"
	"auc/backend/internal/realtime"
	"auc/backend/internal/settings"
)

// envelope is one command on its way through an actor's mailbox.
type envelope struct {
	userID             string
	clientCmdID        string
	typ                string // wire type, for the heavy-command rate limit
	expectSeq          int64
	actor              auction.Actor
	actorParticipantID string
	cmd                auction.Command
	names              map[string]string // participants resolved for this command
	reply              chan reply        // nil for system commands
	system             bool
	// inboxID is set for a delivery (Deliver): the inbox row the command consumes. A row the
	// auction consumed before is answered as a duplicate, without deciding (m3-design §4.2).
	inboxID string
	// post runs on the state after the command's events (in the actor goroutine); its error
	// is the answer once the batch is committed (SubmitIntegration's ErrStillCounted).
	post func(*auction.Auction) error
	// reportSkipped: answer redemption requests the commit did not apply as asked with a
	// RedemptionsSkippedError (SubmitCommand); other commands only log them.
	reportSkipped bool

	res      reply // filled while the batch runs
	postErr  error // post's answer, given once the batch is committed
	dup      *envelope
	fromIdem bool // res came from the idempotency map: not stored again (M1 review H4.2)
	refused  bool // the sender has no grant: answered forbidden, never stored (ledger R2)
}

// internalActor: the integration's and the AI's commands come from our own code, not from a
// user whose grant or limits apply.
func (env *envelope) internalActor() bool {
	return env.actor.Kind == auction.ActorIntegration || env.actor.Kind == auction.ActorAI
}

// metered reports whether the envelope counts in auc_commands_total: client commands, not
// the system's timer or the integration's deliveries and cancellations (m3-design §4.4).
func (env *envelope) metered() bool {
	return !env.system && !env.internalActor()
}

type reply struct {
	res       dto.CommandResult
	err       error
	duplicate bool // a delivery of an inbox row the auction consumed before (res.Seq = its seq)
}

type subscription struct {
	s         realtime.Subscriber
	cancelled atomic.Bool
	userID    string   // who subscribed; a grants reload drops the subscription when they may no longer read
	audience  audience // what the subscriber sees
}

// audience is what a subscriber is shown (m4-design §6.3): everything, or every bid without
// its amount (moderators without View amounts).
type audience string

const (
	audienceFull   audience = "full"
	audienceMasked audience = "masked"
)

// audienceOf is the audience of a reader: full for the streamer and moderators with View
// amounts, masked for other moderators.
func audienceOf(who auction.Actor) audience {
	if canViewAmounts(who) {
		return audienceFull
	}
	return audienceMasked
}

type stopReason int

const (
	stopNone    stopReason = iota
	stopDrain              // snapshot, release, exit
	stopIdle               // same as drain
	stopEnded              // final snapshot and release happened in the commit
	stopFenced             // lost the lease: exit without writing
	stopBroken             // invariant violated or reload failed: exit without a snapshot
	stopBlocked            // the streamer was blocked (m5-design §7.5): as drain, and closes the reward binding
)

func (r stopReason) String() string {
	return [...]string{"none", "drain", "idle", "ended", "fenced", "broken", "blocked"}[r]
}

// actor owns one live auction: its state, log tail, subscribers and timer (m1-design §4.4).
// Everything but the channels and atomics is touched only by its goroutine.
type actor struct {
	e          *Engine
	id         string
	streamerID string
	epoch      int64

	state        auction.Auction
	view         *view
	diff         *differ
	tail         *tail
	idem         *idem
	rules        auction.TimerRules
	wheel        auction.WheelRules  // read at spin time and recorded in the spin
	intake       auction.IntakeRules // what happens to incoming paid bids (M3)
	rulesVersion int                 // settings version of the rules; older changes are ignored
	subs         map[*subscription]struct{}
	// users are the rate buckets of each user who sent a command, created at their first
	// one; only admitted users get one, and a grants reload drops those of users no longer
	// admitted. ceiling is shared by the moderators (m4-design §6.5).
	users   map[string]*buckets
	ceiling buckets
	// rechecks bounds the AI checks people start on this auction (Options.RecheckBurst).
	rechecks *rate.Limiter
	inbox    map[string]int64 // inbox rows this auction consumed → seq of their BidQueued
	open     bool             // live with a running timer, as last told to OnAuctionOpen

	mailbox chan *envelope
	ctl     chan func(*actor)
	stopc   chan stopReason
	done    chan struct{}
	timer   *time.Timer

	lastSnapshotSeq atomic.Int64
	snapshotting    atomic.Bool
	lastCommand     time.Time
	dirty           bool        // a commit failed: state may be ahead of the database
	stop            stopReason  // set inside the goroutine to end the loop
	exiting         atomic.Bool // set when the loop ends; lookups wait for done instead

	// grants are the streamer's active moderator grants, the authority for every command the
	// actor decides (m4-design §6.1); nil without Options.Grants. grantsGen is the engine's
	// grants generation before the activation load: a change in between marks them dirty at
	// registration. grantsDirty: reload before the next batch (set by every GrantsChanged and
	// by a reload that failed). grantsLoadedAt (engine clock): grants older than grantsTTL are
	// reloaded too, which bounds the lag of a change committed on another instance.
	grants         map[string]moderators.Grant
	grantsGen      int64
	grantsDirty    atomic.Bool
	grantsLoadedAt time.Time
	// The public live board (m5-design §3.3, public.go): pubSeq is state.Seq as of the last
	// loop iteration, pub the latest built snapshot, pubRead the engine-clock time (Unix ns)
	// of the last public read, which keeps the actor from idling out while the board is
	// watched. pubMu guards pubCalls (in-flight builds keyed by rules version) and pubGen.
	pubSeq   atomic.Int64
	pub      atomic.Pointer[publicCache]
	pubRead  atomic.Int64
	pubMu    sync.Mutex
	pubCalls map[int64]*publicCall
	pubGen   int64 // bumped by dropPublic; a build stores/joins only if unchanged (guarded by pubMu)
	// pubEnded is set when a commit ends the auction, before anyone is answered: the actor
	// stays registered until its loop exits, and the board must not be served meanwhile.
	pubEnded atomic.Bool

	// ai is the AI part of the intake rules (ai.go), with its generation and read time.
	ai         auction.AIIntake
	aiGen      int64
	aiLoadedAt time.Time

	// erasedGen is the engine's erasure generation captured before load(): if an erasure ran
	// while the actor was activating in e.loading, registration refreshes the view before
	// serving any reads or subscribers.
	erasedGen int64

	// lastTeam is the team the subscribers know: set at activation, and published as a `team`
	// message by a reload that changes it (m4-design §7.3).
	lastTeam []dto.TeamMember
}

// grantsLoadTimeout bounds a reload of the grants in the actor goroutine.
const grantsLoadTimeout = 5 * time.Second

// loadGrants reads the streamer's active grants into the actor. With no Options.Grants only
// the streamer is admitted.
func (a *actor) loadGrants(ctx context.Context) error {
	if a.e.opts.Grants == nil {
		a.grants = nil
		return nil
	}
	at := a.e.opts.Now() // before the read: the grants are no newer than this
	g, err := a.e.opts.Grants.Active(ctx, a.streamerID)
	if err != nil {
		return fmt.Errorf("engine: load grants of %s: %w", a.streamerID, err)
	}
	a.e.m.grantsReloads.Inc()
	a.grants, a.grantsLoadedAt = g, at
	return nil
}

// grantsStale reports whether the grants must be reloaded before they admit anyone: a change
// is pending (grantsDirty) or they are older than grantsTTL. Never without Options.Grants.
func (a *actor) grantsStale() bool {
	if a.grantsDirty.Load() {
		return true
	}
	return a.e.opts.Grants != nil && a.e.opts.Now().Sub(a.grantsLoadedAt) >= grantsTTL
}

// reloadGrants reloads the grants in the actor goroutine (ctl, or the batch, subscribe, a
// read (withState) and the idle check when they are stale). The flag is cleared first, so a
// GrantsChanged arriving during the load is not lost; a failed load sets it again and the old
// grants are not used: the next batch retries and fails until a load succeeds.
func (a *actor) reloadGrants() bool {
	a.grantsDirty.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), grantsLoadTimeout)
	defer cancel()
	if err := a.loadGrants(ctx); err != nil {
		a.grantsDirty.Store(true)
		a.e.logger.Warn("engine: reload grants failed", "auction", a.id, "err", err)
		return false
	}
	a.onGrantsReloaded()
	return true
}

// onGrantsReloaded runs after every successful reload (not after the activation load, when
// there is nothing to prune yet). Per-user rate buckets and subscriptions hook in here.
func (a *actor) onGrantsReloaded() {
	// Buckets only for admitted users, so the map is bounded by the grants (a re-granted
	// moderator starts with full buckets again, which only the streamer can cause).
	for id := range a.users {
		if _, ok := a.actorFor(id); !ok {
			delete(a.users, id)
		}
	}
	// A reader who lost access is told once, counted as a read refusal, and dropped; the
	// socket stays open and forgets the subscription (Ended; m4-design §6.2).
	// A reader whose View amounts flipped gets a fresh snapshot in the new audience (§6.2):
	// the client's bids are in the old one, and ops only ever add to them.
	// The team is refreshed first, so a re-snapshot (stateFor) carries the current one.
	team := a.team()
	teamChanged := !slices.Equal(team, a.lastTeam)
	a.lastTeam = team
	var frame []byte
	for sub := range a.subs {
		if sub.cancelled.Load() {
			delete(a.subs, sub)
			continue
		}
		who, ok := a.actorFor(sub.userID)
		if !ok || !canRead(who) {
			a.dropReader(sub, &frame)
			continue
		}
		if aud := audienceOf(who); aud != sub.audience {
			sub.audience = aud
			st := a.stateFor(who)
			sub.s.Enqueue(snapshotFrame(a.id, &st))
		}
	}
	// Those who remain hear of a change of the team: who is on it, not what they may do.
	if teamChanged {
		a.publish(teamFrame(a.id, team))
	}
}

// dropReader tells a subscriber who may not read (once), counts the refusal and drops them;
// the socket stays open and forgets the subscription (Ended). frame is the forbidden frame,
// encoded on first use and shared across the caller's loop.
func (a *actor) dropReader(sub *subscription, frame *[]byte) {
	if *frame == nil {
		*frame = errorFrame(a.id, realtime.ErrCodeForbidden, "not allowed")
	}
	if !sub.cancelled.Swap(true) {
		sub.s.Enqueue(*frame)
		sub.s.Ended(a.id)
		a.e.m.forbidden.WithLabelValues(forbiddenRead).Inc()
	}
	delete(a.subs, sub)
}

// team is the team of the actor's streamer by its grants (teamOf).
func (a *actor) team() []dto.TeamMember { return teamOf(a.streamerID, a.grants) }

// mayRead reports whether userID may read this auction by the actor's grants. An empty user
// never may (internal callers do not subscribe).
func (a *actor) mayRead(userID string) bool {
	who, ok := a.actorFor(userID)
	return ok && canRead(who)
}

// actorFor is who userID is on this auction by the actor's grants: the streamer, a moderator
// with their grant's permissions, or false.
func (a *actor) actorFor(userID string) (auction.Actor, bool) {
	return actorOf(a.streamerID, userID, a.grants)
}

// errActorGone: the actor stopped before running a query; the caller looks it up again.
var errActorGone = errors.New("engine: actor stopped")

// requestStop asks the actor to stop after its current batch. Never blocks.
func (a *actor) requestStop(r stopReason) {
	select {
	case a.stopc <- r:
	default:
	}
}

// query runs f in the actor goroutine between batches and waits for it. If ctx ends while
// f is queued, f may still run later; callers whose f has effects must guard against that
// (see Subscribe). errActorGone means f never ran.
func (a *actor) query(ctx context.Context, f func(*actor)) error {
	done := make(chan struct{})
	select {
	case a.ctl <- func(a *actor) { f(a); close(done) }:
	case <-a.done:
		return errActorGone
	case <-ctx.Done():
		return ctx.Err()
	}
	select {
	case <-done:
		return nil
	case <-a.done:
		select {
		case <-done:
			return nil
		default:
			return errActorGone
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// --- activation (m1-design §4.5) ------------------------------------------------------

// activate acquires the lease and loads the auction; get has already checked the row and
// the caller's access.
func (e *Engine) activate(ctx context.Context, row auctionRow) (*actor, error) {
	id := row.ID
	epoch, err := e.st.acquireLease(ctx, id, e.opts.InstanceID, e.opts.OwnerAddr, e.opts.LeaseTTL)
	if err != nil {
		return nil, err
	}
	// The actor is not registered yet, so renewLoop does not renew its lease: keep it alive
	// while a slow load runs (up to activateTimeout), so it can finish.
	defer e.renewWhileLoading(ctx, id, epoch)()
	a := &actor{
		e: e, id: id, streamerID: row.StreamerID, epoch: epoch,
		subs:     map[*subscription]struct{}{},
		mailbox:  make(chan *envelope, e.opts.Mailbox),
		ctl:      make(chan func(*actor), e.opts.Control),
		stopc:    make(chan stopReason, 1),
		done:     make(chan struct{}),
		timer:    time.NewTimer(time.Hour),
		users:    map[string]*buckets{},
		ceiling:  newBuckets(&e.opts, ceilingScale),
		rechecks: rate.NewLimiter(rate.Every(e.opts.RecheckEvery), e.opts.RecheckBurst),
		pubCalls: map[int64]*publicCall{},
	}
	a.timer.Stop()
	a.erasedGen = e.erasureGen(row.StreamerID)
	if err := a.load(ctx); err != nil {
		a.releaseLease()
		return nil, err
	}
	a.grantsGen = e.grantsGen(row.StreamerID)
	if err := a.loadGrants(ctx); err != nil {
		a.releaseLease()
		return nil, err
	}
	a.lastTeam = a.team() // nobody subscribed yet: nothing to publish
	sett, err := e.settings.Get(ctx, row.StreamerID)
	if err != nil {
		a.releaseLease()
		return nil, err
	}
	// The load may have taken longer than the lease (it is not renewed before the actor
	// registers): renew it now, and give up if it is gone or the streamer was blocked (M1 review H5.2).
	held, blocked, err := e.st.renewLeases(ctx, e.opts.InstanceID, []string{id}, []int64{epoch}, e.opts.LeaseTTL)
	if err != nil {
		a.releaseLease()
		return nil, err
	}
	if blocked[id] {
		a.releaseLease()
		return nil, ErrBlocked
	}
	if held[id] != epoch {
		e.logger.Warn("engine: lease expired while loading", "auction", id, "epoch", epoch)
		return nil, errNotOwner
	}
	a.rules, a.wheel, a.intake, a.rulesVersion = settings.TimerRules(sett), settings.WheelRules(sett), settings.IntakeRules(sett), sett.Version
	a.lastCommand = e.opts.Now()
	e.logger.Info("auction actor started", "auction", id, "epoch", epoch, "seq", a.state.Seq)
	return a, nil
}

// renewWhileLoading renews the lease every RenewEvery until the returned stop is called
// (which cancels a renewal in flight and waits for the renewer, so a slow database does not
// hold activate up; M3 review L1). A lease lost meanwhile is caught by activate's final
// renewal.
func (e *Engine) renewWhileLoading(ctx context.Context, id string, epoch int64) (stop func()) {
	loopCtx, cancelLoop := context.WithCancel(ctx)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		t := time.NewTicker(e.opts.RenewEvery)
		defer t.Stop()
		lastOK := time.Now()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-t.C:
				started := time.Now() // as in renewLoop (M3 review M2)
				rctx, cancel := context.WithDeadline(loopCtx, e.renewDeadline(lastOK))
				var err error
				if e.hooks.renewLoading != nil {
					err = e.hooks.renewLoading(rctx)
				}
				if err == nil {
					_, _, err = e.st.renewLeases(rctx, e.opts.InstanceID, []string{id}, []int64{epoch}, e.opts.LeaseTTL)
				}
				if err != nil {
					if loopCtx.Err() == nil {
						e.logger.Warn("engine: renew lease while loading", "auction", id, "err", err)
					}
				} else {
					lastOK = started
				}
				cancel()
			}
		}
	}()
	return func() { cancelLoop(); <-exited }
}

// applyRules takes timer and wheel rules of a settings version newer than the current one.
func (a *actor) applyRules(r versionedRules) {
	if r.version > a.rulesVersion {
		a.rules, a.wheel, a.intake, a.rulesVersion = r.rules, r.wheel, r.intake, r.version
	}
}

// load reads the latest snapshot and the events after it, replays them, rebuilds the tail
// and the idempotency map, and loads names and messages.
func (a *actor) load(ctx context.Context) error {
	e := a.e
	if e.hooks.load != nil {
		if err := e.hooks.load(); err != nil {
			return err
		}
	}
	base, hasSnap, err := e.st.latestSnapshot(ctx, a.id)
	if err != nil {
		return err
	}
	var from int64
	if hasSnap {
		from = max(0, base.Seq-int64(e.opts.TailSize))
	}
	stored, err := e.st.events(ctx, a.id, from, 0)
	if err != nil {
		return err
	}
	// Pass 1: replay on a copy to learn every participant and message the state needs.
	probe := base.Clone()
	for _, se := range stored {
		if se.Event.Seq <= base.Seq {
			continue
		}
		if err := probe.ApplyInPlace(se.Event); err != nil {
			return a.loadFailed(fmt.Errorf("replay seq %d: %w", se.Event.Seq, err))
		}
	}
	if err := auction.Check(probe); err != nil {
		return a.loadFailed(err)
	}
	// Names and messages of the bids in the state and of every bid the loaded events carry:
	// undo restores deleted and cleared bids from the tail, and they must keep their
	// nickname and message after a restart (M1 review H3).
	events := make([]auction.Event, len(stored))
	for i, se := range stored {
		events[i] = se.Event
	}
	v, err := e.newView(ctx, &probe, tailBids(events))
	if err != nil {
		return err
	}
	// Pass 2: replay again with the differ, so resumes inside the replayed part are served
	// from the tail.
	state := base
	d := newDiffer(v, &state)
	t := newTail(e.opts.TailSize, e.opts.TailBytes, e.opts.TailMinKeep)
	m := newIdem(e.opts.IdemTTL, e.opts.IdemMax)
	cutoff := e.opts.Now().Add(-e.opts.IdemTTL)
	// A command's events are consecutive and share its client_cmd_id; all of them are seeded
	// under the user who submitted it, including events attributed to the system (H4.3).
	var groupCmd, groupUser string
	for _, se := range stored {
		var live json.RawMessage
		if se.Event.Seq > base.Seq {
			ops, err := d.apply(&state, se.Event)
			if err != nil {
				return a.loadFailed(fmt.Errorf("replay seq %d: %w", se.Event.Seq, err))
			}
			if !isReset(ops) {
				if live, err = json.Marshal(liveEvent(se.Event, ops)); err != nil {
					return err
				}
			}
		}
		t.append(se.Event, live, se.size)
		if se.ClientCmdID != groupCmd {
			groupCmd, groupUser = se.ClientCmdID, ""
		}
		if groupUser == "" {
			groupUser = se.Event.Actor.ID // for rows from before client_user_id
		}
		if se.ClientCmdID != "" && se.Event.At.After(cutoff) {
			// client_user_id when stored; else the first actor of the command's events,
			// else the streamer (the only submitter in M1).
			m.seed(cmp.Or(se.UserID, groupUser, a.streamerID), se.ClientCmdID, se.Event.Seq, se.Event.At)
		}
	}
	consumed, err := e.st.consumedInbox(ctx, a.id)
	if err != nil {
		return err
	}
	a.state, a.view, a.diff, a.tail, a.idem, a.inbox = state, v, d, t, m, consumed
	// A reload may return to a seq the dropped state also had: never serve a board built
	// from state that did not commit.
	a.dropPublic()
	a.pubSeq.Store(state.Seq)
	if state.Status != auction.StatusLive {
		return errEnded // the state is set: a reload publishes the final one
	}
	a.lastSnapshotSeq.Store(base.Seq)
	a.dirty = false
	return nil
}

func (a *actor) loadFailed(err error) error {
	a.e.logger.Error("engine: auction state is broken; not loading it", "auction", a.id, "err", err)
	a.e.m.brokenLoads.Inc()
	return fmt.Errorf("engine: load auction %s: %w", a.id, err)
}

// --- the loop (m1-design §4.4) ----------------------------------------------------------

func (a *actor) run() {
	defer a.exit()
	a.checkRules()
	a.armTimer()
	a.signalOpen(true)
	idle := time.NewTicker(a.e.opts.IdleCheck)
	defer idle.Stop()
	for a.stop == stopNone {
		// A stop request wins over queued work: a fenced or draining actor serves no
		// stale reads and starts no doomed batch (M1 review M7).
		select {
		case r := <-a.stopc:
			a.stop = r
			continue
		default:
		}
		select {
		case env := <-a.mailbox:
			a.batch(env, false)
		case <-a.timer.C:
			a.batch(nil, true)
		case f := <-a.ctl:
			f(a)
			continue
		case <-idle.C:
			// A change ctl could not carry, or one made on another instance, reaches an idle
			// actor here: a revoked reader is dropped, and does not keep the actor up.
			if a.grantsStale() {
				a.reloadGrants()
			}
			if a.idle() {
				a.stop = stopIdle
			}
		case r := <-a.stopc:
			a.stop = r
		}
		a.pubSeq.Store(a.state.Seq)
		a.checkRules()
	}
}

// checkRules applies settings changes that arrived while this actor was not registered yet
// (or whose delivery timed out).
func (a *actor) checkRules() {
	if r, ok := a.e.latestRules(a.streamerID); ok {
		a.applyRules(r)
	}
}

func (a *actor) idle() bool {
	a.pruneSubs()
	now := a.e.opts.Now()
	return len(a.subs) == 0 && len(a.mailbox) == 0 && a.state.Timer.State != auction.TimerRunning &&
		now.Sub(a.lastCommand) >= a.e.opts.IdleAfter && now.Sub(time.Unix(0, a.pubRead.Load())) >= a.e.opts.IdleAfter
}

// pruneSubs drops cancelled subscriptions (their cancel may not have reached ctl).
func (a *actor) pruneSubs() {
	for sub := range a.subs {
		if sub.cancelled.Load() {
			delete(a.subs, sub)
		}
	}
}

// exit runs in the actor goroutine when the loop ends.
//
// Commands still in the mailbox are not answered: Submit sees done, finds no reply and
// retries, so a command racing an idle unload gets a fresh actor and one racing the end
// gets 409 ended (review finding 7). Subscribers are told to resubscribe, except after the
// end (the final frame was the last word) and on drain (the socket closes with 1012 next,
// which carries the reconnect hint) (review finding 3).
func (a *actor) exit() {
	a.exiting.Store(true)
	a.timer.Stop()
	if (a.stop == stopEnded || a.stop == stopBroken || a.stop == stopBlocked) && a.open {
		// Nobody serves the auction any more (or it ended): close the reward binding. A
		// drained or fenced actor leaves it as is; the next owner tells it on activation.
		a.open = false
		a.e.notify.open(a.streamerID, a.id, false)
	}
	switch a.stop {
	case stopDrain, stopIdle, stopBlocked:
		if !a.dirty && a.state.Seq > a.lastSnapshotSeq.Load() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if err := a.e.st.writeSnapshot(ctx, a.id, a.e.opts.InstanceID, a.epoch, a.state); err != nil {
				a.e.logger.Warn("engine: final snapshot failed", "auction", a.id, "err", err)
			} else {
				a.e.m.snapshots.Inc()
			}
			cancel()
		}
		a.releaseLease()
	case stopBroken:
		a.releaseLease()
	}
	if a.stop != stopEnded && a.stop != stopDrain {
		a.pruneSubs()
		frame := errorFrame(a.id, realtime.ErrCodeUnavailable, "the auction restarted; subscribe again")
		for sub := range a.subs {
			sub.s.Enqueue(frame)
		}
	}
	a.e.forget(a)
	close(a.done)
	a.e.logger.Info("auction actor stopped", "auction", a.id, "reason", a.stop.String(), "seq", a.state.Seq)
}

func (a *actor) releaseLease() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.e.st.releaseLease(ctx, a.id, a.e.opts.InstanceID, a.epoch); err != nil {
		a.e.logger.Warn("engine: release lease", "auction", a.id, "err", err)
	}
}

func (a *actor) armTimer() {
	a.timer.Stop()
	t := a.state.Timer
	if a.state.Status == auction.StatusLive && t.State == auction.TimerRunning {
		a.timer.Reset(max(0, t.EndsAt.Sub(a.e.opts.Now())))
	}
}

func (a *actor) answer(env *envelope, r reply) {
	if env.reply != nil {
		env.reply <- r
	}
}

// batch processes one envelope (or a timer fire) plus whatever else is already queued.
func (a *actor) batch(first *envelope, timerFired bool) {
	e := a.e
	a.checkRules() // a settings change whose delivery timed out applies before deciding (M7)
	envs := make([]*envelope, 0, e.opts.MaxBatch)
	if first != nil {
		envs = append(envs, first)
	}
	e.m.mailboxDepth.Observe(float64(len(a.mailbox)))
fill:
	for len(envs) < e.opts.MaxBatch {
		select {
		case env := <-a.mailbox:
			envs = append(envs, env)
		default:
			break fill
		}
	}
	if timerFired {
		envs = append(envs, &envelope{
			system: true, cmd: auction.ExpireTimerCommand(),
			actor: auction.Actor{Kind: auction.ActorSystem, Permissions: auction.AllPermissions},
		})
	}
	e.m.batchSize.Observe(float64(len(envs)))

	// Undo credits spent by this batch are refunded if it fails; credits earned are granted
	// only after its commit (M1 review H6.3). Both per user: a credit is its earner's.
	spentCredits, earnedCredits := map[*buckets]int{}, map[*buckets]int{}
	fail := func(err error) {
		for b, n := range spentCredits {
			b.undoCredits += n
		}
		clear(spentCredits)
		clear(earnedCredits)
		for _, env := range envs {
			a.answer(env, reply{err: err})
			if env.metered() {
				e.m.command(err)
			}
		}
		if a.state.Timer.State == auction.TimerRunning {
			a.timer.Reset(time.Second) // retry a pending expiry later, never in a tight loop
		}
	}
	if !e.leaseHealthy.Load() {
		fail(ErrUnavailable)
		return
	}
	// Grants the actor could not reload are never used to admit anyone. They are reloaded
	// before the state: a reload that finds the auction ended sends the final snapshot, which
	// a reader revoked meanwhile must not get.
	if a.grantsStale() && !a.reloadGrants() {
		fail(ErrUnavailable)
		return
	}
	if a.dirty && !a.reload() {
		fail(ErrUnavailable)
		return
	}
	a.refreshAI()
	for _, env := range envs {
		if !env.system {
			a.lastCommand = e.opts.Now()
			break
		}
	}

	now := e.now()
	startSeq := a.state.Seq
	summaryBefore := auction.SummaryOf(a.state)
	log := a.tail.events()
	var (
		stored   []storedEvent
		lives    []json.RawMessage
		liveEvs  []dto.LiveEvent // lives before encoding, masked lazily for the masked audience
		texts    []auction.BidText
		saveLots []auction.SavedLot
		resets   []bool
		ended    bool
		consumed []consumedRow
		settle   []redemptionWrite
		checks   []auction.CheckRequest
		tickets  []auction.TicketUpdate
	)
	inBatch := map[idemKey]*envelope{}
	inboxInBatch := map[string]int64{} // inbox rows delivered earlier in this batch
	for _, env := range envs {
		// A client command is decided as its sender is now, by the grants committed before
		// the batch began (m4-design §6.1), whatever admitted it on its way to the mailbox.
		// Without a grant it is refused before the idempotency map, so a revoked user replays
		// nothing and a re-granted one retrying the same clientCmdId is decided afresh.
		if !env.system && !env.internalActor() {
			who, ok := a.actorFor(env.userID)
			if !ok {
				env.res = reply{err: ErrForbidden}
				env.refused = true
				continue
			}
			env.actor = who
		}
		if env.clientCmdID != "" {
			if hit, ok := a.idem.get(env.userID, env.clientCmdID, now); ok {
				env.res = reply{res: hit.result, err: hit.err}
				env.fromIdem = true
				continue
			}
			k := idemKey{env.userID, env.clientCmdID}
			if orig, ok := inBatch[k]; ok {
				env.dup = orig
				continue
			}
			inBatch[k] = env
		}
		if a.state.Status != auction.StatusLive {
			// An earlier command of this batch ended the auction (M1 review L14).
			env.res = reply{err: endedError()}
			continue
		}
		if env.inboxID != "" {
			seq, seen := a.inbox[env.inboxID]
			if !seen {
				seq, seen = inboxInBatch[env.inboxID]
			}
			if seen {
				env.res = reply{res: dto.CommandResult{Seq: seq, FirstSeq: seq}, duplicate: true}
				continue
			}
		}
		for id, nick := range env.names {
			if _, known := a.view.names[id]; !known {
				a.view.names[id] = nick
			}
		}
		// The acting user's own participant (`user:<id>`) is staff (Bid.Staff).
		if env.actorParticipantID != "" {
			if a.view.staff == nil {
				a.view.staff = map[string]bool{}
			}
			a.view.staff[env.actorParticipantID] = true
		}
		if env.expectSeq != 0 && env.expectSeq != a.state.Seq {
			env.res = reply{err: &ConflictError{Seq: a.state.Seq}}
			continue
		}
		wait, ok, needCredit := a.allow(env)
		if !ok {
			env.res = reply{err: &RateLimitedError{RetryAfter: wait}}
			continue
		}
		d, err := auction.DecideCommand(a.state, env.cmd, auction.DecideContext{
			Now: now, Actor: env.actor, Entitlements: e.opts.Entitlements, Rules: a.rules,
			ActorParticipantID: env.actorParticipantID, Log: log, NewID: e.opts.NewID,
			Random: e.opts.Random, Wheel: a.wheel, Intake: a.intakeRules(),
		})
		if err != nil {
			if auction.CodeOf(err) == auction.CodeConflict {
				err = &ConflictError{Seq: a.state.Seq, Err: err}
			}
			env.res = reply{err: err}
			continue
		}
		// Every event is encoded once: sized here for the large-event limit, then stored and
		// sized for the tail.
		datas := make([][]byte, len(d.Events))
		size := 0
		for i, ev := range d.Events {
			if datas[i], err = json.Marshal(ev); err != nil {
				panic(err) // domain events always marshal
			}
			size += len(datas[i])
		}
		// Deliveries are never rate limited (m3-design §4.2): a payment must not wait.
		var tookHeavy bool
		if env.inboxID == "" {
			wait, ok, tookHeavy = a.allowDecision(env, size, needCredit, spentCredits)
			if !ok {
				env.res = reply{err: &RateLimitedError{RetryAfter: wait}}
				continue
			}
		}
		for _, t := range d.Texts {
			a.view.texts[t.BidID] = t.Message
		}
		for i, ev := range d.Events {
			ops, err := a.diff.apply(&a.state, ev)
			if err == nil && e.opts.CheckInvariants {
				if cerr := auction.Check(a.state); cerr != nil {
					err = fmt.Errorf("invariant violated after seq %d (%s): %w", ev.Seq, ev.Type, cerr)
					a.stop = stopBroken
				}
			}
			if err != nil {
				e.logger.Error("engine: apply failed; reloading", "auction", a.id, "seq", ev.Seq, "type", ev.Type, "err", err)
				a.dirty = true
				fail(ErrUnavailable)
				if a.stop == stopNone && !a.reload() && a.stop == stopNone {
					a.stop = stopBroken
				}
				return
			}
			le := liveEvent(ev, ops)
			live, err := json.Marshal(le)
			if err != nil {
				panic(err) // our own DTOs always marshal
			}
			data := datas[i]
			stored = append(stored, storedEvent{Event: ev, ClientCmdID: env.clientCmdID, UserID: env.userID, CmdSeq: d.Events[0].Seq, Data: data, size: len(data)})
			lives = append(lives, live)
			liveEvs = append(liveEvs, le)
			resets = append(resets, isReset(ops))
			log = append(log, ev)
			ended = ended || auction.IsFinal(ev.Type)
		}
		if env.post != nil {
			env.postErr = env.post(&a.state)
		}
		if env.inboxID != "" && len(d.Events) > 0 {
			consumed = append(consumed, consumedRow{ID: env.inboxID, Seq: d.Events[0].Seq})
			inboxInBatch[env.inboxID] = d.Events[0].Seq
		}
		for _, r := range d.Redemptions {
			settle = append(settle, redemptionWrite{InboxID: r.InboxID, Status: r.Status, UserID: env.userID, env: env})
		}
		checks = append(checks, d.Checks...)
		tickets = append(tickets, d.Tickets...)
		env.res = reply{res: dto.CommandResult{Seq: a.state.Seq}}
		if len(d.Events) > 0 {
			env.res.res.FirstSeq = d.Events[0].Seq
			if env.metered() && (e.isHeavy(env.typ) || isRollback(env.typ) || tookHeavy) {
				// Only what took the heavy budget earns a credit (not an undo paid with
				// one), granted to its sender once the batch is committed (H6.3).
				earnedCredits[a.limitsOf(env).user]++
			}
		}
		texts = append(texts, d.Texts...)
		if d.Autosave != nil {
			saveLots = d.Autosave
		}
	}

	// A batch with no events but redemption statuses (a refund of bids already gone) still
	// commits (m3-design §4.3).
	if len(stored) > 0 || len(settle) > 0 {
		cb := commitBatch{
			AuctionID: a.id, StreamerID: a.streamerID, Instance: e.opts.InstanceID, Epoch: a.epoch,
			Events: stored, Texts: texts, Consumed: consumed, Redemptions: settle, Checks: checks, Tickets: tickets,
			Result: &commitResult{},
		}
		if after := auction.SummaryOf(a.state); !after.Equal(summaryBefore) {
			cb.Summary = &after
		}
		if saveLots != nil {
			cb.Autosave = &autosave{ID: e.opts.NewID(), Name: a.state.Name, Type: a.state.Type, TypeLabel: a.state.TypeLabel, Lots: saveLots}
		}
		if ended {
			cb.Final = &a.state
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		start := time.Now()
		err := e.commit(ctx, cb)
		cancel()
		e.m.commitSeconds.Observe(time.Since(start).Seconds())
		switch {
		case errors.Is(err, errFenced):
			e.m.leaseLost.Inc()
			e.logger.Warn("engine: fenced; stopping the actor", "auction", a.id, "epoch", a.epoch)
			fail(ErrUnavailable)
			a.stop = stopFenced
			return
		case err != nil:
			if errors.Is(err, errInboxConflict) {
				// A stale or repeated delivery raced a consumed row: nothing was written; the
				// caller's retry finds the row's new state (m3-design §4.3).
				e.m.inboxConflicts.Inc()
				e.logger.Warn("engine: inbox row already consumed; batch rolled back", "auction", a.id)
			} else {
				e.logger.Error("engine: commit failed; reloading", "auction", a.id, "err", err)
			}
			a.dirty = true
			fail(ErrUnavailable)
			if !a.reload() {
				if a.stop == stopNone { // not ended after all (L14)
					a.stop = stopBroken
				}
				return
			}
			if a.state.Seq != startSeq {
				// The commit did land after all: clients missed it, so give them a snapshot.
				a.resyncSubscribers()
			}
			return
		}
		for b, n := range earnedCredits {
			b.undoCredits = min(b.undoCredits+n, e.opts.HeavyBurst)
		}
		for _, c := range consumed {
			a.inbox[c.ID] = c.Seq
		}
		if len(settle) > 0 {
			e.notify.redemptions(a.streamerID)
			a.reportSkipped(settle, cb.Result.Skipped)
		}
		for i, se := range stored {
			if se.Event.Type == auction.EventWheelSpun {
				e.m.spins.Inc()
			}
			live := lives[i]
			if resets[i] {
				live = nil // a resume across a reset gets a snapshot; keep the tail small
			}
			a.tail.append(se.Event, live, se.size)
		}
		a.publishEvents(liveEvs, lives)
	}

	// Announce an end before answering, so the streamer's other tabs hear about it no later
	// than the tab that ended the auction (and tests can rely on the order).
	if ended {
		a.pubEnded.Store(true)
		a.e.auctionChanged(a.streamerID, a.id, auction.StatusEnded)
	}
	a.signalOpen(false)
	for _, env := range envs {
		if env.res.err == nil && env.postErr != nil {
			env.res.err = env.postErr
		}
		if env.dup != nil {
			env.res = env.dup.res
		} else {
			if env.clientCmdID != "" && !env.fromIdem && !env.refused {
				// Errors are cached too, by design (m1-design §4.4): a retry with the same
				// clientCmdId gets the same answer for IdemTTL; a new attempt needs a new id.
				a.idem.put(env.userID, env.clientCmdID, idemEntry{result: env.res.res, err: env.res.err, at: now})
			}
			if !env.fromIdem {
				// Refused here: no grant, or a permission the decision found missing. A
				// replayed or duplicate answer was counted when it was decided.
				e.m.refused(forbiddenCommand, env.res.err)
			}
		}
		a.answer(env, env.res)
		if env.metered() {
			e.m.command(env.res.err)
		}
	}

	if ended {
		a.stop = stopEnded
		return
	}
	a.armTimer()
	a.maybeSnapshot()
}

// reportSkipped hands each command the redemption requests the commit did not apply as
// asked: SubmitCommand answers them (success with a warning), other commands log them.
// skipped is aligned with settle, so two requests of one batch for the same row get their own
// outcome (M3 review H1).
func (a *actor) reportSkipped(settle []redemptionWrite, skipped []string) {
	byEnv := map[*envelope][]dto.RedemptionSkip{}
	for i, r := range settle {
		if i < len(skipped) && skipped[i] != "" {
			byEnv[r.env] = append(byEnv[r.env], dto.RedemptionSkip{ID: r.InboxID, Reason: skipped[i]})
		}
	}
	for env, list := range byEnv {
		if env.reportSkipped {
			if env.postErr == nil {
				env.postErr = &RedemptionsSkippedError{Skipped: list}
			}
			continue
		}
		a.e.logger.Warn("engine: redemption statuses not applied as asked", "auction", a.id, "count", len(list))
	}
}

// signalOpen tells OnAuctionOpen whether the auction is open for redemptions (live with a
// running timer) when that changed since the last call, or always with force (activation).
// A timer that ran out while nobody served the auction is not open: its TimerEnded is the
// actor's first batch, so opening first would flap the reward binding (M3 review nit).
func (a *actor) signalOpen(force bool) {
	t := a.state.Timer
	open := a.state.Status == auction.StatusLive && t.State == auction.TimerRunning && t.EndsAt.After(a.e.opts.Now())
	if open == a.open && !force {
		return
	}
	a.open = open
	a.e.notify.open(a.streamerID, a.id, open)
}

// reload rebuilds the state from the database after a failed commit. If the commit that
// "failed" had in fact ended the auction (a lost acknowledgement), the end is announced and
// subscribers get the final state; the actor then stops as after any end (M1 review L14).
func (a *actor) reload() bool {
	a.e.m.reloads.Inc()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := a.load(ctx)
	if errors.Is(err, errEnded) {
		a.e.logger.Warn("engine: the auction ended in a commit reported as failed", "auction", a.id)
		// Announce before the final snapshot, as an ordinary end does: whoever sees the ended
		// state can rely on the end having been announced.
		a.pubEnded.Store(true)
		a.e.auctionChanged(a.streamerID, a.id, auction.StatusEnded)
		a.resyncSubscribers()
		a.signalOpen(false) // closed: the reward binding must not stay open after the end
		a.stop = stopEnded
		return false
	}
	if err != nil {
		a.e.logger.Error("engine: reload failed; stopping the actor", "auction", a.id, "err", err)
		return false
	}
	a.armTimer()
	// A commit reported as failed may have landed (a lost acknowledgement): tell the reward
	// binding the state as reloaded, not as last told.
	a.signalOpen(false)
	return true
}

func (a *actor) publish(frame []byte) {
	for sub := range a.subs {
		if sub.cancelled.Load() {
			delete(a.subs, sub)
			continue
		}
		sub.s.Enqueue(frame)
	}
}

// publishEvents sends a committed batch to every subscriber in their audience. lives are
// evs encoded for the full audience; the masked frame is built only when someone needs it.
func (a *actor) publishEvents(evs []dto.LiveEvent, lives []json.RawMessage) {
	full := eventsFrame(a.id, lives)
	var masked []byte
	for sub := range a.subs {
		if sub.cancelled.Load() {
			delete(a.subs, sub)
			continue
		}
		if sub.audience != audienceMasked {
			sub.s.Enqueue(full)
			continue
		}
		if masked == nil {
			ms := make([]json.RawMessage, len(evs))
			for i, ev := range evs {
				ms[i] = mustMarshal(dto.MaskAmounts(ev))
			}
			masked = eventsFrame(a.id, ms)
		}
		sub.s.Enqueue(masked)
	}
}

func mustMarshal(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err) // our own DTOs always marshal
	}
	return b
}

// resyncSubscribers sends every subscriber a snapshot with their own viewer; subscribers
// who may do the same share one encoded frame.
func (a *actor) resyncSubscribers() {
	full := a.view.state(&a.state)
	full.Team = a.lastTeam
	var masked *dto.AuctionState
	type viewerKey struct {
		kind  auction.ActorKind
		perms auction.Permission
	}
	frames := map[viewerKey][]byte{}
	var forbidden []byte
	for sub := range a.subs {
		if sub.cancelled.Load() {
			delete(a.subs, sub)
			continue
		}
		// Every subscriber is admitted (subscribe, onGrantsReloaded). Should that break, one
		// the grants do not admit is dropped, never sent a snapshot: a zero viewer is left
		// out of the frame, and the client reads an absent viewer as the streamer.
		who, ok := a.actorFor(sub.userID)
		if !ok || !canRead(who) {
			a.dropReader(sub, &forbidden)
			continue
		}
		sub.audience = audienceOf(who)
		k := viewerKey{who.Kind, who.Permissions}
		f, ok := frames[k]
		if !ok {
			st := full
			if sub.audience == audienceMasked {
				if masked == nil {
					m := dto.MaskState(full)
					masked = &m
				}
				st = *masked
			}
			st.Viewer = viewerOf(who)
			f = snapshotFrame(a.id, &st)
			frames[k] = f
		}
		sub.s.Enqueue(f)
	}
}

// stateFor is the state as who sees it: in their audience, with their viewer and the team.
func (a *actor) stateFor(who auction.Actor) dto.AuctionState {
	st := a.view.stateIn(&a.state, audienceOf(who))
	st.Viewer, st.Team = viewerOf(who), a.lastTeam
	return st
}

// subscribe sends the first frame (§6.2) and adds the subscriber; runs between batches. A
// streamer's resume (afterSeq within the tail) gets the missed events and, with Grants, the
// team; a moderator always gets a snapshot (their grant may have changed while away).
// A subscription cancelled before this runs (its Subscribe call timed out) is skipped.
// The caller was admitted from the engine's cache, which may be older than the actor's
// grants: they are checked again here, reloading first when they are stale (grantsStale). A
// failed reload refuses the subscription (errGrantsStale); a reader who may not read gets
// the forbidden frame, is counted in auc_forbidden_total{kind="read"} and is not added.
func (a *actor) subscribe(sub *subscription, afterSeq int64) error {
	if sub.cancelled.Load() {
		return nil
	}
	if a.grantsStale() && !a.reloadGrants() {
		return errGrantsStale
	}
	who, ok := a.actorFor(sub.userID)
	if !ok || !canRead(who) {
		if !sub.cancelled.Swap(true) {
			sub.s.Enqueue(errorFrame(a.id, realtime.ErrCodeForbidden, "not allowed"))
			sub.s.Ended(a.id) // before Subscribe returns: the socket does not keep it
			a.e.m.forbidden.WithLabelValues(forbiddenRead).Inc()
		}
		return nil
	}
	sub.audience = audienceOf(who)
	// Only the streamer resumes from the tail. A moderator's grant may have changed while they
	// were away (no access message reaches a closed socket): their client may hold bids in the
	// other audience and stale viewer permissions, so they always get a fresh snapshot.
	if afterSeq > 0 && who.Kind != auction.ActorModerator {
		if lives, ok := a.tail.liveFrom(afterSeq, a.state.Seq); ok {
			sub.s.Enqueue(eventsFrame(a.id, lives))
			// The subscriber may have missed a team message while away. Without Grants the
			// team never changes.
			if a.e.opts.Grants != nil {
				sub.s.Enqueue(teamFrame(a.id, a.lastTeam))
			}
			a.subs[sub] = struct{}{}
			return nil
		}
	}
	st := a.stateFor(who)
	sub.s.Enqueue(snapshotFrame(a.id, &st))
	a.subs[sub] = struct{}{}
	return nil
}

// errGrantsStale: the actor's grants could not be refreshed, so nobody is admitted.
var errGrantsStale = errors.New("engine: grants could not be reloaded")

// maybeSnapshot writes a snapshot in the background every SnapshotEvery events (§4.7).
func (a *actor) maybeSnapshot() {
	if a.state.Seq-a.lastSnapshotSeq.Load() < int64(a.e.opts.SnapshotEvery) || !a.snapshotting.CompareAndSwap(false, true) {
		return
	}
	a.pruneView()
	st := a.state.Clone()
	a.e.background.Go(func() {
		defer a.snapshotting.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := a.e.st.writeSnapshot(ctx, a.id, a.e.opts.InstanceID, a.epoch, st); err != nil {
			a.e.logger.Warn("engine: snapshot failed", "auction", a.id, "seq", st.Seq, "err", err)
			return
		}
		a.e.m.snapshots.Inc()
		a.lastSnapshotSeq.Store(st.Seq)
	})
}

// pruneView forgets the names and messages no bid of the state or of the tail refers to
// any more, so churn below the limits cannot grow the actor's memory without end (M1
// review M10). The tail's bids stay: undo may restore them (H3).
func (a *actor) pruneView() {
	ids, keys := viewKeys(&a.state, tailBids(a.tail.events()))
	keepID := make(map[string]bool, len(ids))
	for _, id := range ids {
		keepID[id] = true
	}
	keepKey := make(map[string]bool, len(keys))
	for _, k := range keys {
		keepKey[k] = true
	}
	for id := range a.view.names {
		if !keepID[id] {
			delete(a.view.names, id)
		}
	}
	for id := range a.view.staff {
		if !keepID[id] {
			delete(a.view.staff, id)
		}
	}
	for k := range a.view.texts {
		if !keepKey[k] {
			delete(a.view.texts, k)
		}
	}
}

func isReset(ops []dto.Op) bool { return len(ops) == 1 && ops[0].Op == dto.OpReset }

// limitsOf are the buckets env's sender draws from (created at their first command): their
// own, and for a moderator the ceiling too. Only for client commands, whose sender the batch
// has admitted.
func (a *actor) limitsOf(env *envelope) limits {
	b := a.users[env.userID]
	if b == nil {
		nb := newBuckets(&a.e.opts, 1)
		b = &nb
		a.users[env.userID] = b
	}
	l := limits{user: b}
	if env.actor.Kind == auction.ActorModerator {
		l.ceiling = &a.ceiling
	}
	return l
}

// allow applies the per-user limits that can be checked before deciding: table-wide
// commands, undo (review finding 4, QA BUG-02), wheel spins (m2-design §4) and rollbacks,
// each from the sender's own bucket and, for a moderator, the ceiling's (m4-design §6.5). When refused it
// returns how long until both have a token again. An undo while its bucket is empty is not
// refused here: needCredit says it may still go through on an undo credit, which
// allowDecision spends only if the undo is accepted (M1 review H6.2). The system's and the
// integration's commands are never limited.
func (a *actor) allow(env *envelope) (wait time.Duration, ok, needCredit bool) {
	if !env.metered() {
		return 0, true, false
	}
	e := a.e
	switch {
	case e.isHeavy(env.typ):
		wait, ok = a.limitsOf(env).take(heavyBucket)
		return wait, ok, false
	case e.isUndo(env.typ):
		_, ok = a.limitsOf(env).take(undoBucket)
		return 0, true, !ok
	case e.isSpin(env.typ):
		wait, ok = a.limitsOf(env).take(spinBucket)
		return wait, ok, false
	case isRollback(env.typ):
		wait, ok = a.limitsOf(env).take(rollbackBucket)
		return wait, ok, false
	case isRecheck(env.typ): // one bucket for everybody: it bounds what the auction spends
		now := time.Now()
		r := a.rechecks.ReserveN(now, 1)
		if wait = r.DelayFrom(now); wait > 0 {
			r.CancelAt(now)
			return wait, false, false
		}
	}
	return 0, true, false
}

// allowDecision applies the limits that need the decision: a command (other than the
// table-wide ones, which took a heavy token already, and rollbacks, whose own bucket is
// stricter) whose events encode to more than LargeEventBytes takes a heavy token too, so lot.delete and lot.merge of big lots, and
// undoing them, cannot write megabytes per second (M1 review H6.1). An undo may use one of
// its sender's undo credits instead (earned by their heavy commands, so whatever went
// through can be undone); an undo whose own bucket was empty always needs one. spent counts
// the credits used, per user; tookHeavy says a heavy token was taken here.
func (a *actor) allowDecision(env *envelope, size int, needCredit bool, spent map[*buckets]int) (wait time.Duration, ok, tookHeavy bool) {
	if !env.metered() {
		return 0, true, false
	}
	e := a.e
	l := a.limitsOf(env)
	if size > e.opts.LargeEventBytes && !e.isHeavy(env.typ) && !isRollback(env.typ) && !needCredit {
		w, ok := l.take(heavyBucket)
		if ok {
			return 0, true, true
		}
		if !e.isUndo(env.typ) {
			return w, false, false
		}
		needCredit = true
	}
	if !needCredit {
		return 0, true, false
	}
	// A credit needs no ceiling token: a moderator earned it with a heavy command that took
	// one already.
	if l.user.undoCredits > 0 {
		l.user.undoCredits--
		spent[l.user]++
		return 0, true, false
	}
	if size <= e.opts.LargeEventBytes {
		return l.wait(undoBucket), false, false
	}
	return min(l.wait(undoBucket), l.wait(heavyBucket)), false, false
}
