// Package auction holds the core auction domain: lots, bids and their rules.
package auction

import "time"

// Source identifies where a bid came from.
type Source string

const (
	SourceManual         Source = "manual"
	SourceTwitch         Source = "twitch"
	SourceDonationAlerts Source = "donationalerts"
	SourceDonatePay      Source = "donatepay"
)

// Bid is a single contribution by one viewer. Lot totals are always the sum of their bids.
type Bid struct {
	ID             string    `json:"id"`
	Nickname       string    `json:"nickname"`
	Title          string    `json:"title"`
	Amount         int64     `json:"amount"` // points after conversion
	OriginalAmount *int64    `json:"originalAmount,omitempty"`
	Currency       string    `json:"currency,omitempty"`
	Source         Source    `json:"source"`
	ExternalID     string    `json:"externalId,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	PlacedBy       string    `json:"placedBy"` // "auto", streamer id or moderator id
}

// LinkKind names an external catalogue a lot can link to.
type LinkKind string

// Link points a lot at a store or database page (Steam, IMDb, MyAnimeList, ...).
type Link struct {
	Kind LinkKind `json:"kind"`
	URL  string   `json:"url"`
}

// Lot is one option in an auction.
type Lot struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Links  []Link `json:"links"`
	Bids   []Bid  `json:"bids"`
}

// Total returns the sum of all bid amounts in the lot.
func (l Lot) Total() int64 {
	var sum int64
	for _, b := range l.Bids {
		sum += b.Amount
	}
	return sum
}
