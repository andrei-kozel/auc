package auction

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Paid bids (M3, m3-design §2.2): arrival (receiveBid), refunds (refundBids), provider-side
// cancellations (twitchCanceled), and the paid side of the five removal commands. A paid bid
// leaves the auction only through PaidBidsRemoved (I6).

// isPaid reports a bid that came from a payment.
func isPaid(b Bid) bool { return b.Source != SourceManual }

// redemptionKey groups the records of one payment: its inbox id, or for a paid bid without
// one (built by hand in tests) the key its split parts share.
func redemptionKey(b Bid) string {
	if b.InboxID != "" {
		return b.InboxID
	}
	return b.TextKey()
}

// paidRecord is one record of a redemption and where it is.
type paidRecord struct {
	lotID string // "" = pending
	bid   Bid
	orig  int // index in its list in the state the plan was made from
}

// paidPlan is the redemptions a command takes out, in removal order.
type paidPlan struct {
	keys  []string
	recs  map[string][]paidRecord
	lots  map[string]int64 // lot id → Σ amount of its records in the plan
	count int
}

func (p *paidPlan) empty() bool { return p == nil || len(p.keys) == 0 }

// planPaid collects every record of the redemptions in keys from s: lots in table order with
// their bids from last to first, then the pending queue from last to first. Removing in that
// order keeps most indices unchanged (each record is usually the last of its list).
func planPaid(s *Auction, keys map[string]bool) *paidPlan {
	p := &paidPlan{recs: map[string][]paidRecord{}, lots: map[string]int64{}}
	if len(keys) == 0 {
		return p
	}
	see := func(lotID string, b Bid, i int) {
		if !isPaid(b) {
			return
		}
		k := redemptionKey(b)
		if !keys[k] {
			return
		}
		if _, ok := p.recs[k]; !ok {
			p.keys = append(p.keys, k)
		}
		p.recs[k] = append(p.recs[k], paidRecord{lotID: lotID, bid: b, orig: i})
		p.count++
		if lotID != "" {
			p.lots[lotID] += b.Amount // ≤ 10,000 × MaxBidAmount: fits
		}
	}
	for _, l := range s.Lots {
		for i := len(l.Bids) - 1; i >= 0; i-- {
			see(l.ID, l.Bids[i], i)
		}
	}
	for i := len(s.Pending) - 1; i >= 0; i-- {
		see("", s.Pending[i], i)
	}
	return p
}

// paidKeys returns the redemption keys of the paid bids in bids, added to into.
func paidKeys(into map[string]bool, bids []Bid) map[string]bool {
	for _, b := range bids {
		if isPaid(b) {
			into[redemptionKey(b)] = true
		}
	}
	return into
}

// payload is the PaidBidsRemoved of the plan, with each index as it is at removal.
func (p *paidPlan) payload(outcome PaidOutcome, s *Auction) PaidBidsRemoved {
	pos := map[string][]int{} // per list: original indices still there, ascending
	out := PaidBidsRemoved{Outcome: outcome, Redemptions: make([]RemovedRedemption, 0, len(p.keys))}
	for _, k := range p.keys {
		recs := p.recs[k]
		r := RemovedRedemption{InboxID: recs[0].bid.InboxID, Removed: make([]RemovedBid, len(recs))}
		for i, rec := range recs {
			list, ok := pos[rec.lotID]
			if !ok {
				n := len(s.Pending)
				if rec.lotID != "" {
					lot, _ := s.Lot(rec.lotID)
					n = len(lot.Bids)
				}
				list = make([]int, n)
				for j := range list {
					list[j] = j
				}
			}
			cur := sort.SearchInts(list, rec.orig)
			pos[rec.lotID] = slices.Delete(list, cur, cur+1)
			r.Removed[i] = RemovedBid{LotID: rec.lotID, Bid: cloneBid(rec.bid), Index: cur}
		}
		out.Redemptions = append(out.Redemptions, r)
	}
	return out
}

