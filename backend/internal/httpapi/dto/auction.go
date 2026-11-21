package dto

import "time"

// Anonymous replaces a missing or erased nickname (ADR-0013).
const Anonymous = "Anonymous"

// --- privileged (streamer, moderators) --------------------------------------------------

// Lot is a lot as the streamer and moderators see it.
type Lot struct {
	ID            string   `json:"id"`
	Number        int      `json:"number"`
	Name          string   `json:"name"`
	Type          string   `json:"type,omitempty"`
	Links         []Link   `json:"links"`
	Pinned        bool     `json:"pinned"`
	LockedPercent *float64 `json:"lockedPercent,omitempty"`
	Total         int64    `json:"total"`
	Bids          []Bid    `json:"bids"`
}

// Link points a lot at a catalogue page.
type Link struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// Bid is a bid record as the streamer and moderators see it. Amount fields are present only
// for users with the View amounts permission. Message (the viewer's text) is joined in from
// bid_texts by the caller and may be empty after the 12-month retention.
type Bid struct {
	ID             string    `json:"id"`
	Nickname       string    `json:"nickname"`
	Message        string    `json:"message,omitempty"`
	Amount         *int64    `json:"amount,omitempty"`
	OriginalAmount *int64    `json:"originalAmount,omitempty"`
	Currency       string    `json:"currency,omitempty"`
	Source         string    `json:"source"`
	CreatedAt      time.Time `json:"createdAt"`
	PlacedBy       string    `json:"placedBy"`
	SplitGroupID   string    `json:"splitGroupId,omitempty"`
}

// --- public (anonymous viewers) ---------------------------------------------------------

// PublicLot is a lot on the public live board and history. It has no per-person amounts,
// messages, source ids or bid ids, whatever the settings.
type PublicLot struct {
	Number int    `json:"number"`
	Name   string `json:"name"`
	Type   string `json:"type,omitempty"`
	Links  []Link `json:"links"`
	// Total is omitted when the streamer hides totals.
	Total *int64 `json:"total,omitempty"`
	// Contributors lists nicknames only when the streamer opted in (off by default).
	Contributors []string `json:"contributors,omitempty"`
}
