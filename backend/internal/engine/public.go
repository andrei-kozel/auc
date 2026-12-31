package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/httpapi/dto"
)

// engineNotifyChannel is the PostgreSQL LISTEN/NOTIFY channel used to propagate blocks,
// unblocks and erasures to remote instances owning a streamer's live actor (blue/green).
const engineNotifyChannel = "auc_engine"

// eraseNotifyBatch keeps NOTIFY payloads well under PostgreSQL's 8,000-byte limit.
const eraseNotifyBatch = 100

// The engine's M5 surface (m5-design §3.3, §7.5, §8.2): the public live snapshot (PR 14),
// erasure and blocking (PR 15).

// ErrBlocked: the auction's streamer is blocked by an admin (m5-design §7.5). Moderators
// get 403 blocked; the public live board 404 streamer_unavailable.
var ErrBlocked = errors.New("engine: streamer blocked")

// PublicRules are the inputs of a public live snapshot other than the auction itself.
type PublicRules struct {
	ShowTotals    bool // public_settings.show_live_totals && !display.hideAmounts
	ShowChances   bool // ShowTotals && display.showChances
	ShowNicknames bool // public_settings.show_nicknames
	Profanity     bool // public_settings.profanity_filter
	// Version changes whenever any input of the snapshot other than the auction changes:
	// public_settings.version × 2^20 + streamer_settings.version.
	Version int64
}

// PublicSnapshot is a built public live board (dto.PublicLive as JSON).
type PublicSnapshot struct {
	Body []byte // JSON of dto.PublicLive, not compressed (Cloudflare compresses)
	// ETag is `"{auctionId}-{seq}-{rulesVersion}-{hash}"` (hash: FNV-1a of Body), or "" while
	// the timer runs: then serverTimeMs is the time of the request, so no two bodies match.
	ETag string
	Seq  int64
}

// erasureGen returns the streamer's current erasure generation (for in-flight activation checks).
func (e *Engine) erasureGen(streamerID string) int64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.erasedGen[streamerID]
}

// ParticipantsErased tells the running actors of the streamer (on this instance and across
// instances via PostgreSQL NOTIFY) that these participants were erased (m5-design §8.2 step 3,
// called after each erasure transaction commits): each actor replaces their names with
// "Anonymous", forgets the messages the erasure deleted, invalidates privileged resume through
// the erasure seq, and sends its privileged subscribers a new snapshot. Actors activating in
// e.loading observe the bumped erasure generation and refresh before registering.
func (e *Engine) ParticipantsErased(ctx context.Context, streamerID string, participantIDs []string) {
	if len(participantIDs) == 0 {
		return
	}
	e.applyErased(ctx, streamerID, participantIDs)
	// Broadcast to any peer instance owning the streamer's actor (blue/green deploy).
	NotifyErased(ctx, e.st.pool, e.logger, streamerID, participantIDs)
}

// NotifyErased tells every instance with an engine about an erasure. ParticipantsErased calls
// it for the peers; a process without an engine (the worker role alone) calls it directly.
func NotifyErased(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger, streamerID string, participantIDs []string) {
	st := &store{pool: pool}
	for start := 0; start < len(participantIDs); start += eraseNotifyBatch {
		chunk := participantIDs[start:min(start+eraseNotifyBatch, len(participantIDs))]
		payload := "erase:" + streamerID + ":" + strings.Join(chunk, ",")
		if err := st.notifyEngine(ctx, payload); err != nil {
			logger.Warn("engine: notify erasure failed", "streamer", streamerID, "err", err)
		}
	}
}

// applyErased bumps the local erasure generation and applies participantIDs to running actors
// of streamerID on this instance.
func (e *Engine) applyErased(ctx context.Context, streamerID string, participantIDs []string) {
	if len(participantIDs) == 0 {
		return
	}
	e.mu.Lock()
	e.erasedGen[streamerID]++
	e.mu.Unlock()
	erased := make(map[string]bool, len(participantIDs))
	for _, id := range participantIDs {
		erased[strings.ToLower(id)] = true
	}
	for _, a := range e.liveActors() {
		if a.streamerID != streamerID {
			continue
		}
		if err := e.eraseIn(ctx, a, erased); err != nil && !errors.Is(err, errActorGone) {
			e.logger.Warn("engine: erased names not applied to a running auction", "auction", a.id, "err", err)
		}
	}
}

// eraseIn applies an erasure to one actor. The message keys the actor holds are checked
// against bid_texts outside its goroutine (the erasure deleted the participants' messages);
// then names and messages change in one step between batches.
func (e *Engine) eraseIn(ctx context.Context, a *actor, erased map[string]bool) error {
	var keys []string
	if err := a.query(ctx, func(a *actor) {
		for k := range a.view.texts {
			keys = append(keys, k)
		}
	}); err != nil {
		return err
	}
	kept, err := e.st.texts(ctx, keys)
	if err != nil {
		return err
	}
	return a.query(ctx, func(a *actor) {
		changed := false
		for id, nick := range a.view.names {
			if erased[id] && nick != dto.Anonymous {
				a.view.names[id] = dto.Anonymous
				changed = true
			}
		}
		for _, k := range keys {
			if _, ok := kept[k]; ok {
				continue
			}
			if _, held := a.view.texts[k]; held {
				delete(a.view.texts, k)
				changed = true
			}
		}
		a.erased(changed)
	})
}