// checkSurvivingTotals refuses a removal that would take a lot that stays (not in deleting)
// below zero: a manual correction holds it up (m3-design §2.2 rule 3).
func (p *paidPlan) checkSurvivingTotals(s *Auction, deleting map[string]bool) error {
	for _, l := range s.Lots {
		sum, ok := p.lots[l.ID]
		if !ok || deleting[l.ID] {
			continue
		}
		if t, ok := subAmount(l.Total, sum); !ok || t < 0 {
			return errorf(CodeConflict, "removing the paid bids would make lot %s negative; lower the lot's manual correction first", l.ID)
		}
	}
	return nil
}

// redemptionsOf is the provider status each redemption of a PaidBidsRemoved asks for:
// canceled for a refund of a refundable payment, fulfilled otherwise; none for a removal
// that the provider already did (twitch).
func redemptionsOf(events []Event) []RedemptionRequest {
	var out []RedemptionRequest
	for _, e := range events {
		p, ok := e.Payload.(PaidBidsRemoved)
		if !ok || p.Outcome == PaidOutcomeTwitch {
			continue
		}
		for _, r := range p.Redemptions {
			if r.InboxID == "" || len(r.Removed) == 0 {
				continue
			}
			status := RedemptionFulfilled
			if p.Outcome == PaidOutcomeRefund && Refundable(r.Removed[0].Bid.Source) {
				status = RedemptionCanceled
			}
			out = append(out, RedemptionRequest{InboxID: r.InboxID, Status: status})
		}
	}
	return out
}

// --- receiveBid -------------------------------------------------------------------------------

// maxExternalIDLen matches the inbox column (m3-design §3).
const maxExternalIDLen = 128

func checkIncoming(in IncomingBid) error {
	switch {
	case in.InboxID == "":
		return errorf(CodeInvalid, "incoming bid has no inbox id")
	case in.ParticipantID == "":
		return errorf(CodeInvalid, "incoming bid has no participant")
	case in.Source == "" || in.Source == SourceManual:
		return errorf(CodeInvalid, "incoming bid needs a paid source, not %q", in.Source)
	case in.ExternalID == "" || utf8.RuneCountInString(in.ExternalID) > maxExternalIDLen:
		// Characters, like the inbox column's check (M3 review L5).
		return errorf(CodeInvalid, "incoming bid external id must be 1..%d characters", maxExternalIDLen)
	case in.ReceivedAt.IsZero():
		return errorf(CodeInvalid, "incoming bid has no time")
	case in.OriginalAmount != nil && *in.OriginalAmount < 0:
		return errorf(CodeInvalid, "incoming bid original amount is negative")
	case utf8.RuneCountInString(in.Currency) > 16:
		return errorf(CodeInvalid, "incoming bid currency is too long")
	}
	return checkAmount(in.Amount, 1)
}

func decideReceiveBid(s *Auction, c receiveBid, ctx DecideContext) ([]Payload, error) {
	in := c.In
	if err := checkIncoming(in); err != nil {
		return nil, err
	}
	if s.hasBid(in.InboxID) {
		return nil, errorf(CodeConflict, "bid %s already exists", in.InboxID)
	}
	if err := checkBidCap(s, ctx, 1); err != nil {
		return nil, err
	}
	bid := Bid{
		ID: in.InboxID, ParticipantID: in.ParticipantID, InboxID: in.InboxID, Amount: in.Amount,
		Currency: in.Currency, Source: in.Source, ExternalID: in.ExternalID,
		CreatedAt: in.ReceivedAt.UTC().Truncate(time.Microsecond), FromQueue: true,
	}
	if in.OriginalAmount != nil {
		v := *in.OriginalAmount
		bid.OriginalAmount = &v
	}
	// When AI checks the bid, it waits in the queue unless it names a lot exactly.
	checking := ctx.Intake.checksBid(s.Type, in)
	out := []Payload{BidQueued{Bid: bid, Index: len(s.Pending), Checking: checking}}
	if gameOn(s) {
		return out, nil // a wheel game is on: nothing may change its lots
	}
	if ctx.Intake.AutoAdd != AutoAddAlways && ctx.Intake.AutoAdd != AutoAddWhenMatches {
		return out, nil // never (or unset): the bid waits in the queue
	}
	name, ok := intakeName(in, ctx.Intake.NameFrom)
	if !ok {
		return out, nil
	}
	from := BidLocation{Index: len(s.Pending)}
	key := LotNameKey(name)
	for _, l := range s.Lots {
		if LotNameKey(l.Name) != key {
			continue
		}
		if _, ok := addAmount(l.Total, bid.Amount); !ok {
			return out, nil // the lot is full: the bid waits in the queue
		}
		out[0] = BidQueued{Bid: bid, Index: len(s.Pending)}
		return append(out, BidMoved{
			BidID: bid.ID, From: from, To: BidLocation{LotID: l.ID, Index: len(l.Bids)}, PlacedByTo: "auto",
		}), nil
	}
	if checking || ctx.Intake.AutoAdd != AutoAddAlways || checkLotCap(s, ctx, 1) != nil {
		return out, nil
	}
	lot := Lot{ID: ctx.NewID(), Number: s.NextLotNumber, Name: name, Type: s.Type, Bids: []Bid{}}
	return append(out,
		LotAdded{Lot: lot, Index: len(s.Lots)},
		BidMoved{BidID: bid.ID, From: from, To: BidLocation{LotID: lot.ID}, PlacedByTo: "auto"},
	), nil
}

