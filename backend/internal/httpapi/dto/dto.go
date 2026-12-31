// Package dto defines every JSON shape the API sends or accepts. Domain types are never
// serialised to clients directly: a field that leaks here is a privacy bug (ADR-0011,
// ADR-0013). TypeScript types for the frontend are generated from this package with tygo
// (`make gen`), so the two cannot drift.
//
// Three audiences, chosen in one place:
//   - Public: anonymous viewers of /@handle pages. Never per-person amounts, messages or
//     source ids; nicknames only if the streamer opted in.
//   - Privileged: the streamer and moderators. Amounts only with the View amounts permission.
//   - Account: the logged-in user's own data.
package dto

// ErrorBody is the body of every non-2xx JSON response.
type ErrorBody struct {
	// Code is stable and machine-readable; the client translates it.
	Code    string `json:"code"`
	Message string `json:"message"`
	// Seq is the current auction seq (conflict), the current settings or grant version
	// (settings and moderator conflicts), or the event to act on next (rolled_back: the
	// RolledBack to undo instead; too_many_dependents: the earliest target).
	Seq *int64 `json:"seq,omitempty"`
	// Seqs lists the later events an undo must include (dependents).
	Seqs []int64 `json:"seqs,omitempty"`
	// AuctionID is the streamer's live auction (live_auction_exists).
	AuctionID string `json:"auctionId,omitempty"`
	// Limit names the limit that was reached: bids, lots, saves, moderators or invites (limit).
	Limit string `json:"limit,omitempty"`
	// Count is the number of pending bids that block ending the auction or spinning the
	// wheel (queue_not_empty), of paid redemptions a removal affects (paid_choice_required),
	// or of unsettled redemptions that block a disconnect (unsettled_redemptions).
	Count *int `json:"count,omitempty"`
	// Ended, Live and InProgress split an unsettled_redemptions Count (they add up to it):
	// bids of ended auctions waiting to be settled (the redemptions page), paid bids in the
	// live auction, and the rest (a refund or accept being applied, a redemption not yet
	// delivered or dropped and being refunded).
	Ended      *int `json:"ended,omitempty"`
	Live       *int `json:"live,omitempty"`
	InProgress *int `json:"inProgress,omitempty"`
}

// Error codes shared by REST and WebSocket.
const (
	CodeBadRequest     = "bad_request"
	CodeUnauthorized   = "unauthorized"
	CodeForbidden      = "forbidden"
	CodeNotFound       = "not_found"
	CodeConflict       = "conflict"
	CodeRateLimited    = "rate_limited"
	CodeUnavailable    = "unavailable"
	CodeInternal       = "internal"
	CodeHandleTaken    = "handle_taken"
	CodeHandleInvalid  = "handle_invalid"
	CodeHandleReserved = "handle_reserved"
	CodeHasHandle      = "has_handle"

	// Auctions and commands (docs/architecture/m1-design.md §4.9).
	CodeInvalid           = "invalid"             // 400: the command or body breaks a rule
	CodeUnknownCommand    = "unknown_command"     // 400
	CodeAuctionNotFound   = "auction_not_found"   // 404
	CodeLimit             = "limit"               // 409, with Limit
	CodeEnded             = "ended"               // 409: the auction has ended
	CodeNotInvertible     = "not_invertible"      // 409
	CodeDependents        = "dependents"          // 409, with Seqs
	CodeLiveAuctionExists = "live_auction_exists" // 409, with AuctionID
	CodeHandleRequired    = "handle_required"     // 403: pick a handle before creating an auction
	CodeBusy              = "busy"                // 503 + Retry-After: retry with the same clientCmdId
	CodeQueueNotEmpty     = "queue_not_empty"     // 409, with Count: place or delete pending bids before ending or spinning

	// Wheel (docs/architecture/m2-design.md §2.1, §11).
	CodeWheelEmpty     = "wheel_empty"      // 409: no slot with weight > 0
	CodeSpinInProgress = "spin_in_progress" // 409: the previous spin has not stopped yet
	CodeGameRunning    = "game_running"     // 409: wheel.start, wheel.confirm or wheel.exclude while a wheel game is not over
	CodeSealRequired   = "seal_required"    // 409: a verifiable spin before wheel.seal; send it and try again
	CodeSpinStale      = "spin_stale"       // 409: wheel.confirm of a spin that is not the latest, or the lots changed since
	CodeTimerRunning   = "timer_running"    // 409: wheel.spin while the auction timer runs

	// Saves (§8.2).
	CodeSaveNameTaken = "save_name_taken" // 409
	CodeSaveReadonly  = "save_readonly"   // 403: autosave and safety slots

	// Integrations and redemptions (docs/architecture/m3-design.md §7.2).
	CodeNotConnected         = "not_connected"         // 409: no Twitch connection
	CodeUnsettledRedemptions = "unsettled_redemptions" // 409, with Count, Ended, Live, InProgress: disconnect without force
	CodeNotEnded             = "not_ended"             // 409: settling redemptions of a live auction
	CodePaidChoiceRequired   = "paid_choice_required"  // 409, with Count: say refund or accept for the paid bids

	// Moderators, undo and rollback (docs/architecture/m4-design.md §7.1).
	CodeInviteInvalid     = "invite_invalid"      // 404: unknown, used, revoked or expired invite (one answer for all)
	CodeInviteUsed        = "invite_used"         // 409: revoking an invite that was accepted
	CodeOwnInvite         = "own_invite"          // 409: accepting one's own invite (it stays usable)
	CodeAlreadyModerator  = "already_moderator"   // 409: accepting an invite of a streamer one already moderates (PD-19)
	CodeRolledBack        = "rolled_back"         // 409, with Seq: undo of an event a rollback reverted; undo that RolledBack instead
	CodeTooManyDependents = "too_many_dependents" // 409, with Seq: the undo would take too many events; roll back to before Seq instead

	// Public pages, dashboard, reports, privacy requests and admin (docs/architecture/m5-design.md).
	CodePrivate             = "private"              // 404: the streamer made the public page private (the profile answers 200 private: true)
	CodeNicknamesHidden     = "nicknames_hidden"     // 404: a nickname filter while the streamer hides nicknames
	CodeStreamerUnavailable = "streamer_unavailable" // 404: the streamer is blocked (public pages and the live board)
	CodePlanRequired        = "plan_required"        // 403: the dashboard needs Pro (entitlements, m5-design §5.4)
	CodeTurnstileFailed     = "turnstile_failed"     // 400: the Turnstile token of a report or privacy request did not verify
	CodeReauthRequired      = "reauth_required"      // 401: admin action that needs a login within the last 10 minutes
	CodeBlocked             = "blocked"              // 403: the streamer is blocked (moderators acting on their auction)

	// CodeNotImplemented answers routes registered ahead of their handlers (M4 stubs).
	CodeNotImplemented = "not_implemented" // 501
)

// Limit names in ErrorBody.Limit.
const (
	LimitBids  = "bids"
	LimitLots  = "lots"
	LimitSaves = "saves"
	// LimitModerators: the plan's active moderators (accepting an invite); LimitInvites: open
	// invites per streamer (creating one). m4-design §2.2.
	LimitModerators = "moderators"
	LimitInvites    = "invites"
)

// Health is returned by /healthz and /readyz.
type Health struct {
	Status   string `json:"status"` // ok, ready, draining, unavailable
	Version  string `json:"version"`
	Instance string `json:"instance,omitempty"`
}