// erased runs in the actor after an erasure: the public board is rebuilt on its next read
// (it reads erased_at), and when the view changed resume eligibility through state.Seq is
// invalidated (preserving the domain tail for undo) and subscribers get a new snapshot.
func (a *actor) erased(changed bool) {
	a.dropPublic()
	if changed {
		a.tail.invalidateLive(a.state.Seq)
		a.resyncSubscribers()
	}
}

// refreshViewAfterErasure reloads names and messages for an actor that was still activating
// when an erasure occurred, before it is registered in e.actors.
func (a *actor) refreshViewAfterErasure(ctx context.Context) error {
	v, err := a.e.newView(ctx, &a.state, tailBids(a.tail.events()))
	if err != nil {
		return err
	}
	a.view = v
	a.diff = newDiffer(v, &a.state)
	a.tail.invalidateLive(a.state.Seq)
	a.dropPublic()
	return nil
}

// Block stops the streamer's running actors after their snapshot, releases their leases
// (stopBlocked) and refuses later reads, commands and activations of the streamer's
// auctions with ErrBlocked (m5-design §7.5). It also fences any remote leases and notifies
// peer instances so warm actors running elsewhere stop immediately and refuse further use.
func (e *Engine) Block(ctx context.Context, streamerID string) error {
	e.mu.Lock()
	e.blocked[streamerID] = true
	e.mu.Unlock()
	var stopping []*actor
	for _, a := range e.liveActors() {
		if a.streamerID == streamerID {
			a.requestStop(stopBlocked)
			stopping = append(stopping, a)
		}
	}
	// Fence remote leases and broadcast block to peer instances (blue/green deployment).
	if err := e.st.fenceStreamerLeases(ctx, streamerID, e.opts.InstanceID); err != nil {
		e.logger.Warn("engine: fence remote leases on block", "streamer", streamerID, "err", err)
	}
	if err := e.st.notifyEngine(ctx, "block:"+streamerID); err != nil {
		e.logger.Warn("engine: notify block failed", "streamer", streamerID, "err", err)
	}
	for _, a := range stopping {
		select {
		case <-a.done:
		case <-ctx.Done():
			return fmt.Errorf("engine: block: %w", ctx.Err())
		}
	}
	return nil
}

// Unblock lifts Block on this instance and notifies peers (after the unblocking transaction
// cleared users.blocked_at); the live auction activates again on its next use.
func (e *Engine) Unblock(streamerID string) {
	e.mu.Lock()
	delete(e.blocked, streamerID)
	e.mu.Unlock()
	ctx, cancel := context.WithTimeout(e.quitCtx, 2*time.Second)
	defer cancel()
	if err := e.st.notifyEngine(ctx, "unblock:"+streamerID); err != nil && e.quitCtx.Err() == nil {
		e.logger.Warn("engine: notify unblock failed", "streamer", streamerID, "err", err)
	}
}

// isBlocked reports whether Block was called for the streamer on this instance.
func (e *Engine) isBlocked(streamerID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.blocked[streamerID]
}

// listenLoop subscribes to engineNotifyChannel on a standalone PostgreSQL connection (outside
// the pool) so blocks, unblocks and erasures reach whichever instance owns the live actor.
func (e *Engine) listenLoop(ctx context.Context) {
	lctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-e.quit:
			cancel()
		case <-lctx.Done():
		}
	}()
	for lctx.Err() == nil {
		if err := e.listenOnce(lctx); err != nil && lctx.Err() == nil {
			e.logger.Warn("engine: notify listener reconnecting", "err", err)
			select {
			case <-time.After(time.Second):
			case <-lctx.Done():
				return
			}
		}
	}
}

func (e *Engine) listenOnce(ctx context.Context) error {
	cfg := e.st.pool.Config().ConnConfig.Copy()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.Close(cctx)
	}()
	if _, err := conn.Exec(ctx, "LISTEN "+engineNotifyChannel); err != nil {
		return err
	}
	for {
		n, err := conn.WaitForNotification(ctx)
		if err != nil {
			return err
		}
		e.handleNotification(ctx, n.Payload)
	}
}

func (e *Engine) handleNotification(ctx context.Context, payload string) {
	kind, rest, ok := strings.Cut(payload, ":")
	if !ok {
		return
	}
	switch kind {
	case "block":
		streamerID := rest
		e.mu.Lock()
		e.blocked[streamerID] = true
		e.mu.Unlock()
		for _, a := range e.liveActors() {
			if a.streamerID == streamerID {
				a.requestStop(stopBlocked)
			}
		}
	case "unblock":
		e.mu.Lock()
		delete(e.blocked, rest)
		e.mu.Unlock()
	case "erase":
		streamerID, rawIDs, ok := strings.Cut(rest, ":")
		if !ok || rawIDs == "" {
			return
		}
		ids := strings.Split(rawIDs, ",")
		ectx, cancel := context.WithTimeout(ctx, 5*time.Second)
		e.applyErased(ectx, streamerID, ids)
		cancel()
	}
}