// intakeName is the lot name an incoming bid asks for: its message (one line) or the
// viewer's name. ok is false when there is none or it is not a valid lot name.
func intakeName(in IncomingBid, from NameFrom) (string, bool) {
	raw := in.Nickname
	if from != NameFromUsername {
		raw = strings.ReplaceAll(CleanIncomingMessage(in.Message), "\n", " ")
	}
	name, err := CleanText("name", raw, MaxLotNameLength)
	return name, err == nil
}

// --- refundBids and twitchCanceled ---------------------------------------------------------

func decideRefundBids(s *Auction, c refundBids) ([]Payload, error) {
	if n := len(c.InboxIDs); n < 1 || n > MaxRefundIDs {
		return nil, errorf(CodeInvalid, "a refund needs 1..%d inbox ids", MaxRefundIDs)
	}
	keys := make(map[string]bool, len(c.InboxIDs))
	for _, id := range c.InboxIDs {
		if id == "" || keys[id] {
			return nil, errorf(CodeInvalid, "inbox ids must be distinct and not empty")
		}
		keys[id] = true
	}
	plan := planPaid(s, keys)
	if plan.empty() {
		return nil, nil
	}
	if err := plan.checkSurvivingTotals(s, nil); err != nil {
		return nil, err
	}
	return []Payload{plan.payload(PaidOutcomeRefund, s)}, nil
}

// refundRedemptions is the Decision.Redemptions of a refundBids: every id, also those without
// bids any more (their redemption may still be open at the provider).
func refundRedemptions(c refundBids, events []Event) []RedemptionRequest {
	out := redemptionsOf(events)
	seen := make(map[string]bool, len(out))
	for _, r := range out {
		seen[r.InboxID] = true
	}
	for _, id := range c.InboxIDs {
		if !seen[id] {
			out = append(out, RedemptionRequest{InboxID: id, Status: RedemptionCanceled})
		}
	}
	return out
}

// decideTwitchCanceled removes what can go of a redemption canceled on the provider's side:
// a part stays when removing it would take its lot below zero (a manual correction holds it
// up; m3-design §6.5).
func decideTwitchCanceled(s *Auction, c twitchCanceled) ([]Payload, error) {
	if c.InboxID == "" {
		return nil, errorf(CodeInvalid, "no inbox id")
	}
	plan := planPaid(s, map[string]bool{c.InboxID: true})
	if plan.empty() {
		return nil, nil
	}
	left := map[string]int64{}
	for _, l := range s.Lots {
		left[l.ID] = l.Total
	}
	recs := plan.recs[c.InboxID][:0:0]
	for _, rec := range plan.recs[c.InboxID] {
		if rec.lotID != "" {
			t, ok := subAmount(left[rec.lotID], rec.bid.Amount)
			if !ok || t < 0 {
				continue
			}
			left[rec.lotID] = t
		}
		recs = append(recs, rec)
	}
	if len(recs) == 0 {
		return nil, nil
	}
	plan.recs[c.InboxID] = recs
	return []Payload{plan.payload(PaidOutcomeTwitch, s)}, nil
}

// RedemptionCount returns how many records of the redemption inboxID are in s (lots and
// queue).
func RedemptionCount(s Auction, inboxID string) int {
	n := 0
	for _, l := range s.Lots {
		for _, b := range l.Bids {
			if b.InboxID == inboxID {
				n++
			}
		}
	}
	for _, b := range s.Pending {
		if b.InboxID == inboxID {
			n++
		}
	}
	return n
}

