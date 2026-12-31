package auction

import "time"

// DecideContext carries everything Decide needs from outside the domain: the clock, the
// actor, the plan, the streamer's timer and wheel rules, the event tail (for undo), an id
// generator (UUIDv7 in production, a counter in tests) and a random source (crypto/rand in
// production, a seeded generator in tests; m2-design W1).
type DecideContext struct {
	Now                time.Time
	Actor              Actor
	Entitlements       Entitlements
	Rules              TimerRules  // the streamer's timer settings
	Wheel              WheelRules  // the streamer's wheel settings (zero value = defaults)
	Intake             IntakeRules // the streamer's rules for incoming paid bids (zero value = never/message)
	ActorParticipantID string      // manual participant of Actor ("user:<id>"), for manual bids
	Log                []Event     // in-memory tail in seq order (read-only), used by undo
	NewID              func() string
	// Random returns a uniform value in [0, n) (see RandomFrom). Only wheel.spin calls it,
	// after every check passed; what it drew is recorded in the event, never re-drawn.
	Random func(n int64) (int64, error)
}

// normalized strips the monotonic clock reading and the location from Now and truncates it
// to microseconds (Postgres precision), so a state rebuilt from stored events is identical
// to the live one.
func (c DecideContext) normalized() DecideContext {
	c.Now = c.Now.UTC().Truncate(time.Microsecond)
	return c
}

// TimerRules are the streamer's timer settings (m1-design §8.1); a disabled rule is 0.
type TimerRules struct {
	InitialMs              int64
	ExtendOnNewLotMs       int64 // 0 = off
	ExtendOnLeaderChangeMs int64 // 0 = off
	ExtendOnBidMs          int64 // 0 = off
	SkipAboveMs            int64 // 0 = never skip
}

func (r TimerRules) initialMs() int64 {
	if r.InitialMs <= 0 || r.InitialMs > MaxTimerMs {
		return DefaultInitialTimerMs
	}
	return r.InitialMs
}

// Decision is everything one command produces. The engine persists all of it in one
// transaction.
type Decision struct {
	Events   []Event
	Texts    []BidText  // to bid_texts in the same transaction
	Autosave []SavedLot // non-nil: overwrite the streamer's autosave slot in the same tx
	// Redemptions are the inbox rows whose provider status the commit asks for (refund →
	// canceled, remove without refund → fulfilled), written in the same tx (m3-design §4.3).
	Redemptions []RedemptionRequest
	// Checks are the AI checks these events start; their jobs are written in the same tx
	// (m6-design §3).
	Checks []CheckRequest
	// Tickets are the changes of verifiable random tickets, written in the same tx.
	Tickets []TicketUpdate
}

// DecideCommand validates cmd against s and returns what it produces, with events numbered
// from s.Seq+1. It never changes s. An empty Decision with a nil error means "nothing to do"
// (for example renaming a lot to its current name). Undo is handled here (via DecideUndo
// over ctx.Log), and auto-extend events are appended here (m1-design §2.7).
func DecideCommand(s Auction, cmd Command, ctx DecideContext) (Decision, error) {
	ctx = ctx.normalized()
	if cmd == nil {
		return Decision{}, errorf(CodeInvalid, "no command")
	}
	if s.Status == StatusLive && ctx.Now.IsZero() {
		// A caller bug: events would carry no time, and a timer or end would fail Check.
		return Decision{}, errorf(CodeInvalid, "the decide context has no time")
	}
	if u, ok := cmd.(Undo); ok {
		return decideUndoCommand(s, u, ctx)
	}
	events, err := decide(s, cmd, ctx, true)
	if err != nil {
		return Decision{}, err
	}
	if rb, ok := cmd.(refundBids); ok {
		// A refund of bids that are gone still settles the redemptions (m3-design §4.3).
		return Decision{Events: events, Redemptions: refundRedemptions(rb, events)}, nil
	}
	if len(events) == 0 {
		return Decision{}, nil
	}
	d := Decision{
		Events: events, Texts: textsOf(cmd, events, ctx), Autosave: autosaveOf(s, cmd),
		Redemptions: redemptionsOf(events), Checks: checkRequests(events), Tickets: ticketUpdates(&s, events),
	}
	if ext, ok := autoExtend(s, cmd, events, ctx); ok {
		d.Events = append(d.Events, ext)
	}
	return d, nil
}

