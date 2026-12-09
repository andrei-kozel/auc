package dto

import (
	"encoding/json"
	"time"
)

// Admin area (docs/architecture/m5-design.md §7.3, §8.3): /admin/api on the admin host only,
// admin audience. Owned by engineer D; landed with the M5 interfaces (PR 1). Personal data is
// truncated by default: report messages come back only on an audited reveal.

// Plan override kinds and plans (PlanOverrideCreate).
const (
	OverrideGrant = "grant"
	OverrideTrial = "trial"
	PlanFree      = "free"
	PlanPro       = "pro"
)

// Report resolutions (ReportResolve.Action).
const (
	ResolveDismiss       = "dismiss"
	ResolveHideLotName   = "hide_lot_name"
	ResolveHideNickname  = "hide_nickname"
	ResolveBlockStreamer = "block_streamer"
)

// AdminMe answers GET /admin/api/me.
type AdminMe struct {
	UserID      string `json:"userId"`
	Name        string `json:"name"`
	SessionAgeS int64  `json:"sessionAgeS"` // destructive actions need ≤ 600 (re-login)
}

// AdminPlan is a user's current entitlements.
type AdminPlan struct {
	Plan   string     `json:"plan"`   // free | pro
	Source string     `json:"source"` // default | grant | trial
	Until  *time.Time `json:"until,omitempty"`
}

// AdminUserRow is one result of the user lookup.
type AdminUserRow struct {
	ID          string     `json:"id"`
	Handle      string     `json:"handle,omitempty"`
	DisplayName string     `json:"displayName"`
	TwitchID    string     `json:"twitchId,omitempty"`
	Role        string     `json:"role"` // user | admin
	CreatedAt   time.Time  `json:"createdAt"`
	BlockedAt   *time.Time `json:"blockedAt,omitempty"`
	Plan        AdminPlan  `json:"plan"`
}

// AdminUserList answers GET /admin/api/users?q= (≤ 20).
type AdminUserList struct {
	Items []AdminUserRow `json:"items"`
}

// AdminLogin is one external login of a user.
type AdminLogin struct {
	Provider       string    `json:"provider"`
	ProviderUserID string    `json:"providerUserId"`
	DisplayName    string    `json:"displayName"`
	LinkedAt       time.Time `json:"linkedAt"`
	LastLoginAt    time.Time `json:"lastLoginAt"`
}

// AdminSessionCounts counts a user's live sessions per kind.
type AdminSessionCounts struct {
	App   int `json:"app"`
	Admin int `json:"admin"`
}

// AdminUserRef names another account (moderator relations).
type AdminUserRef struct {
	ID          string `json:"id"`
	Handle      string `json:"handle,omitempty"`
	DisplayName string `json:"displayName"`
}

// AdminIntegration is the state of one integration connection.
type AdminIntegration struct {
	Provider string `json:"provider"`
	Status   string `json:"status"`
}

// AdminReportCounts counts the reports about a streamer.
type AdminReportCounts struct {
	Open  int `json:"open"`
	Total int `json:"total"`
}