// --- the five removal commands --------------------------------------------------------------

// checkPaidChoice refuses an unknown paidBids value (it is checked even when no paid bid is
// affected, so a typo never passes silently).
func checkPaidChoice(c PaidChoice) error {
	if c != "" && c != PaidRefund && c != PaidAccept {
		return errorf(CodeInvalid, "paidBids must be refund or accept")
	}
	return nil
}

// paidOutcome applies rules 1 and 2 of m3-design §2.2 to a non-empty plan: the command must
// say what happens to the paid bids (paid_choice_required with the number of redemptions),
// and either choice needs the Refunds permission: removing without a refund spends the
// viewer's points just as irreversibly (PD-5, m4-design §4.6, amending m3 rule 2). The choice
// is asked first, so a client learns that paid bids are affected before it is refused.
func paidOutcome(c PaidChoice, plan *paidPlan, ctx DecideContext) (PaidOutcome, error) {
	switch c {
	case PaidRefund, PaidAccept:
		if !ctx.Actor.Permissions.Has(PermRefunds) {
			return "", errorf(CodeForbidden, "removing paid bids needs the permissions %s", PermRefunds)
		}
		if c == PaidRefund {
			return PaidOutcomeRefund, nil
		}
		return PaidOutcomeAccept, nil
	}
	n := len(plan.keys)
	return "", &Error{Code: CodePaidChoiceRequired, Count: n,
		Msg: fmt.Sprintf("the command removes %d paid bids; say whether to refund them (paidBids)", n)}
}

// decidePaidSingle is queue.delete and bid.remove of a paid bid: its whole redemption leaves
// (all parts of a split bid, in any lot), as one PaidBidsRemoved.
func decidePaidSingle(s *Auction, b Bid, choice PaidChoice, ctx DecideContext) ([]Payload, error) {
	plan := planPaid(s, map[string]bool{redemptionKey(b): true})
	outcome, err := paidOutcome(choice, plan, ctx)
	if err != nil {
		return nil, err
	}
	if err := plan.checkSurvivingTotals(s, nil); err != nil {
		return nil, err
	}
	return []Payload{plan.payload(outcome, s)}, nil
}

// paidInLots is the plan for every redemption with a part in the given lots (whole
// redemptions, parts in other lots included), checked by rules 1-3 of m3-design §2.2. A nil
// plan means no paid bid is affected.
func paidInLots(s *Auction, lotIDs map[string]bool, choice PaidChoice, ctx DecideContext) (*paidPlan, PaidOutcome, error) {
	keys := map[string]bool{}
	for _, l := range s.Lots {
		if lotIDs[l.ID] {
			paidKeys(keys, l.Bids)
		}
	}
	if len(keys) == 0 {
		return nil, "", nil
	}
	plan := planPaid(s, keys)
	outcome, err := paidOutcome(choice, plan, ctx)
	if err != nil {
		return nil, "", err
	}
	if err := plan.checkSurvivingTotals(s, lotIDs); err != nil {
		return nil, "", err
	}
	return plan, outcome, nil
}

// withPaidRemoved finishes a lot.delete, lots.clear or lots.replace that takes paid bids out:
// the command's own event (marked paidRemoved, so it cannot be undone) moves the paid
// records of the lots it deletes to the queue like any returned bid, and PaidBidsRemoved then
// takes every affected record out (from the queue and from the lots that stay). Doing it in
// this order keeps every state between the events valid: a deleted lot whose manual
// correction is negative is never left below zero (m3-design §2.2).
func withPaidRemoved(s *Auction, first Payload, plan *paidPlan, outcome PaidOutcome, ctx DecideContext) ([]Payload, error) {
	scratch := s.Clone()
	if err := scratch.apply(Event{Seq: s.Seq + 1, Payload: first, At: ctx.Now}); err != nil {
		return nil, err
	}
	after := planPaid(&scratch, toSet(plan.keys))
	if after.count != plan.count {
		return nil, errorf(CodeConflict, "paid bids moved while removing them")
	}
	return []Payload{first, after.payload(outcome, &scratch)}, nil
}