// Decide is DecideCommand without texts and autosave, kept for tests and callers that only
// need the events.
func Decide(s Auction, cmd Command, ctx DecideContext) ([]Event, error) {
	d, err := DecideCommand(s, cmd, ctx)
	return d.Events, err
}

func decideUndoCommand(s Auction, u Undo, ctx DecideContext) (Decision, error) {
	if s.Status != StatusLive { // first, like every other command (M1 review L25)
		return Decision{}, errorf(CodeEnded, "auction %s is %s", s.ID, s.Status)
	}
	if len(u.Seqs) == 0 || len(u.Seqs) > MaxUndoTargets {
		return Decision{}, errorf(CodeInvalid, "undo needs 1..%d seqs", MaxUndoTargets)
	}
	events, err := DecideUndo(s, ctx.Log, u.Seqs, ctx)
	if err != nil {
		return Decision{}, err
	}
	return Decision{Events: events}, nil
}

func decide(s Auction, cmd Command, ctx DecideContext, checkPermission bool) ([]Event, error) {
	if cmd == nil {
		return nil, errorf(CodeInvalid, "no command")
	}
	if _, ok := cmd.(expireTimer); ok {
		ctx.Actor = Actor{Kind: ActorSystem}
		if s.Status != StatusLive {
			return nil, nil // a late timer fire after the end is not an error
		}
	}
	if s.Status != StatusLive {
		return nil, errorf(CodeEnded, "auction %s is %s", s.ID, s.Status)
	}
	if checkPermission && !ctx.Actor.Permissions.Has(cmd.permission()) {
		return nil, errorf(CodeForbidden, "%s needs the permissions %s", commandName(cmd), cmd.permission()&^ctx.Actor.Permissions)
	}
	payloads, err := decidePayloads(&s, cmd, ctx)
	if err != nil || len(payloads) == 0 {
		return nil, err
	}
	events := make([]Event, len(payloads))
	for i, p := range payloads {
		ectx := ctx
		if p.EventType() == EventTimerEnded {
			ectx.Actor = Actor{Kind: ActorSystem} // the deadline ended it, whoever was acting
		}
		events[i] = newEvent(s.Seq+int64(i)+1, p, ectx)
	}
	return events, nil
}

func newEvent(seq int64, p Payload, ctx DecideContext) Event {
	return Event{
		Seq: seq, Type: p.EventType(), V: payloadVersion(p.EventType()),
		At: ctx.Now, Actor: ctx.Actor.recorded(), Payload: p,
	}
}

