package dto

import "time"

// Redemptions: incoming paid bids (inbox rows) and their settlement at the provider
// (docs/architecture/m3-design.md §6.6, §7.2). Account audience: only the streamer.

// Inbox row states (Redemption.State).
const (
	RedemptionPending   = "pending"   // not yet delivered
	RedemptionDelivered = "delivered" // a bid of an auction
	RedemptionDropped   = "dropped"   // never reached an auction; refunded, see Reason
)

// Reasons of a dropped row (Redemption.Reason).
const (
	DropNoAuction = "no_auction" // no live auction when it arrived
	DropCap       = "cap"        // the auction was at its bid cap
	DropCanceled  = "canceled"   // canceled on Twitch before delivery
	DropRejected  = "rejected"   // the auction refused it for good (e.g. a bid with that id exists)
)

// Redemption statuses at the provider (Redemption.Status, Redemption.Wanted).
const (
	StatusUnfulfilled = "unfulfilled"
	StatusFulfilled   = "fulfilled" // accepted: the points stay spent
	StatusCanceled    = "canceled"  // refunded
	StatusUnknown     = "unknown"
)

// Redemption is one incoming paid bid.
type Redemption struct {
	ID          string    `json:"id"` // inbox id = the bid's id
	Source      string    `json:"source"`
	Nickname    string    `json:"nickname"`
	Message     string    `json:"message,omitempty"`
	Amount      int64     `json:"amount"`
	ReceivedAt  time.Time `json:"receivedAt"`
	State       string    `json:"state"`            // pending|delivered|dropped
	Reason      string    `json:"reason,omitempty"` // dropped: no_auction|cap|canceled|rejected
	AuctionID   string    `json:"auctionId,omitempty"`
	AuctionName string    `json:"auctionName,omitempty"`
	Status      string    `json:"status"`           // unfulfilled|fulfilled|canceled|unknown
	Wanted      string    `json:"wanted,omitempty"` // fulfilled|canceled: a change in progress
	StatusError string    `json:"statusError,omitempty"`
}

// Views of GET /api/v1/redemptions.
const (
	RedemptionViewUnsettled = "unsettled" // delivered to an ended auction, unfulfilled, nothing in progress
	RedemptionViewRecent    = "recent"    // every row, newest first
)

// RedemptionList is a page of GET /api/v1/redemptions (≤ 50 rows, keyset by NextCursor).
type RedemptionList struct {
	Items      []Redemption `json:"items"`
	NextCursor string       `json:"nextCursor,omitempty"`
	Unsettled  int          `json:"unsettled"`
}

// Redemption actions.
const (
	RedemptionAccept = "accept"
	RedemptionRefund = "refund"
)

// RedemptionAction is POST /api/v1/redemptions/actions.
type RedemptionAction struct {
	Action string   `json:"action"` // accept|refund
	IDs    []string `json:"ids"`    // 1..500 inbox ids
}

// Reasons a row of a RedemptionAction was skipped.
const (
	SkipNotFound    = "not_found"
	SkipSettled     = "settled"
	SkipInProgress  = "in_progress"
	SkipLiveAuction = "live_auction" // accept a bid of the live auction: it is accepted at the end
	SkipFailed      = "failed"       // a live refund failed part way, see RedemptionActionResult.Error
)

// RedemptionActionResult counts what a RedemptionAction changed. Error is set when a refund
// of live bids failed part way: the response is still 200 with what was committed, and the
// ids that were not refunded are skipped with reason failed. It is an ErrorBody code.
type RedemptionActionResult struct {
	Accepted int              `json:"accepted"`
	Refunded int              `json:"refunded"`
	Skipped  []RedemptionSkip `json:"skipped"`
	Error    string           `json:"error,omitempty"`
}

// RedemptionSkip is a row a RedemptionAction did not change.
type RedemptionSkip struct {
	ID     string `json:"id"`
	Reason string `json:"reason"` // not_found|settled|in_progress|live_auction|failed
}

// Settle groups of a SettlePreview.
const (
	SettleGroupWinner = "winner" // a part in the winner lot
	SettleGroupFirst  = "first"  // a part in a lot with the top effective total, not the winner
	SettleGroupOther  = "other"
)

// SettlePreview is GET /api/v1/auctions/{id}/redemptions: the open redemptions of an ended
// auction, grouped for the end dialog. Count is all open rows; at most Limit are settled per
// request. Modes has one entry per settle mode with exactly what it would accept and refund.
type SettlePreview struct {
	AuctionID string               `json:"auctionId"`
	Count     int                  `json:"count"`
	Limit     int                  `json:"limit"`
	HasWinner bool                 `json:"hasWinner"`
	Groups    []SettleGroupSummary `json:"groups"`
	Modes     []SettleModeSummary  `json:"modes"`
}

// SettleModeSummary is what one settle mode would do to all Count rows, computed from the
// same per-redemption flags as the settle request (split parts included).
// refundAllExceptWinner is refused when HasWinner is false.
type SettleModeSummary struct {
	Mode           string `json:"mode"`
	Accepted       int    `json:"accepted"`
	AcceptedAmount int64  `json:"acceptedAmount"`
	Refunded       int    `json:"refunded"`
	RefundedAmount int64  `json:"refundedAmount"`
}

// SettleGroupSummary is one group of a SettlePreview.
type SettleGroupSummary struct {
	Group       string `json:"group"` // winner|first|other
	Count       int    `json:"count"`
	Amount      int64  `json:"amount"`
	TopNickname string `json:"topNickname,omitempty"`
	TopAmount   int64  `json:"topAmount,omitempty"`
}

// SettleModes lists the settle modes in the order of SettlePreview.Modes.
var SettleModes = []string{SettleAcceptAll, SettleRefundAll, SettleRefundAllExceptWinner, SettleRefundAllExceptFirst}

// Settle modes.
const (
	SettleAcceptAll             = "acceptAll"
	SettleRefundAll             = "refundAll"
	SettleRefundAllExceptWinner = "refundAllExceptWinner" // 400 when the auction ended without a winner
	SettleRefundAllExceptFirst  = "refundAllExceptFirst"
)

// SettleRequest is POST /api/v1/auctions/{id}/redemptions/settle.
type SettleRequest struct {
	Mode string `json:"mode"` // acceptAll|refundAll|refundAllExceptWinner|refundAllExceptFirst
}

// SettleResult counts what a settle request changed; Remaining rows need another request.
type SettleResult struct {
	Accepted  int `json:"accepted"`
	Refunded  int `json:"refunded"`
	Remaining int `json:"remaining"`
}
