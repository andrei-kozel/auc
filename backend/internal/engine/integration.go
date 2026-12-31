package engine

import (
	"context"
	"errors"
	"fmt"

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

// DeliverResult says where the row went: the auction and the seq of its BidQueued (also for
// a duplicate). Both are empty for limit and noAuction, except AuctionID for limit.
type DeliverResult struct {
	Outcome   DeliverOutcome
	AuctionID string
	Seq       int64
}

// ErrStillCounted: SubmitIntegration(CanceledOnTwitchCommand) removed what it could, but some
// records of the redemption stay in the auction, because removing them would take a lot
// below zero (m3-design §6.5). It is a success with a warning, not a failure: the removable
// records are committed and the result returned with it is valid. Callers record
// status_error still_counted and must not retry (a retry removes nothing more).
var ErrStillCounted = errors.New("engine: some bids of the redemption stay in the auction")

// RedemptionsSkippedError: SubmitCommand(RefundCommand) committed, but some of its ids were
// not refunded: Skipped lists them with the redemptions page's reason (dto.SkipNotFound: not
// delivered to this auction; dto.SkipInProgress: another status is already wanted, e.g. an
// earlier "remove without refund" whose Twitch call is pending; dto.SkipSettled: already
// settled at Twitch). Like ErrStillCounted it is a success with a warning: the result is
// valid and the caller must not retry.
type RedemptionsSkippedError struct {
	Skipped []dto.RedemptionSkip
}

func (e *RedemptionsSkippedError) Error() string {
	return fmt.Sprintf("engine: %d redemptions were not refunded", len(e.Skipped))
}

// lookups bounds how often Deliver and SubmitIntegration look the live auction up again when
// the one they found ends meanwhile.
const lookups = 3

// Deliver hands one inbox row to the streamer's live auction (I1): the row is consumed by
// exactly one committed batch, guarded in the database and by the actor's set of consumed
// rows. noAuction means the streamer has no live auction (looked up again after an end);
// every transient or internal failure returns ErrUnavailable / ErrBusy (or the context's
// error), never noAuction, and the caller retries.
func (e *Engine) Deliver(ctx context.Context, streamerID, connectionID string, in auction.IncomingBid) (res DeliverResult, err error) {
	defer func() {
		outcome := string(res.Outcome)
		if err != nil {
			outcome = "error"
		}
		e.m.deliveries.WithLabelValues(outcome).Inc()
	}()
	if in.InboxID == "" {
		return DeliverResult{}, &auction.Error{Code: auction.CodeInvalid, Msg: "no inbox id"}
	}
	names := map[string]string{}
	if in.Nickname != "" && in.ParticipantID != "" {
		names[in.ParticipantID] = in.Nickname
	}
	for range lookups + attempts {
		if e.drainFlag.Load() {
			return DeliverResult{}, ErrUnavailable
		}
		live, err := e.st.liveSummary(ctx, streamerID)
		if err != nil {
			return DeliverResult{}, err
		}
		if live == nil {
			return DeliverResult{Outcome: DeliverNoAuction}, nil
		}
		a, _, _, err := e.getRetry(ctx, live.ID, "")
		if errors.Is(err, errEnded) {
			continue // ended meanwhile: look again
		}
		if err != nil {
			return DeliverResult{}, err
		}
		env := &envelope{
			typ: "receiveBid", actor: auction.Actor{Kind: auction.ActorIntegration, ID: connectionID},
			cmd: auction.ReceiveBidCommand(in), inboxID: in.InboxID, names: names,
			reply: make(chan reply, 1),
		}
		r, retry, err := e.send(ctx, a, env)
		if retry {
			continue
		}
		if err != nil {
			return DeliverResult{}, err
		}
		switch {
		case r.duplicate:
			return DeliverResult{Outcome: DeliverDuplicate, AuctionID: a.id, Seq: r.res.Seq}, nil
		case auction.CodeOf(r.err) == auction.CodeLimit:
			return DeliverResult{Outcome: DeliverLimit, AuctionID: a.id}, nil
		case auction.CodeOf(r.err) == auction.CodeEnded:
			continue
		case r.err != nil:
			return DeliverResult{}, r.err
		}
		return DeliverResult{Outcome: DeliverDelivered, AuctionID: a.id, Seq: r.res.FirstSeq}, nil
	}
	// Out of attempts while a live auction exists (its actor kept stopping or reported it
	// ended while the row still says live): an internal, temporary failure. Never noAuction,
	// which would refund a payment the live auction should get; the caller retries.
	return DeliverResult{}, ErrUnavailable
}

// SubmitCommand runs an internal command (RefundCommand) as the streamer (anyone else gets
// ErrForbidden), idempotent by clientCmdID like Submit. Ids the commit did not refund are
// returned as a *RedemptionsSkippedError together with the committed result.
func (e *Engine) SubmitCommand(ctx context.Context, userID, auctionID, clientCmdID string, cmd auction.Command) (dto.CommandResult, error) {
	if !clientCmdIDPattern.MatchString(clientCmdID) {
		return dto.CommandResult{}, badRequest("clientCmdId must match [A-Za-z0-9_-]{1,64}")
	}
	if cmd == nil || auction.ParticipantRefs(cmd) != nil || auction.NeedsActorParticipant(cmd) || auction.CommandInboxID(cmd) != "" {
		return dto.CommandResult{}, badRequest("SubmitCommand takes internal commands that need no participant (use Submit)")
	}
	for range attempts {
		if e.drainFlag.Load() {
			return dto.CommandResult{}, ErrUnavailable
		}
		a, _, who, err := e.getRetry(ctx, auctionID, userID)
		if (err == nil || errors.Is(err, errEnded)) && !isStreamer(who) {
			err = ErrForbidden // redemptions are the streamer's own
		}
		if errors.Is(err, errEnded) {
			return dto.CommandResult{}, endedError()
		}
		if err != nil {
			return dto.CommandResult{}, e.m.refused(forbiddenCommand, err)
		}
		env := &envelope{
			userID: userID, clientCmdID: clientCmdID, typ: auction.CommandName(cmd),
			actor: who, cmd: cmd, reply: make(chan reply, 1), names: map[string]string{},
			reportSkipped: true,
		}
		r, retry, err := e.send(ctx, a, env)
		if retry {
			continue
		}
		if err != nil {
			e.m.command(err)
			return dto.CommandResult{}, err
		}
		return r.res, r.err
	}
	return dto.CommandResult{}, ErrUnavailable
}

// SubmitIntegration runs an internal command (CanceledOnTwitchCommand) in the streamer's live
// auction as the integration actor of connectionID. With no live auction it returns the
// domain error ended. A cancellation that leaves records in the auction returns the
// committed result together with ErrStillCounted (success with a warning; see there). No
// records of the id at all is plain success with no events.
func (e *Engine) SubmitIntegration(ctx context.Context, streamerID, connectionID string, cmd auction.Command) (dto.CommandResult, error) {
	name := auction.CommandName(cmd)
	if cmd == nil || name != "twitchCanceled" {
		return dto.CommandResult{}, badRequest("SubmitIntegration takes CanceledOnTwitchCommand (deliveries use Deliver)")
	}
	inboxID := auction.CommandInboxID(cmd)
	for range lookups + attempts {
		if e.drainFlag.Load() {
			return dto.CommandResult{}, ErrUnavailable
		}
		live, err := e.st.liveSummary(ctx, streamerID)
		if err != nil {
			return dto.CommandResult{}, err
		}
		if live == nil {
			return dto.CommandResult{}, endedError()
		}
		a, _, _, err := e.getRetry(ctx, live.ID, "")
		if errors.Is(err, errEnded) {
			continue
		}
		if err != nil {
			return dto.CommandResult{}, err
		}
		env := &envelope{
			typ: name, actor: auction.Actor{Kind: auction.ActorIntegration, ID: connectionID},
			cmd: cmd, reply: make(chan reply, 1), names: map[string]string{},
			post: func(s *auction.Auction) error {
				if auction.RedemptionCount(*s, inboxID) > 0 {
					return ErrStillCounted
				}
				return nil
			},
		}
		r, retry, err := e.send(ctx, a, env)
		if retry {
			continue
		}
		if err != nil {
			return dto.CommandResult{}, err
		}
		if auction.CodeOf(r.err) == auction.CodeEnded {
			continue
		}
		return r.res, r.err
	}
	return dto.CommandResult{}, ErrUnavailable
}

// ApplyCheck hands in the result of an AI check (m6-design §3): the check that run started of
// the payment inboxID. applied is false when nothing was waiting for it: the auction ended,
// the payment is gone, or the check finished or was replaced meanwhile. An error is temporary
// (the caller retries) or CodeInvalid.
func (e *Engine) ApplyCheck(ctx context.Context, auctionID, inboxID string, run int64, c auction.BidCheck, guess *auction.CheckGuess) (applied bool, err error) {
	cmd := auction.ApplyCheckCommand(inboxID, run, c, guess)
	for range attempts {
		if e.drainFlag.Load() {
			return false, ErrUnavailable
		}
		a, _, _, err := e.getRetry(ctx, auctionID, "")
		if errors.Is(err, errEnded) || errors.Is(err, ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		env := &envelope{
			typ: auction.CommandName(cmd), actor: auction.Actor{Kind: auction.ActorAI},
			cmd: cmd, reply: make(chan reply, 1), names: map[string]string{},
		}
		r, retry, err := e.send(ctx, a, env)
		if retry {
			continue
		}
		if err != nil {
			return false, err
		}
		if auction.CodeOf(r.err) == auction.CodeEnded {
			return false, nil
		}
		return r.err == nil && r.res.FirstSeq > 0, r.err
	}
	return false, ErrUnavailable
}

// SettleAccess is what a user may settle of an auction (Engine.SettleAccess).
type SettleAccess struct {
	StreamerID  string // whose redemptions they are
	Ended       bool
	ViewAmounts bool // false: a moderator who must not see what one person bid (§6.3)
}

// SettleAccess resolves who may settle the redemptions of an auction, live or ended (m4-design
// §3.4, PD-6): the streamer, or a moderator with Refunds, whom PD-16 otherwise keeps out of an
// ended auction. A moderator without Refunds gets ErrForbidden; for a user without a grant the
// auction does not exist (ErrNotFound).
func (e *Engine) SettleAccess(ctx context.Context, userID, auctionID string) (SettleAccess, error) {
	if !uuidPattern.MatchString(auctionID) {
		return SettleAccess{}, ErrNotFound
	}
	row, err := e.st.auction(ctx, auctionID)
	if err != nil {
		return SettleAccess{}, err
	}
	who, err := e.access(ctx, row.StreamerID, userID)
	switch {
	case errors.Is(err, ErrForbidden):
		return SettleAccess{}, ErrNotFound
	case err != nil:
		return SettleAccess{}, err
	case !canSettle(who):
		return SettleAccess{}, e.m.refused(forbiddenRead, ErrForbidden)
	case row.Blocked || e.isBlocked(row.StreamerID):
		return SettleAccess{}, ErrBlocked
	}
	return SettleAccess{StreamerID: row.StreamerID, Ended: row.Status == auction.StatusEnded, ViewAmounts: canViewAmounts(who)}, nil
}

// RedemptionGroups returns auction.SettleGroups of the auction's state (live or final) and
// its winner (nil while live). The streamer's only: the settle routes admit a moderator with
// SettleAccess and read as the streamer it returns.
func (e *Engine) RedemptionGroups(ctx context.Context, userID, auctionID string) (map[string]auction.SettleFlags, *auction.Winner, error) {
	var (
		groups map[string]auction.SettleFlags
		winner *auction.Winner
	)
	err := e.withState(ctx, userID, auctionID, isStreamer, func(s *auction.Auction, _ *view, _ reader) {
		groups = auction.SettleGroups(*s)
		if s.Winner != nil {
			w := *s.Winner
			winner = &w
		}
	})
	if err != nil {
		return nil, nil, err // f may still run after a timed-out query: groups is not read
	}
	return groups, winner, nil
}

// send puts env into a's mailbox and waits for its answer. retry means the actor stopped
// before taking env (idle unload, end, fence): look the auction up again.
func (e *Engine) send(ctx context.Context, a *actor, env *envelope) (r reply, retry bool, err error) {
	select {
	case <-a.done:
		return reply{}, true, nil
	default:
	}
	select {
	case a.mailbox <- env:
	default:
		return reply{}, false, ErrBusy
	}
	select {
	case r := <-env.reply:
		return r, false, nil
	case <-ctx.Done():
		return reply{}, false, ctx.Err()
	case <-a.done:
		select {
		case r := <-env.reply: // replied just before stopping
			return r, false, nil
		default:
		}
		// Not processed: every processed envelope is answered before the actor stops.
		return reply{}, true, nil
	}
}