// decidePayloads validates cmd against s (read-only) and returns the payloads in order.
func decidePayloads(s *Auction, cmd Command, ctx DecideContext) ([]Payload, error) {
	switch c := cmd.(type) {
	// lots (M1-02)
	case AddLot:
		return decideAddLot(s, c, ctx)
	case RenameLot:
		return decideRenameLot(s, c)
	case DeleteLot:
		return decideDeleteLot(s, c, ctx)
	case AddCost:
		return decideAddCost(s, c, ctx)
	case SetLotAmount:
		return decideSetLotAmount(s, c, ctx)
	case PinLot:
		return decidePinLot(s, c)
	case RemoveBid:
		return decideRemoveBid(s, c, ctx)
	// pending queue (M1-02)
	case AddPendingBid:
		return decideAddPendingBid(s, c, ctx)
	case PlacePendingBid:
		return decidePlacePendingBid(s, c, ctx)
	case CreateLotFromBid:
		return decideCreateLotFromBid(s, c, ctx)
	case DeletePendingBid:
		return decideDeletePendingBid(s, c, ctx)
	// timer (M1-03)
	case StartTimer, PauseTimer, ResetTimer, AddTime, SetTime, expireTimer, restoreTimer:
		return decideTimer(s, c, ctx)
	// split and merge (M1-06)
	case SplitBid:
		return decideSplitBid(s, c, ctx)
	case MergeLots:
		return decideMergeLots(s, c, ctx)
	// lock (M1-07)
	case LockLot:
		return decideLockLot(s, c, CodeInvalid)
	// end (M1-08)
	case EndAuction:
		return decideEndAuction(s, c, ctx)
	// auction settings (M1-09)
	case RenameAuction:
		return decideRenameAuction(s, c)
	case SetAuctionType:
		return decideSetAuctionType(s, c)
	// clear, load, import (M1-10)
	case ClearLots:
		return decideClearLots(s, c, ctx)
	case ReplaceLots:
		return decideReplaceLots(s, c, ctx)
	// wheel (M2)
	case WheelSpin:
		return decideWheelSpin(s, c, ctx)
	case WheelConfirm:
		return decideWheelConfirm(s, c, ctx)
	case WheelStart:
		return decideWheelStart(s, c, ctx)
	case WheelCancel:
		return decideWheelCancel(s)
	case WheelExclude:
		return decideWheelExclude(s, c)
	case WheelSeal:
		return decideWheelSeal(s, ctx)
	// rollback (M4)
	case Rollback:
		return decideRollback(s, c, ctx)
	// paid bids (M3)
	case receiveBid:
		return decideReceiveBid(s, c, ctx)
	case refundBids:
		return decideRefundBids(s, c)
	case twitchCanceled:
		return decideTwitchCanceled(s, c)

	// AI checks (M6)
	case applyCheck:
		return decideApplyCheck(s, c, ctx)
	case ChooseCheckItem:
		return decideChooseItem(s, c, ctx)
	case OverrideCheck:
		return decideOverrideCheck(s, c)
	case RecheckBid:
		return decideRecheck(s, c, ctx)

	// inverses (undo only)
	case restoreCheck:
		return decideRestoreCheck(s, c)
	case restoreLot:
		return decideRestoreLot(s, c, ctx)
	case placeBidAt:
		return decidePlaceBidAt(s, c, ctx)
	case requeueBid:
		return decideRequeueBid(s, c, ctx)
	case removeQueued:
		return decideRemoveQueued(s, c)
	case moveBid:
		return decideMoveBid(s, c)
	case restoreLock:
		if s.LotIndex(c.LotID) < 0 {
			return nil, errorf(CodeConflict, "lot %s no longer exists", c.LotID)
		}
		return decideLockLot(s, LockLot{LotID: c.LotID, LockedBP: c.LockedBP}, CodeConflict)
	case unsplit:
		return decideUnsplit(s, c)
	case unmerge:
		return decideUnmerge(s, c, ctx)
	case replaceLots:
		return decideReplaceLotsInverse(s, c, ctx)
	case unrollback:
		return decideUnrollback(s, c)
	}
	return nil, errorf(CodeInvalid, "unknown command")
}

// --- lots ---------------------------------------------------------------------------------

func decideAddLot(s *Auction, c AddLot, ctx DecideContext) ([]Payload, error) {
	name, err := CleanText("name", c.Name, MaxLotNameLength)
	if err != nil {
		return nil, err
	}
	if err := checkAmount(c.Amount, 0); err != nil {
		return nil, err
	}
	if err := checkLotCap(s, ctx, 1); err != nil {
		return nil, err
	}
	if c.Amount > 0 {
		if err := checkManualBid(s, ctx); err != nil {
			return nil, err
		}
	}
	// Ids are drawn only after every check has passed (M0 review).
	lot := Lot{ID: ctx.NewID(), Number: s.NextLotNumber, Name: name, Type: s.Type, Bids: []Bid{}}
	out := []Payload{LotAdded{Lot: lot, Index: len(s.Lots)}}
	if c.Amount > 0 {
		out = append(out, BidPlaced{LotID: lot.ID, Bid: newManualBid(ctx, c.Amount)})
	}
	return out, nil
}

func decideRenameLot(s *Auction, c RenameLot) ([]Payload, error) {
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	name, err := CleanText("name", c.Name, MaxLotNameLength)
	if err != nil {
		return nil, err
	}
	if name == lot.Name {
		return nil, nil
	}
	return []Payload{LotRenamed{LotID: lot.ID, From: lot.Name, To: name}}, nil
}

