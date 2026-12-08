package dto

import "time"

// Moderators, invites and the moderator's own list of streamers
// (docs/architecture/m4-design.md §2, §7.1, §7.2). Moderator, Invite and ModeratorList are
// the streamer's account audience; InvitePreview and Moderating are the invited or moderating
// user's. Permissions are wire names (commands.PermissionName) in bit order; presets are
// commands.Preset values.

// Grant statuses (Moderator.Status).
const (
	ModeratorPending = "pending" // imported Twitch moderator who has not logged in yet
	ModeratorActive  = "active"
)

// Grant sources (Moderator.Source).
const (
	ModeratorSourceInvite = "invite"
	ModeratorSourceTwitch = "twitch"
)

// ModeratorBlockedLimit is Moderator.Blocked while a pending grant cannot activate because
// the streamer's moderator limit is reached.
const ModeratorBlockedLimit = "limit"

// Moderator is one grant in the streamer's list (GET /api/v1/moderators).
type Moderator struct {
	ID          string     `json:"id"`               // grant id
	UserID      string     `json:"userId,omitempty"` // empty while pending
	Name        string     `json:"name"`             // the login's display name, or the pending Twitch name
	Status      string     `json:"status"`           // pending | active
	Source      string     `json:"source"`           // invite | twitch
	Preset      string     `json:"preset"`           // helper | moderator | cohost | custom
	Permissions []string   `json:"permissions"`      // wire names
	Version     int        `json:"version"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"` // pending: forgotten after this
	Blocked     string     `json:"blocked,omitempty"`   // "limit" while a pending row cannot activate
}

// Invite states (Invite.State).
const (
	InviteOpen    = "open"
	InviteUsed    = "used"
	InviteRevoked = "revoked"
	InviteExpired = "expired"
)

// Invite is one invite link as the streamer sees it. The token is never in it: it is shown
// once, in InviteCreated.URL.
type Invite struct {
	ID          string    `json:"id"`
	Preset      string    `json:"preset"`
	Permissions []string  `json:"permissions"`
	CreatedAt   time.Time `json:"createdAt"`
	ExpiresAt   time.Time `json:"expiresAt"`
	State       string    `json:"state"`            // open | used | revoked | expired
	UsedBy      string    `json:"usedBy,omitempty"` // user id of the moderator who accepted it
}

// ModeratorList is GET /api/v1/moderators.
type ModeratorList struct {
	Items   []Moderator `json:"items"`
	Invites []Invite    `json:"invites"`
	Limit   int         `json:"limit"` // active moderators allowed; 0 = unlimited
}

// ModeratorUpdate is PUT /api/v1/moderators/{id}. A stale Version is a 409 conflict with the
// current version in ErrorBody.Seq.
type ModeratorUpdate struct {
	Version     int      `json:"version"`
	Preset      string   `json:"preset"`
	Permissions []string `json:"permissions"`
}

// InviteCreate is POST /api/v1/moderators/invites.
type InviteCreate struct {
	Preset      string   `json:"preset"`
	Permissions []string `json:"permissions"`
}

// InviteCreated answers POST /api/v1/moderators/invites. URL carries the token in its
// fragment ({PUBLIC_BASE_URL}/invite#t=<token>) and is never retrievable again.
type InviteCreated struct {
	Invite Invite `json:"invite"`
	URL    string `json:"url"`
}

// InviteToken is the body of POST /api/v1/invites/preview and /accept: the 43-character
// base64url token from the invite URL's fragment.
type InviteToken struct {
	Token string `json:"token"`
}

// InvitePreview answers POST /api/v1/invites/preview: what accepting the invite grants.
type InvitePreview struct {
	StreamerHandle string    `json:"streamerHandle"`
	StreamerName   string    `json:"streamerName"`
	Preset         string    `json:"preset"`
	Permissions    []string  `json:"permissions"`
	ExpiresAt      time.Time `json:"expiresAt"`
}

// Moderating is one streamer the user moderates (GET /api/v1/moderating, and the answer of
// POST /api/v1/invites/accept).
type Moderating struct {
	StreamerID     string          `json:"streamerId"`
	StreamerHandle string          `json:"streamerHandle"`
	StreamerName   string          `json:"streamerName"`
	Preset         string          `json:"preset"`
	Permissions    []string        `json:"permissions"`
	LiveAuction    *AuctionSummary `json:"liveAuction" tstype:"AuctionSummary | null,required"`
	Display        DisplayView     `json:"display"`
}

// DisplayView is the part of the streamer's display settings that applies on moderators'
// screens too (PD-15).
type DisplayView struct {
	HideAmounts bool `json:"hideAmounts"`
	ShowChances bool `json:"showChances"`
	Pinning     bool `json:"pinning"`
}

// ModeratingList is GET /api/v1/moderating.
type ModeratingList struct {
	Items []Moderating `json:"items"`
}

// Roles of a user on an auction (Viewer.Role, TeamMember.Role).
const (
	RoleStreamer  = "streamer"
	RoleModerator = "moderator"
)

// Viewer is what the user who receives an AuctionState may do on it.
type Viewer struct {
	Role        string   `json:"role"`        // streamer | moderator
	Permissions []string `json:"permissions"` // wire names
}

// TeamMember is the streamer or an active moderator of an auction's streamer.
type TeamMember struct {
	UserID string `json:"userId"`
	Name   string `json:"name"`
	Role   string `json:"role"` // streamer | moderator
}
