package realtime

import "auc/backend/internal/httpapi/dto"

// Message types and close codes of the privileged WebSocket protocol (ADR-0005, revised;
// docs/architecture/m1-design.md §6). Commands go over REST; the socket is server → client
// plus subscribe/unsubscribe. TypeScript copies are generated into the frontend by tygo.

// Client → server message types.
const (
	MsgSubscribe   = "subscribe"
	MsgUnsubscribe = "unsubscribe"
	// MsgPing asks for a pong: an app-level liveness probe the page can see (the server's
	// heartbeat is a protocol ping it cannot). Counts against the message rate.
	MsgPing = "ping"
)

// Server → client message types.
const (
	MsgHello    = "hello"
	MsgPong     = "pong"     // the answer to a ping
	MsgSnapshot = "snapshot" // the full state at seq; follows a subscribe without a usable afterSeq
	MsgEvents   = "events"   // the events of one commit batch, consecutive seqs
	MsgError    = "error"
	MsgSettings = "settings" // the user's settings changed: refetch them
	MsgAuction  = "auction"  // one of the user's auctions was created or ended: auctionId, status
	// MsgWheel: the user's own wheel list changed (version > local → refetch it) and/or a new
	// own spin was drawn (spin.id ≠ local → play it). Sent to all the user's sockets.
	MsgWheel = "wheel"
	// MsgIntegrations: an integration's status, listening or counts changed (version = the
	// connection's version): refetch GET /api/v1/integrations (and the rewards on /settings).
	MsgIntegrations = "integrations"
	// MsgRedemptions: unsettled redemptions or their statuses changed: refetch open lists and
	// previews (docs/architecture/m3-design.md §7.3).
	MsgRedemptions = "redemptions"
	// MsgAccess: the user's grant from streamerId changed (docs/architecture/m4-design.md
	// §6.2, §7.3): role "moderator" with permissions and preset, or "none" when it ended.
	// The client updates its controls or leaves the streamer's auction.
	MsgAccess = "access"
	// MsgTeam: the team of the auction's streamer changed (auctionId, team); sent to the
	// auction's subscribers.
	MsgTeam = "team"
	// MsgModerators: the streamer's own moderators list (GET /api/v1/moderators: grants and
	// invites) changed (streamerId = the streamer): refetch it. Sent to the streamer's sockets
	// only, so an open Settings page follows an accepted invite, a moderator leaving, an
	// activated import or another tab's change (m4-design §7.3).
	MsgModerators = "moderators"
)

// Roles in an `access` message.
const (
	AccessRoleModerator = "moderator"
	AccessRoleNone      = "none"
)

// Error codes in `error` messages.
const (
	ErrCodeBadRequest      = "bad_request"
	ErrCodeAuctionNotFound = "auction_not_found"
	// ErrCodeForbidden: the subscribe was refused, or (M4) the subscription to auctionId
	// ended because access was revoked: leave the auction without resubscribing
	// (m4-design §6.2).
	ErrCodeForbidden   = "forbidden"
	ErrCodeUnavailable = "unavailable"
	ErrCodeBusy        = "busy"
	ErrCodeRateLimited = "rate_limited"
)

// Close codes. 1012 is the standard "Service Restart"; 4xxx are application codes.
const (
	CloseServiceRestart = 1012 // deploy or shutdown: reconnect after ReconnectInMs, resume by seq
	CloseResync         = 4008 // client too slow: reconnect and resubscribe with afterSeq
	CloseUnauthorized   = 4401 // session ended: log in again
	CloseForbidden      = 4403 // permission revoked: leave the auction
	ClosePolicy         = 1008 // protocol abuse (rate, size, malformed messages)
)

// ClientMessage is any message the client sends.
type ClientMessage struct {
	Type      string `json:"type"`
	AuctionID string `json:"auctionId,omitempty"`
	// AfterSeq resumes a subscription: the server replays the events after it when it still
	// holds them, otherwise it sends a snapshot. 0 = no baseline (always a snapshot).
	AfterSeq int64 `json:"afterSeq,omitempty"`
}

// ServerMessage is any message the server sends.
type ServerMessage struct {
	Type string `json:"type"`
	// hello
	ServerTime  int64 `json:"serverTime,omitempty"`  // Unix ms; the client derives its clock offset
	HeartbeatMs int64 `json:"heartbeatMs,omitempty"` // server ping interval
	// snapshot, events, error
	AuctionID string `json:"auctionId,omitempty"`
	// snapshot
	Seq   int64             `json:"seq,omitempty"`
	State *dto.AuctionState `json:"state,omitempty"`
	// events: apply each in order; seq ≤ last seen → skip, a gap → resubscribe without afterSeq
	Events []dto.LiveEvent `json:"events,omitempty"`
	// settings; wheel (the own list's version); integrations (the connection's version)
	Version int `json:"version,omitempty"`
	// wheel: a new own spin
	Spin *dto.Spin `json:"spin,omitempty"`
	// Game goes with a wheel message: the own list's game after Spin, or after it was given up;
	// absent when the list has none.
	Game *dto.WheelGame `json:"game,omitempty"`
	// auction (with auctionId): "live" when created, "ended" when it ended
	Status string `json:"status,omitempty"`
	// auction, settings (since M4 also sent to moderators), access, moderators: whose
	// auction, settings, grant or moderators list it is
	StreamerID string `json:"streamerId,omitempty"`
	// access: "moderator" (with permissions and preset) or "none"
	Role        string   `json:"role,omitempty"`
	Permissions []string `json:"permissions,omitempty"` // wire names
	Preset      string   `json:"preset,omitempty"`
	// team (with auctionId): the streamer and the active moderators
	Team []dto.TeamMember `json:"team,omitempty"`
	// error
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
}

// CloseReason is the JSON reason sent with CloseServiceRestart.
type CloseReason struct {
	ReconnectInMs int64 `json:"reconnectInMs"`
}
