package engine

import (
	"context"
	"errors"
)

// The engine's M5 surface (m5-design §3.3, §7.5, §8.2). This file holds the signatures only
// (M5 PR 2), so the platform and admin code can be written against them; the actor work
// lands in PR 14 (PublicLive) and PR 15 (ParticipantsErased, Block, Unblock), after M4 PR 11.
// Until then PublicLive answers ErrUnavailable and the others do nothing.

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
// erased: they replace the names in memory, re-snapshot their privileged subscribers and
// drop their public snapshot cache. Called after the erasure transaction commits. A no-op
// until M5 PR 15.
func (e *Engine) ParticipantsErased(ctx context.Context, streamerID string, participantIDs []string) {
}

// Block stops the streamer's actors after their snapshot, releases their leases and makes
// later reads and commands of the streamer's auctions fail with ErrBlocked. Called after the
// blocking transaction commits. A no-op until M5 PR 15.
func (e *Engine) Block(ctx context.Context, streamerID string) error {
	return nil
}

// Unblock lifts Block for the streamer; the live auction activates again on its next use.
// A no-op until M5 PR 15.
func (e *Engine) Unblock(streamerID string) {
}