func decideDeleteLot(s *Auction, c DeleteLot, ctx DecideContext) ([]Payload, error) {
	if err := checkPaidChoice(c.PaidBids); err != nil {
		return nil, err
	}
	i := s.LotIndex(c.LotID)
	if i < 0 {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	plan, outcome, err := paidInLots(s, map[string]bool{c.LotID: true}, c.PaidBids, ctx)
	if err != nil {
		return nil, err
	}
	lot := s.Lots[i].clone()
	p := LotDeleted{Lot: lot, Index: i}
	p.ReturnedBidIDs, p.DiscardedBidIDs = splitReturned(lot.Bids, nil, nil)
	if plan.empty() {
		return []Payload{p}, nil
	}
	p.PaidRemoved = true
	return withPaidRemoved(s, p, plan, outcome, ctx)
}

// splitReturned appends the ids of bids that return to the queue and of bids that are
// discarded when their lot goes away.
func splitReturned(bids []Bid, returned, discarded []string) ([]string, []string) {
	for _, b := range bids {
		if b.returnsToQueue() {
			returned = append(returned, b.ID)
		} else {
			discarded = append(discarded, b.ID)
		}
	}
	return returned, discarded
}

func decideAddCost(s *Auction, c AddCost, ctx DecideContext) ([]Payload, error) {
	if err := checkAmount(c.Amount, 1); err != nil {
		return nil, err
	}
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	if _, ok := addAmount(lot.Total, c.Amount); !ok {
		return nil, errorf(CodeInvalid, "lot %s total would overflow", c.LotID)
	}
	if err := checkManualBid(s, ctx); err != nil {
		return nil, err
	}
	return withUnlock(lot, BidPlaced{LotID: lot.ID, Bid: newManualBid(ctx, c.Amount)}), nil
}

// withUnlock appends the unlock that a manual amount edit of a locked lot implies (SPEC).
func withUnlock(lot Lot, p Payload) []Payload {
	out := []Payload{p}
	if lot.LockedBP != nil {
		out = append(out, LotLockChanged{LotID: lot.ID, FromBP: cloneBP(lot.LockedBP)})
	}
	return out
}

func decideRemoveBid(s *Auction, c RemoveBid, ctx DecideContext) ([]Payload, error) {
	if err := checkPaidChoice(c.PaidBids); err != nil {
		return nil, err
	}
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeNotFound, "lot %s", c.LotID)
	}
	j := bidIndex(lot.Bids, c.BidID)
	if j < 0 {
		return nil, errorf(CodeNotFound, "bid %s in lot %s", c.BidID, c.LotID)
	}
	if isPaid(lot.Bids[j]) {
		return decidePaidSingle(s, lot.Bids[j], c.PaidBids, ctx)
	}
	if t, ok := subAmount(lot.Total, lot.Bids[j].Amount); !ok || t < 0 {
		return nil, errorf(CodeConflict, "removing bid %s would make lot %s negative", c.BidID, c.LotID)
	}
	return []Payload{BidRemoved{LotID: lot.ID, Bid: cloneBid(lot.Bids[j]), Index: j, Check: s.checkOf(lot.Bids[j])}}, nil
}

func decideRestoreLot(s *Auction, c restoreLot, ctx DecideContext) ([]Payload, error) {
	if s.LotIndex(c.Lot.ID) >= 0 {
		return nil, errorf(CodeConflict, "lot %s already exists", c.Lot.ID)
	}
	where := s.bidLocations()
	returned := toSet(c.Returned)
	for _, b := range c.Lot.Bids {
		if returned[b.ID] {
			if where[b.ID] != pendingWhere {
				return nil, errorf(CodeConflict, "bid %s is no longer pending", b.ID)
			}
		} else if where[b.ID] != "" {
			return nil, errorf(CodeConflict, "bid %s exists again", b.ID)
		}
	}
	if err := checkLockSum(CodeConflict, lockSum(s, nil, c.Lot.LockedBP)); err != nil {
		return nil, err
	}
	return []Payload{LotRestored{Lot: c.Lot.clone(), Index: c.Index}}, nil
}

func decidePlaceBidAt(s *Auction, c placeBidAt, ctx DecideContext) ([]Payload, error) {
	lot, ok := s.Lot(c.LotID)
	if !ok {
		return nil, errorf(CodeConflict, "lot %s no longer exists", c.LotID) // an inverse: the state moved on
	}
	if _, where := s.findBid(c.Bid.ID); where != "" {
		return nil, errorf(CodeConflict, "bid %s already placed", c.Bid.ID)
	}
	total, ok := addAmount(lot.Total, c.Bid.Amount)
	if !ok {
		return nil, errorf(CodeInvalid, "lot %s total would overflow", c.LotID)
	}
	if total < 0 {
		return nil, errorf(CodeConflict, "putting bid %s back would make lot %s negative", c.Bid.ID, c.LotID)
	}
	p := BidPlaced{LotID: c.LotID, Bid: cloneBid(c.Bid), Position: &c.Index}
	if c.Check != nil && s.checkOf(c.Bid) == nil {
		back := c.Check.left()
		p.Check = &back
	}
	return []Payload{p}, nil
}

