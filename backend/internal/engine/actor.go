package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
	"auc/backend/internal/settings"
)

// envelope is one command on its way through an actor's mailbox.
type envelope struct {
	userID             string
	clientCmdID        string
	expectSeq          int64
	actor              auction.Actor
	actorParticipantID string
	cmd                auction.Command
	names              map[string]string // participants resolved for this command
	reply              chan reply        // nil for system commands
	system             bool

	res reply // filled while the batch runs
	dup *envelope
}

type reply struct {
	res dto.CommandResult
	err error
}

type subscription struct {
	s         realtime.Subscriber
	cancelled atomic.Bool
}

type stopReason int

const (
	stopNone   stopReason = iota
	stopDrain             // snapshot, release, exit
	stopIdle              // same as drain
	stopEnded             // final snapshot and release happened in the commit
	stopFenced            // lost the lease: exit without writing
	stopBroken            // invariant violated or reload failed: exit without a snapshot
)

func (r stopReason) String() string {
	return [...]string{"none", "drain", "idle", "ended", "fenced", "broken"}[r]
}

// actor owns one live auction: its state, log tail, subscribers and timer (m1-design §4.4).
// Everything but the channels and atomics is touched only by its goroutine.
type actor struct {
	e          *Engine
	id         string
	streamerID string
	epoch      int64

	state auction.Auction
	view  *view
	diff  *differ
	tail  *tail
	idem  *idem
	rules auction.TimerRules
	subs  map[*subscription]struct{}

	mailbox chan *envelope
	ctl     chan func(*actor)
	stopc   chan stopReason
	done    chan struct{}
	timer   *time.Timer

	lastSnapshotSeq atomic.Int64
	snapshotting    atomic.Bool
	lastCommand     time.Time
	dirty           bool       // a commit failed: state may be ahead of the database
	stop            stopReason // set inside the goroutine to end the loop
}

func (a *actor) stopping() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

// requestStop asks the actor to stop after its current batch. Never blocks.
func (a *actor) requestStop(r stopReason) {
	select {
	case a.stopc <- r:
	default:
	}
}

// query runs f in the actor goroutine between batches and waits for it.
func (a *actor) query(ctx context.Context, f func(*actor)) error {
	done := make(chan struct{})
	select {
	case a.ctl <- func(a *actor) { f(a); close(done) }:
	case <-a.done:
		return ErrUnavailable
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
			return ErrUnavailable
		}
	case <-ctx.Done():
		return ctx.Err()
	}
}

// --- activation (m1-design §4.5) ------------------------------------------------------

func (e *Engine) activate(ctx context.Context, id string) (*actor, auctionRow, error) {
	row, err := e.st.auction(ctx, id)
	if err != nil {
		return nil, row, err
	}
	if row.Status == auction.StatusEnded {
		return nil, row, errEnded
	}
	epoch, err := e.st.acquireLease(ctx, id, e.opts.InstanceID, e.opts.OwnerAddr, e.opts.LeaseTTL)
	if err != nil {
		return nil, row, err
	}
	a := &actor{
		e: e, id: id, streamerID: row.StreamerID, epoch: epoch,
		subs:    map[*subscription]struct{}{},
		mailbox: make(chan *envelope, e.opts.Mailbox),
		ctl:     make(chan func(*actor), e.opts.Control),
		stopc:   make(chan stopReason, 1),
		done:    make(chan struct{}),
		timer:   time.NewTimer(time.Hour),
	}
	a.timer.Stop()
	if err := a.load(ctx); err != nil {
		a.releaseLease()
		return nil, row, err
	}
	sett, err := e.settings.Get(ctx, row.StreamerID)
	if err != nil {
		a.releaseLease()
		return nil, row, err
	}
	a.rules = settings.TimerRules(sett)
	a.lastCommand = time.Now()
	e.logger.Info("auction actor started", "auction", id, "epoch", epoch, "seq", a.state.Seq)
	return a, row, nil
}

