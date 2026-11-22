package engine

import (
	"context"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// Paid bids from integrations (M3, m3-design §4): delivering inbox rows into the live
// auction, internal commands for refunds and provider-side cancellations, and the settle
// groups of an ended auction.

// DeliverOutcome is what happened to one inbox row handed to Deliver.
type DeliverOutcome string

const (
	DeliverDelivered DeliverOutcome = "delivered" // committed into the live auction now
	DeliverDuplicate DeliverOutcome = "duplicate" // the auction consumed this row before
	DeliverLimit     DeliverOutcome = "limit"     // the auction is at its bid cap
	DeliverNoAuction DeliverOutcome = "noAuction" // the streamer has no live auction
)

// DeliverResult says where the row went: the auction and the seq of its BidQueued (the first
// seq for a duplicate). Both are empty for limit and noAuction.
type DeliverResult struct {
	Outcome   DeliverOutcome
	AuctionID string
	Seq       int64
}

// Deliver hands one inbox row to the streamer's live auction (I1). Transient failures return
// ErrUnavailable / ErrBusy; the caller retries.
func (e *Engine) Deliver(ctx context.Context, streamerID, connectionID string, in auction.IncomingBid) (DeliverResult, error) {
	return DeliverResult{}, &auction.Error{Code: auction.CodeInvalid, Msg: "not implemented"}
}

// SubmitCommand runs an internal command (RefundCommand) as the user, with the permissions
// Submit gives them, idempotent by clientCmdID.
func (e *Engine) SubmitCommand(ctx context.Context, userID, auctionID, clientCmdID string, cmd auction.Command) (dto.CommandResult, error) {
	return dto.CommandResult{}, &auction.Error{Code: auction.CodeInvalid, Msg: "not implemented"}
}

// SubmitIntegration runs an internal command (CanceledOnTwitchCommand) in the streamer's live
// auction as the integration actor of connectionID.
func (e *Engine) SubmitIntegration(ctx context.Context, streamerID, connectionID string, cmd auction.Command) (dto.CommandResult, error) {
	return dto.CommandResult{}, &auction.Error{Code: auction.CodeInvalid, Msg: "not implemented"}
}

// RedemptionGroups returns auction.SettleGroups of the auction's state (live or final) and
// its winner (nil while live).
func (e *Engine) RedemptionGroups(ctx context.Context, userID, auctionID string) (map[string]auction.SettleFlags, *auction.Winner, error) {
	return nil, nil, &auction.Error{Code: auction.CodeInvalid, Msg: "not implemented"}
}
