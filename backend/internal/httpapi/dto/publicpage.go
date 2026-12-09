package dto

import "time"

// The streamer's settings for their public page (docs/architecture/m5-design.md §3.2):
// account audience, streamer only. Every write here queues the page's purge tag in the same
// transaction (V3).

// PublicSettings is GET and PUT /api/v1/public-settings. Without a stored row GET answers
// the defaults with Version 0; PUT sends the version it read, and a stale one is a 409
// conflict with the current version in ErrorBody.Seq.
type PublicSettings struct {
	Version           int  `json:"version"`
	Private           bool `json:"private"`
	ShowNicknames     bool `json:"showNicknames"`     // default off (ADR-0013 §6, PD5-1)
	ShowLiveTotals    bool `json:"showLiveTotals"`    // default on (PD5-2)
	ShowHistoryTotals bool `json:"showHistoryTotals"` // default off (PD5-2)
	ProfanityFilter   bool `json:"profanityFilter"`   // default on (PD5-13)
}

// DefaultPublicSettings are the settings of a streamer who never saved them.
func DefaultPublicSettings() PublicSettings {
	return PublicSettings{ShowLiveTotals: true, ProfanityFilter: true}
}

// AuctionVisibility is the body of PUT /api/v1/auctions/{id}/visibility (live or ended).
type AuctionVisibility struct {
	Hidden bool `json:"hidden"`
}

// Kinds of PublicRedaction.
const (
	RedactionParticipant = "participant" // a nickname hidden from every public page
	RedactionLot         = "lot"         // a lot name hidden by an admin (report action)
)

// PublicRedaction is a nickname or lot name hidden from the public page. The streamer can
// lift their own (DELETE) but not one an admin made (ByAdmin: 403 forbidden).
type PublicRedaction struct {
	ID            string    `json:"id"`
	Kind          string    `json:"kind"` // participant | lot
	ParticipantID string    `json:"participantId,omitempty"`
	Nickname      string    `json:"nickname,omitempty"`
	AuctionID     string    `json:"auctionId,omitempty"`
	AuctionName   string    `json:"auctionName,omitempty"`
	LotName       string    `json:"lotName,omitempty"`
	ByAdmin       bool      `json:"byAdmin"`
	CreatedAt     time.Time `json:"createdAt"`
}

// PublicRedactionList answers GET /api/v1/public-redactions.
type PublicRedactionList struct {
	Items []PublicRedaction `json:"items"`
}

// PublicRedactionCreate is the body of POST /api/v1/public-redactions (201 PublicRedaction;
// 404 for a participant of another streamer; 409 conflict when it exists).
type PublicRedactionCreate struct {
	ParticipantID string `json:"participantId"`
}