// --- helpers --------------------------------------------------------------------------------

// findBid returns the bid with the given id and where it is: a lot id, "pending", or "" when
// absent.
func (a *Auction) findBid(id string) (Bid, string) {
	if j := a.PendingIndex(id); j >= 0 {
		return a.Pending[j], pendingWhere
	}
	for _, l := range a.Lots {
		if j := bidIndex(l.Bids, id); j >= 0 {
			return l.Bids[j], l.ID
		}
	}
	return Bid{}, ""
}

const pendingWhere = "pending"

// hasBid reports whether a bid with the given id is in any lot or in the pending queue.
func (a *Auction) hasBid(id string) bool {
	_, where := a.findBid(id)
	return where != ""
}

// bidLocations maps every bid id to where it is (a lot id or "pending"), for checks over
// many bids at once.
func (a *Auction) bidLocations() map[string]string {
	out := make(map[string]string, a.BidCount)
	for _, l := range a.Lots {
		for _, b := range l.Bids {
			out[b.ID] = l.ID
		}
	}
	for _, b := range a.Pending {
		out[b.ID] = pendingWhere
	}
	return out
}

func checkAmount(amount, min int64) error {
	if amount < min || amount > MaxBidAmount {
		return errorf(CodeInvalid, "amount must be %d..%d", min, MaxBidAmount)
	}
	return nil
}

func checkBidCap(s *Auction, ctx DecideContext, added int) error {
	if limit := ctx.Entitlements.maxBids(); added > 0 && s.BidCount+added > limit {
		return limitError(LimitBids, "auction is at its limit of %d bids", limit)
	}
	return nil
}

func checkLotCap(s *Auction, ctx DecideContext, added int) error {
	if limit := ctx.Entitlements.maxLots(); added > 0 && len(s.Lots)+added > limit {
		return limitError(LimitLots, "auction is at its limit of %d lots", limit)
	}
	return nil
}

// lockSum is the sum of all locks of s, with the locks in override replacing theirs (nil
// value = unlocked), plus extra locks (lots about to be added).
func lockSum(s *Auction, override map[string]*int, extra ...*int) int {
	var sum int
	for _, l := range s.Lots {
		bp := l.LockedBP
		if v, ok := override[l.ID]; ok {
			bp = v
		}
		if bp != nil {
			sum += *bp
		}
	}
	for _, bp := range extra {
		if bp != nil {
			sum += *bp
		}
	}
	return sum
}

// checkLockSum enforces the lock rule (m1-design §2.2): all locks together stay below 100 %.
// code is CodeInvalid for a command and CodeConflict for an inverse that no longer fits.
func checkLockSum(code Code, sum int) error {
	if sum >= MaxBP {
		return errorf(code, "locked lots would hold %d.%02d%% (must stay below 100%%)", sum/100, sum%100)
	}
	return nil
}

func validBP(bp *int) bool { return bp == nil || (*bp >= 1 && *bp < MaxBP) }

func placedBy(ctx DecideContext) string {
	if ctx.Actor.ID == "" {
		return "auto"
	}
	return ctx.Actor.ID
}

// checkManualBid validates a new manual bid before any id is drawn for it.
func checkManualBid(s *Auction, ctx DecideContext) error {
	if ctx.ActorParticipantID == "" {
		return errorf(CodeInvalid, "a manual bid needs the actor's participant")
	}
	return checkBidCap(s, ctx, 1)
}

// newManualBid is a bid typed by the acting user, attributed to the user's own participant.
// checkManualBid must have accepted it.
func newManualBid(ctx DecideContext, amount int64) Bid {
	return Bid{
		ID:            ctx.NewID(),
		ParticipantID: ctx.ActorParticipantID,
		Amount:        amount,
		Source:        SourceManual,
		CreatedAt:     ctx.Now,
		PlacedBy:      placedBy(ctx),
	}
}
