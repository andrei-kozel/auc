package dto

import (
	"encoding/json"
	"time"
)

// Anonymous replaces a missing or erased nickname (ADR-0013).
const Anonymous = "Anonymous"

// --- privileged: auctions and commands (docs/architecture/m1-design.md §5) ---------------

// CreateAuctionRequest is the body of POST /api/v1/auctions. The label of a custom type
// ("custom:<id>") is taken from the streamer's settings.
type CreateAuctionRequest struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// CurrentAuction answers GET /api/v1/auctions/current: the streamer's live auction, if any.
type CurrentAuction struct {
	Auction *AuctionSummary `json:"auction" tstype:"AuctionSummary | null,required"`
}

// AuctionSummary is an auction row. The counts and total are set for ended auctions only.
type AuctionSummary struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Type      string     `json:"type"`
	TypeLabel string     `json:"typeLabel"`
	Status    string     `json:"status"` // live | ended
	CreatedAt time.Time  `json:"createdAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Winner    *Winner    `json:"winner,omitempty"`
	LotCount  *int       `json:"lotCount,omitempty"`
	BidCount  *int       `json:"bidCount,omitempty"`
	Total     *int64     `json:"total,omitempty"`
	// Hidden: the streamer hid the auction from the public page (PUT …/visibility,
	// m5-design §3.2). Omitted when false.
	Hidden bool `json:"hidden,omitempty"`
}

// AuctionList answers GET /api/v1/auctions?status=ended, newest first. Pass NextCursor as
// `cursor` to get the next page; it is absent on the last page.
type AuctionList struct {
	Items      []AuctionSummary `json:"items"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

// CommandRequest is the body of POST /api/v1/auctions/{id}/commands. Retry with the same
// ClientCmdID after a network error or a 503: the original result comes back.
type CommandRequest struct {
	ClientCmdID string          `json:"clientCmdId"` // ^[A-Za-z0-9_-]{1,64}$
	Type        string          `json:"type"`        // a wire type, e.g. "lot.add" (generated/commands.ts)
	Payload     json.RawMessage `json:"payload"`     // typed in generated/commands.ts
	ExpectSeq   int64           `json:"expectSeq,omitempty"`
}

// CommandResult is the reply to a committed command. FirstSeq..Seq are the events it
// produced; FirstSeq is 0 when nothing changed (Seq is then the current seq).
type CommandResult struct {
	Seq      int64 `json:"seq"`
	FirstSeq int64 `json:"firstSeq"`
}

// VerifyResult answers GET /api/v1/auctions/{id}/verify: the live state passes every
// invariant and equals a full replay of the log.
type VerifyResult struct {
	OK       bool     `json:"ok"`
	Seq      int64    `json:"seq"`
	Problems []string `json:"problems"`
}

// --- public (anonymous viewers) ---------------------------------------------------------

// PublicLot is a lot on the public live board and history. It has no per-person amounts,
// messages, source ids or bid ids, whatever the settings.
type PublicLot struct {
	Number int    `json:"number"`
	Name   string `json:"name"`
	// NameHidden: an admin hid the name (report, M5-07); Name is "".
	NameHidden bool   `json:"nameHidden,omitempty"`
	Type       string `json:"type,omitempty"`
	Links      []Link `json:"links"`
	Exclusive  string `json:"exclusive,omitempty"` // playstation | xbox
	// Total is omitted when the streamer hides totals.
	Total *int64 `json:"total,omitempty"`
	// Contributors lists nicknames only when the streamer opted in (off by default).
	Contributors []string `json:"contributors,omitempty"`
	// ChanceBp is the lot's winning chance in basis points (effective / Σ effective), present
	// only with totals and chances shown (m5-design §3.2, §3.6).
	ChanceBp *int `json:"chanceBp,omitempty"`
}