// load reads the latest snapshot and the events after it, replays them, rebuilds the tail
// and the idempotency map, and loads names and messages.
func (a *actor) load(ctx context.Context) error {
	e := a.e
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
	v, err := e.newView(ctx, &probe)
	if err != nil {
		return err
	}
	// Pass 2: replay again with the differ, so resumes inside the replayed part are served
	// from the tail.
	state := base
	d := newDiffer(v, &state)
	t := newTail(e.opts.TailSize)
	m := newIdem(e.opts.IdemTTL, 4*e.opts.TailSize)
	cutoff := e.opts.Now().Add(-e.opts.IdemTTL)
	for _, se := range stored {
		var live json.RawMessage
		if se.Event.Seq > base.Seq {
			ops, err := d.apply(&state, se.Event)
			if err != nil {
				return a.loadFailed(fmt.Errorf("replay seq %d: %w", se.Event.Seq, err))
			}
			if live, err = json.Marshal(liveEvent(se.Event, ops)); err != nil {
				return err
			}
		}
		t.append(se.Event, live)
		if se.ClientCmdID != "" && se.Event.At.After(cutoff) {
			m.seed(se.Event.Actor.ID, se.ClientCmdID, se.Event.Seq, se.Event.At)
		}
	}
	if state.Status != auction.StatusLive {
		return errEnded
	}
	a.state, a.view, a.diff, a.tail, a.idem = state, v, d, t, m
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
	a.armTimer()
	idle := time.NewTicker(a.e.opts.IdleCheck)
	defer idle.Stop()
	for a.stop == stopNone {
		select {
		case env := <-a.mailbox:
			a.batch(env, false)
		case <-a.timer.C:
			a.batch(nil, true)
		case f := <-a.ctl:
			f(a)
		case <-idle.C:
			if a.idle() {
				a.stop = stopIdle
			}
		case r := <-a.stopc:
			a.stop = r
		}
	}
}

func (a *actor) idle() bool {
	return len(a.subs) == 0 && len(a.mailbox) == 0 && a.state.Timer.State != auction.TimerRunning &&
		time.Since(a.lastCommand) >= a.e.opts.IdleAfter
}

