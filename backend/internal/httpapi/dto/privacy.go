package dto

import "time"

// Reports and privacy requests (docs/architecture/m5-design.md §6.1, §8.1): POSTs under
// /api/v1 with the session optional, each carrying a Turnstile token. Nothing about the
// sender (IP, identity) is stored, except the Twitch identity a privacy request asks to prove.

// Report targets (ReportCreate.TargetKind).
const (
	ReportTargetPage     = "page"
	ReportTargetLive     = "live"
	ReportTargetAuction  = "auction"
	ReportTargetLot      = "lot"
	ReportTargetNickname = "nickname"
)

// Report categories (ReportCreate.Category). Personal data is not one: the form routes it to
// the privacy request form (PD5-29).
const (
	ReportOffensive     = "offensive"
	ReportImpersonation = "impersonation"
	ReportOther         = "other"
)

// ReportCreate is the body of POST /api/v1/reports (202 ReportCreated).
type ReportCreate struct {
	Handle         string `json:"handle"`
	TargetKind     string `json:"targetKind"`
	AuctionID      string `json:"auctionId,omitempty"`
	LotNumber      *int   `json:"lotNumber,omitempty"`
	TargetText     string `json:"targetText,omitempty"` // ≤ 200 runes: the lot name or nickname as shown
	Category       string `json:"category"`
	Message        string `json:"message"` // ≤ 1,000 runes
	Locale         string `json:"locale"`  // en | ru
	TurnstileToken string `json:"turnstileToken"`
}

// ReportCreated answers POST /api/v1/reports.
type ReportCreated struct {
	ID string `json:"id"`
}

// Privacy request kinds.
const (
	PrivacyErasure = "erasure"
	PrivacyAccess  = "access"
)

// Privacy request statuses.
const (
	PrivacyOpen     = "open"
	PrivacyRunning  = "running"
	PrivacyDone     = "done"
	PrivacyRejected = "rejected"
	PrivacyFailed   = "failed"
)

// PrivacyRequestCreate is the body of POST /api/v1/privacy-requests (201
// PrivacyRequestCreated). VerifyTwitch needs a session (401 without one): the server stores
// the session's Twitch user id as proof (PD5-15).
type PrivacyRequestCreate struct {
	Kind           string   `json:"kind"`      // erasure | access
	Handles        []string `json:"handles"`   // 1–10 streamer handles
	Nicknames      []string `json:"nicknames"` // 0–10, ≤ 64 runes each
	Details        string   `json:"details"`   // ≤ 1,000 runes
	VerifyTwitch   bool     `json:"verifyTwitch"`
	TurnstileToken string   `json:"turnstileToken"`
}

// PrivacyRequestCreated answers POST /api/v1/privacy-requests. StatusToken (32 bytes,
// base64url) is shown once; only its SHA-256 is stored.
type PrivacyRequestCreated struct {
	ID          string `json:"id"`
	StatusToken string `json:"statusToken"`
}

// PrivacyStatusRequest is the body of POST /api/v1/privacy-requests/status. An unknown id
// and a wrong token get the same 404.
type PrivacyStatusRequest struct {
	ID    string `json:"id"`
	Token string `json:"token"`
}

// PrivacyStatus answers POST /api/v1/privacy-requests/status.
type PrivacyStatus struct {
	Kind      string     `json:"kind"`
	Status    string     `json:"status"` // open | running | done | rejected | failed
	CreatedAt time.Time  `json:"createdAt"`
	ClosedAt  *time.Time `json:"closedAt,omitempty"`
}