// PlanOverride is an admin grant or trial (plan_overrides).
type PlanOverride struct {
	ID        string     `json:"id"`
	UserID    string     `json:"userId"`
	Kind      string     `json:"kind"` // grant | trial
	Plan      string     `json:"plan"` // free | pro
	StartsAt  time.Time  `json:"startsAt"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Reason    string     `json:"reason"`
	CreatedBy string     `json:"createdBy,omitempty"`
	CreatedAt time.Time  `json:"createdAt"`
	RevokedAt *time.Time `json:"revokedAt,omitempty"`
	RevokedBy string     `json:"revokedBy,omitempty"`
}

// AdminUser answers GET /admin/api/users/{id} (audited as user.view).
type AdminUser struct {
	AdminUserRow  `tstype:",extends"`
	BlockedReason string             `json:"blockedReason,omitempty"`
	Logins        []AdminLogin       `json:"logins"`
	Sessions      AdminSessionCounts `json:"sessions"`
	LiveAuctionID string             `json:"liveAuctionId,omitempty"`
	EndedAuctions int                `json:"endedAuctions"`
	ModeratorOf   []AdminUserRef     `json:"moderatorOf"`
	Moderators    []AdminUserRef     `json:"moderators"`
	Integrations  []AdminIntegration `json:"integrations"`
	Overrides     []PlanOverride     `json:"overrides"`
	Reports       AdminReportCounts  `json:"reports"`
}

// PlanOverrideCreate is the body of POST /admin/api/users/{id}/plan.
type PlanOverrideCreate struct {
	Kind      string     `json:"kind"` // grant | trial
	Plan      string     `json:"plan"` // pro | free
	ExpiresAt *time.Time `json:"expiresAt,omitempty"`
	Reason    string     `json:"reason"` // 1–500 runes
}

// AdminReason is the body of the admin actions that only take a reason: revoke an override,
// block, unblock, reject a privacy request.
type AdminReason struct {
	Reason string `json:"reason"`
}

// AdminReportGroup is the open (or closed) reports about one target, grouped by streamer,
// target kind, auction, lot number and lower-cased target text.
type AdminReportGroup struct {
	Key        string         `json:"key"`
	Handle     string         `json:"handle,omitempty"`
	TargetKind string         `json:"targetKind"`
	AuctionID  string         `json:"auctionId,omitempty"`
	LotNumber  *int           `json:"lotNumber,omitempty"`
	TargetText string         `json:"targetText,omitempty"`
	Count      int            `json:"count"`
	Categories map[string]int `json:"categories"` // category → count
	FirstAt    time.Time      `json:"firstAt"`
	LastAt     time.Time      `json:"lastAt"`
	ReportIDs  []string       `json:"reportIds"`
}

// AdminReportGroups answers GET /admin/api/reports?status=open|closed&cursor=.
type AdminReportGroups struct {
	Groups     []AdminReportGroup `json:"groups"`
	NextCursor string             `json:"nextCursor,omitempty"`
}

// AdminReport answers GET /admin/api/reports/{id}. Message is set only with ?reveal=1
// (audited as report.reveal); HasMessage says whether there is one to reveal.
type AdminReport struct {
	ID         string     `json:"id"`
	Handle     string     `json:"handle,omitempty"`
	TargetKind string     `json:"targetKind"`
	AuctionID  string     `json:"auctionId,omitempty"`
	LotNumber  *int       `json:"lotNumber,omitempty"`
	TargetText string     `json:"targetText,omitempty"`
	Category   string     `json:"category"`
	HasMessage bool       `json:"hasMessage"`
	Message    string     `json:"message,omitempty"`
	Locale     string     `json:"locale"`
	Status     string     `json:"status"` // open | actioned | dismissed
	Resolution string     `json:"resolution,omitempty"`
	ResolvedBy string     `json:"resolvedBy,omitempty"`
	ResolvedAt *time.Time `json:"resolvedAt,omitempty"`
	CreatedAt  time.Time  `json:"createdAt"`
}

// ReportResolve is the body of POST /admin/api/reports/resolve. ParticipantID is required
// for hide_nickname (chosen from the participant lookup).
type ReportResolve struct {
	IDs           []string `json:"ids"`
	Action        string   `json:"action"` // dismiss | hide_lot_name | hide_nickname | block_streamer
	ParticipantID string   `json:"participantId,omitempty"`
	Reason        string   `json:"reason"`
}

// AdminParticipant is a participant candidate (participant lookup, privacy candidates).
type AdminParticipant struct {
	ParticipantID string     `json:"participantId"`
	Handle        string     `json:"handle"` // the streamer's
	Source        string     `json:"source"`
	Nickname      string     `json:"nickname"`
	Erased        bool       `json:"erased"`
	IdentityMatch bool       `json:"identityMatch,omitempty"` // matched by verified Twitch identity, not only nickname
	Bids          int        `json:"bids"`
	FirstAt       *time.Time `json:"firstAt,omitempty"`
	LastAt        *time.Time `json:"lastAt,omitempty"`
}

// AdminParticipants answers GET /admin/api/participants?handle=&nickname= or ?twitchId=.
type AdminParticipants struct {
	Items []AdminParticipant `json:"items"`
}

// AdminPrivacyRequest is a privacy request as the admin sees it. Personal fields are empty
// after the 30-day redaction (RedactedAt set). Candidates are filled on the detail only.
type AdminPrivacyRequest struct {
	ID              string             `json:"id"`
	Kind            string             `json:"kind"`   // erasure | access
	Status          string             `json:"status"` // open | running | done | rejected | failed
	Handles         []string           `json:"handles"`
	Nicknames       []string           `json:"nicknames"`
	Details         string             `json:"details,omitempty"`
	TwitchUserID    string             `json:"twitchUserId,omitempty"` // proven by login (PD5-15)
	RequesterUserID string             `json:"requesterUserId,omitempty"`
	Scope           []string           `json:"scope,omitempty"` // participant ids chosen at execute
	DecidedBy       string             `json:"decidedBy,omitempty"`
	DecisionReason  string             `json:"decisionReason,omitempty"`
	CreatedAt       time.Time          `json:"createdAt"`
	ClosedAt        *time.Time         `json:"closedAt,omitempty"`
	RedactedAt      *time.Time         `json:"redactedAt,omitempty"`
	Candidates      []AdminParticipant `json:"candidates,omitempty"`
}

// AdminPrivacyRequests answers GET /admin/api/privacy-requests?status=.
type AdminPrivacyRequests struct {
	Items      []AdminPrivacyRequest `json:"items"`
	NextCursor string                `json:"nextCursor,omitempty"`
}

// PrivacyExecute is the body of POST /admin/api/privacy-requests/{id}/execute (202).
type PrivacyExecute struct {
	ParticipantIDs []string `json:"participantIds"` // ≤ 200
	Reason         string   `json:"reason"`
}

// AuditRow is one admin_audit row. Summary is a before/after summary; never messages or
// nicknames.
type AuditRow struct {
	ID         int64           `json:"id"`
	AdminID    string          `json:"adminId,omitempty"` // empty for CLI actions
	Action     string          `json:"action"`
	TargetKind string          `json:"targetKind"`
	TargetID   string          `json:"targetId"`
	Reason     string          `json:"reason"`
	Summary    json.RawMessage `json:"summary"`
	At         time.Time       `json:"at"`
}

// AuditList answers GET /admin/api/audit?admin=&targetKind=&targetId=&cursor= (≤ 100).
type AuditList struct {
	Items      []AuditRow `json:"items"`
	NextCursor string     `json:"nextCursor,omitempty"`
}

// AccessExport is the file GET /admin/api/privacy-requests/{id}/export answers for an access
// request (§8.3); the admin hands it over out of band.
type AccessExport struct {
	GeneratedAt  time.Time                 `json:"generatedAt"`
	Participants []AccessExportParticipant `json:"participants"`
}

// AccessExportParticipant is one identity of the requester at one streamer.
type AccessExportParticipant struct {
	Handle   string            `json:"handle"`
	Source   string            `json:"source"`
	Nickname string            `json:"nickname"`
	Bids     []AccessExportBid `json:"bids"`
}

// AccessExportBid is one bid record. EndedAt is null for the live auction; Message is null
// when no text is kept.
type AccessExportBid struct {
	AuctionID   string     `json:"auctionId"`
	AuctionName string     `json:"auctionName"`
	EndedAt     *time.Time `json:"endedAt" tstype:"string | null,required"`
	LotName     string     `json:"lotName"`
	Amount      int64      `json:"amount"`
	CreatedAt   time.Time  `json:"createdAt"`
	Message     *string    `json:"message" tstype:"string | null,required"`
}