// exit runs in the actor goroutine when the loop ends.
func (a *actor) exit() {
	a.timer.Stop()
	switch a.stop {
	case stopDrain, stopIdle:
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
	case stopFenced:
		for sub := range a.subs {
			sub.s.Enqueue(errorFrame(a.id, realtime.ErrCodeUnavailable, "the auction moved; subscribe again"))
		}
	}
	a.e.forget(a)
	close(a.done)
	// Commands that queued behind the stop were never processed.
	for {
		select {
		case env := <-a.mailbox:
			a.answer(env, reply{err: ErrUnavailable})
		default:
			a.e.logger.Info("auction actor stopped", "auction", a.id, "reason", a.stop.String(), "seq", a.state.Seq)
			return
		}
	}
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

	fail := func(err error) {
		for _, env := range envs {
			a.answer(env, reply{err: err})
			e.m.command(err)
		}
		if a.state.Timer.State == auction.TimerRunning {
			a.timer.Reset(time.Second) // retry a pending expiry later, never in a tight loop
		}
	}
	if !e.leaseHealthy.Load() {
		fail(ErrUnavailable)
		return
	}
	if a.dirty && !a.reload() {
		fail(ErrUnavailable)
		return
	}
	for _, env := range envs {
		if !env.system {
			a.lastCommand = time.Now()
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
		texts    []auction.BidText
		saveLots []auction.SavedLot
		ended    bool
	)
	inBatch := map[idemKey]*envelope{}
	for _, env := range envs {
		if env.clientCmdID != "" {
			if hit, ok := a.idem.get(env.userID, env.clientCmdID, now); ok {
				env.res = reply{res: hit.result, err: hit.err}
				continue
			}
			k := idemKey{env.userID, env.clientCmdID}
			if orig, ok := inBatch[k]; ok {
				env.dup = orig
				continue
			}
			inBatch[k] = env
		}
		for id, nick := range env.names {
			if _, known := a.view.names[id]; !known {
				a.view.names[id] = nick
			}
		}
		if env.expectSeq != 0 && env.expectSeq != a.state.Seq {
			env.res = reply{err: &ConflictError{Seq: a.state.Seq}}
			continue
		}
		d, err := auction.DecideCommand(a.state, env.cmd, auction.DecideContext{
			Now: now, Actor: env.actor, Entitlements: e.opts.Entitlements, Rules: a.rules,
			ActorParticipantID: env.actorParticipantID, Log: log, NewID: e.opts.NewID,
		})
		if err != nil {
			if auction.CodeOf(err) == auction.CodeConflict {
				err = &ConflictError{Seq: a.state.Seq, Err: err}
			}
			env.res = reply{err: err}
			continue
		}
		for _, t := range d.Texts {
			a.view.texts[t.BidID] = t.Message
		}
		for _, ev := range d.Events {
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
				if a.stop == stopNone && !a.reload() {
					a.stop = stopBroken
				}
				return
			}
			live, err := json.Marshal(liveEvent(ev, ops))
			if err != nil {
				panic(err) // our own DTOs always marshal
			}
			stored = append(stored, storedEvent{Event: ev, ClientCmdID: env.clientCmdID})
			lives = append(lives, live)
			log = append(log, ev)
			ended = ended || auction.IsFinal(ev.Type)
		}
		env.res = reply{res: dto.CommandResult{Seq: a.state.Seq}}
		if len(d.Events) > 0 {
			env.res.res.FirstSeq = d.Events[0].Seq
		}
		texts = append(texts, d.Texts...)
		if d.Autosave != nil {
			saveLots = d.Autosave
		}
	}

	if len(stored) > 0 {
		cb := commitBatch{
			AuctionID: a.id, StreamerID: a.streamerID, Instance: e.opts.InstanceID, Epoch: a.epoch,
			Events: stored, Texts: texts,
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
		err := e.st.commit(ctx, cb)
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
			e.logger.Error("engine: commit failed; reloading", "auction", a.id, "err", err)
			a.dirty = true
			fail(ErrUnavailable)
			if !a.reload() {
				a.stop = stopBroken
				return
			}
			if a.state.Seq != startSeq {
				// The commit did land after all: clients missed it, so give them a snapshot.
				a.resyncSubscribers()
			}
			return
		}
		for i, se := range stored {
			a.tail.append(se.Event, lives[i])
		}
		a.publish(eventsFrame(a.id, lives))
	}

	for _, env := range envs {
		if env.dup != nil {
			env.res = env.dup.res
		} else if env.clientCmdID != "" {
			a.idem.put(env.userID, env.clientCmdID, idemEntry{result: env.res.res, err: env.res.err, at: now})
		}
		a.answer(env, env.res)
		if !env.system {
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

// reload rebuilds the state from the database after a failed commit.
func (a *actor) reload() bool {
	a.e.m.reloads.Inc()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.load(ctx); err != nil {
		a.e.logger.Error("engine: reload failed; stopping the actor", "auction", a.id, "err", err)
		return false
	}
	a.armTimer()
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

func (a *actor) resyncSubscribers() {
	st := a.view.state(&a.state)
	a.publish(snapshotFrame(a.id, &st))
}

// subscribe sends the first frame (§6.2) and adds the subscriber; runs between batches.
func (a *actor) subscribe(sub *subscription, afterSeq int64) {
	if afterSeq > 0 {
		if lives, ok := a.tail.liveFrom(afterSeq, a.state.Seq); ok {
			sub.s.Enqueue(eventsFrame(a.id, lives))
			a.subs[sub] = struct{}{}
			return
		}
	}
	st := a.view.state(&a.state)
	sub.s.Enqueue(snapshotFrame(a.id, &st))
	a.subs[sub] = struct{}{}
}

// maybeSnapshot writes a snapshot in the background every SnapshotEvery events (§4.7).
func (a *actor) maybeSnapshot() {
	if a.state.Seq-a.lastSnapshotSeq.Load() < int64(a.e.opts.SnapshotEvery) || !a.snapshotting.CompareAndSwap(false, true) {
		return
	}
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
