package engine

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"auc/backend/internal/httpapi/dto"
)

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
	ETag string // `"{auctionId}-{seq}-{rulesVersion}"`
	Seq  int64
}

// PublicLive returns the public snapshot of a live auction, served from the actor's cache
// (rebuilt at most twice a second per auction). Not implemented until M5 PR 14: always
// ErrUnavailable.
func (e *Engine) PublicLive(ctx context.Context, auctionID string, r PublicRules) (PublicSnapshot, error) {
	return PublicSnapshot{}, ErrUnavailable
}

// ParticipantsErased tells the running actors of the streamer that these participants were
// erased (m5-design §8.2 step 3, called after each erasure transaction commits): each actor
// replaces their names with "Anonymous", forgets the messages the erasure deleted, and sends
// its privileged subscribers a new snapshot. Actors that are not running read the erased
// names when they activate. Failures are logged: the next activation is correct anyway.
func (e *Engine) ParticipantsErased(ctx context.Context, streamerID string, participantIDs []string) {
	if len(participantIDs) == 0 {
		return
	}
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

// erased runs in the actor after an erasure changed its view: subscribers get a new
// snapshot (their bids show "Anonymous" and no message).
func (a *actor) erased(changed bool) {
	if changed {
		a.resyncSubscribers()
	}
}

// Block stops the streamer's running actors after their snapshot, releases their leases
// (stopBlocked) and refuses later reads, commands and activations of the streamer's
// auctions with ErrBlocked (m5-design §7.5). It is called after the blocking transaction
// commits; get also reads users.blocked_at, so activations on other instances and after a
// restart are refused too. It waits until the actors stopped or ctx ends.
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
	for _, a := range stopping {
		select {
		case <-a.done:
		case <-ctx.Done():
			return fmt.Errorf("engine: block: %w", ctx.Err())
		}
	}
	return nil
}

// Unblock lifts Block on this instance (after the unblocking transaction cleared
// users.blocked_at); the live auction activates again on its next use.
func (e *Engine) Unblock(streamerID string) {
	e.mu.Lock()
	delete(e.blocked, streamerID)
	e.mu.Unlock()
}

// isBlocked reports whether Block was called for the streamer on this instance.
func (e *Engine) isBlocked(streamerID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.blocked[streamerID]
}
