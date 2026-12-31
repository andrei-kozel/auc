package auction

import (
	"fmt"
	"slices"
)

// AI checks (M6, docs/architecture/m6-design.md). The domain keeps the result of each check
// and decides what it moves; finding the title and judging the rules happens outside
// (package aicheck). Results are keyed by inbox id and live beside the bids, not in them:
// events, undo and rollback copy bids, and none of them may bring an old result back.

// CheckState is how far a check is.
type CheckState string

const (
	CheckRunning     CheckState = "checking"
	CheckDone        CheckState = "done"
	CheckUnavailable CheckState = "unavailable" // no result; Reason says why
)

// CheckReason says why there is no result.
type CheckReason string

const (
	ReasonTimeout   CheckReason = "timeout"
	ReasonProvider  CheckReason = "provider"
	ReasonAllowance CheckReason = "allowance" // the plan's checks or the daily budget are used up
	ReasonNotFound  CheckReason = "notFound"  // no title recognised, or not in the catalogue
	ReasonRefused   CheckReason = "refused"
	ReasonOff       CheckReason = "off" // AI was turned off meanwhile
)

// CheckRoute is what the result means for the bid.
type CheckRoute string

const (
	RouteAdd      CheckRoute = "add"
	RouteReview   CheckRoute = "review"
	RouteRejected CheckRoute = "rejected" // suggested for a refund
	RouteLinks    CheckRoute = "links"    // no rules: the auto-add setting decides
)

// Limits of one check.
const (
	MaxCheckCandidates = 3
	MaxCheckVerdicts   = 20
	maxCheckText       = 200 // a rule's text
	maxCheckValue      = 40
)

// CheckItem is a catalogue title (never text from a model or a viewer, rule A3).
type CheckItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Type  string `json:"type"` // games | movies | series | anime
	Year  int    `json:"year,omitempty"`
	Links []Link `json:"links,omitempty"`
	// Exclusive is ExclusivePlayStation, ExclusiveXbox or "" (other platforms too, or unknown).
	Exclusive string `json:"exclusive,omitempty"`
}

// Console families a game can be exclusive to; the board shows their logo.
const (
	ExclusivePlayStation = "playstation"
	ExclusiveXbox        = "xbox"
)

// CheckVerdict is the answer to one of the streamer's rules.
type CheckVerdict struct {
	RuleID   string `json:"ruleId"`
	Text     string `json:"text"`
	Hard     bool   `json:"hard,omitempty"`
	Result   string `json:"result"`             // pass | partly | fail | unknown
	Estimate bool   `json:"estimate,omitempty"` // from the model's knowledge, not a catalogue fact
	Value    string `json:"value,omitempty"`    // what it rests on, e.g. "about 40 h"
}

// BidCheck is the AI result of one bid (Bid.CheckKey).
type BidCheck struct {
	State CheckState `json:"state"`
	// Run is the seq of the event that started the check. A result for another run is late
	// and dropped.
	Run int64 `json:"run"`
	// Recheck: a person started it. Its result changes what the card shows and nothing else.
	Recheck    bool           `json:"recheck,omitempty"`
	Reason     CheckReason    `json:"reason,omitempty"`
	Route      CheckRoute     `json:"route,omitempty"`
	Score      int            `json:"score,omitempty"`    // 1..10, 0 = none
	Override   int            `json:"override,omitempty"` // a person's score, 0 = none
	Item       *CheckItem     `json:"item,omitempty"`
	Candidates []CheckItem    `json:"candidates,omitempty"`
	Verdicts   []CheckVerdict `json:"verdicts,omitempty"`
	RulesHash  string         `json:"rulesHash,omitempty"` // the rules it was judged by
}

func (c BidCheck) clone() BidCheck {
	if c.Item != nil {
		it := c.Item.clone()
		c.Item = &it
	}
	if c.Candidates != nil {
		out := make([]CheckItem, len(c.Candidates))
		for i, it := range c.Candidates {
			out[i] = it.clone()
		}
		c.Candidates = out
	}
	c.Verdicts = slices.Clone(c.Verdicts)
	return c
}

func (i CheckItem) clone() CheckItem {
	i.Links = slices.Clone(i.Links)
	return i
}

func cloneCheck(c *BidCheck) *BidCheck {
	if c == nil {
		return nil
	}
	out := c.clone()
	return &out
}

// left is c as it comes back when its bid does: nobody waits for the result of a check that ran
// while the bid was gone.
func (c BidCheck) left() BidCheck {
	if c.State == CheckRunning {
		return BidCheck{State: CheckUnavailable, Reason: ReasonTimeout, Run: c.Run}
	}
	return c.clone()
}

// title returns the item of the check with that id.
func (c BidCheck) title(id string) (CheckItem, bool) {
	if c.Item != nil && c.Item.ID == id {
		return c.Item.clone(), true
	}
	for _, it := range c.Candidates {
		if it.ID == id {
			return it.clone(), true
		}
	}
	return CheckItem{}, false
}

// firm reports whether a rejection is certain enough to refund without a person: a catalogue
// fact broke a hard rule, or no verdict is an estimate.
func (c BidCheck) firm() bool {
	estimate := false
	for _, v := range c.Verdicts {
		if v.Hard && v.Result == "fail" && !v.Estimate {
			return true
		}
		estimate = estimate || (v.Estimate && v.Result != "unknown")
	}
	return len(c.Verdicts) > 0 && !estimate
}

// CheckSupported reports whether AI can check bids of an auction type.
func CheckSupported(auctionType string) bool {
	switch auctionType {
	case "games", "movies", "series", "anime":
		return true
	}
	return false
}

// validate checks a result the engine hands in.
func (c BidCheck) validate() error {
	bad := func(format string, args ...any) error {
		return errorf(CodeInvalid, "check result: %s", fmt.Sprintf(format, args...))
	}
	switch c.State {
	case CheckUnavailable:
		if c.Reason == "" {
			return bad("no reason")
		}
	case CheckDone:
		switch c.Route {
		case RouteReview:
		case RouteAdd, RouteRejected, RouteLinks:
			if c.Item == nil {
				return bad("%s without a title", c.Route)
			}
		default:
			return bad("unknown route %q", c.Route)
		}
	default:
		return bad("state %q", c.State)
	}
	if c.Score < 0 || c.Score > 10 || c.Override != 0 {
		return bad("score %d, override %d", c.Score, c.Override)
	}
	if len(c.Candidates) > MaxCheckCandidates || len(c.Verdicts) > MaxCheckVerdicts {
		return bad("%d candidates, %d verdicts", len(c.Candidates), len(c.Verdicts))
	}
	items := c.Candidates
	if c.Item != nil {
		items = append(slices.Clone(items), *c.Item)
	}
	for _, it := range items {
		if it.ID == "" || !CheckSupported(it.Type) {
			return bad("title %q of type %q", it.ID, it.Type)
		}
		if it.Exclusive != "" && (it.Type != "games" || it.Exclusive != ExclusivePlayStation && it.Exclusive != ExclusiveXbox) {
			return bad("%s of type %q is exclusive to %q", it.ID, it.Type, it.Exclusive)
		}
		if name, err := CleanText("title", it.Title, MaxLotNameLength); err != nil || name != it.Title {
			return bad("title of %s", it.ID)
		}
		if _, err := cleanLinks(it.Links); err != nil {
			return bad("links of %s: %v", it.ID, err)
		}
	}
	for _, v := range c.Verdicts {
		if v.RuleID == "" || len([]rune(v.Text)) > maxCheckText || len([]rune(v.Value)) > maxCheckValue {
			return bad("verdict for rule %q", v.RuleID)
		}
	}
	return nil
}

// AIIntake is the part of the intake rules about AI checks; the zero value is off.
type AIIntake struct {
	On         bool  // the streamer turned it on, the plan has it and a provider is configured
	MinAmount  int64 // smaller bids are not checked
	AutoRefund bool  // refund firm rejections without a person (rule A6)
	Version    int   // of the settings, recorded with an automatic refund
}

// applies reports whether AI checks a bid of amount with message in an auction of that type.
func (r AIIntake) applies(auctionType string, amount int64, message string) bool {
	return r.On && CheckSupported(auctionType) && amount >= r.MinAmount && CleanIncomingMessage(message) != ""
}

// checksBid reports whether AI checks an incoming bid (m6-design §3 step 1).
func (r IntakeRules) checksBid(auctionType string, in IncomingBid) bool {
	return r.NameFrom != NameFromUsername && r.AI.applies(auctionType, in.Amount, in.Message)
}

// CheckRequest asks the engine to run a check: Decision.Checks, written in the commit
// transaction.
type CheckRequest struct {
	InboxID string // Bid.CheckKey; so in every event and job of a check
	Run     int64
	ItemID  string // a title a person chose; "" = find it
}

func checkRequests(events []Event) []CheckRequest {
	var out []CheckRequest
	for _, e := range events {
		switch p := e.Payload.(type) {
		case BidQueued:
			if p.Checking {
				out = append(out, CheckRequest{InboxID: p.Bid.CheckKey(), Run: e.Seq})
			}
		case CheckStarted:
			r := CheckRequest{InboxID: p.InboxID, Run: e.Seq}
			if p.Item != nil {
				r.ItemID = p.Item.ID
			}
			out = append(out, r)
		}
	}
	return out
}

// --- events -----------------------------------------------------------------------------

// CheckStarted: a person asked for a new check, of the title Item if they chose one. From is
// the result it replaces; undoing it brings that back.
type CheckStarted struct {
	InboxID string     `json:"inboxId"`
	From    *BidCheck  `json:"from,omitempty"`
	Item    *CheckItem `json:"item,omitempty"`
}

// BidChecked records the result of a check. It is a fact: it cannot be undone and does not
// stand in the way of undoing other events. RefundVersion is set when the streamer's setting
// of that version refunds the bid in the same command.
type BidChecked struct {
	InboxID       string   `json:"inboxId"`
	Check         BidCheck `json:"check"`
	RefundVersion int      `json:"refundVersion,omitempty"`
}

// CheckChanged replaces a result: a person's score, or the undo of one or of a CheckStarted.
// A nil side means no check.
type CheckChanged struct {
	InboxID string    `json:"inboxId"`
	From    *BidCheck `json:"from,omitempty"`
	To      *BidCheck `json:"to,omitempty"`
}

func (CheckStarted) EventType() EventType { return EventCheckStarted }
func (BidChecked) EventType() EventType   { return EventBidChecked }
func (CheckChanged) EventType() EventType { return EventCheckChanged }

func (p CheckStarted) Touches() []EntityRef { return []EntityRef{checkRef(p.InboxID)} }
func (p BidChecked) Touches() []EntityRef   { return []EntityRef{checkRef(p.InboxID)} }
func (p CheckChanged) Touches() []EntityRef { return []EntityRef{checkRef(p.InboxID)} }

func checkRef(inboxID string) EntityRef { return EntityRef{EntityCheck, inboxID} }

// setCheck stores the check of a bid that is in the auction; nil removes it.
func (a *Auction) setCheck(inboxID string, c *BidCheck) error {
	if c == nil {
		delete(a.Checks, inboxID)
		if len(a.Checks) == 0 {
			a.Checks = nil // as in a state that never had one
		}
		return nil
	}
	if !a.hasChecked(inboxID) {
		return errorf(CodeConflict, "no bid of %s to check", inboxID)
	}
	if a.Checks == nil {
		a.Checks = map[string]BidCheck{}
	}
	a.Checks[inboxID] = c.clone()
	return nil
}

// hasChecked reports whether a bid with that check key is in the auction.
func (a *Auction) hasChecked(key string) bool {
	in := func(b Bid) bool { return b.CheckKey() == key }
	return key != "" && (slices.ContainsFunc(a.Pending, in) ||
		slices.ContainsFunc(a.Lots, func(l Lot) bool { return slices.ContainsFunc(l.Bids, in) }))
}

// dropChecks removes those of the checks that have no bid left.
func (a *Auction) dropChecks(keys ...string) {
	gone := map[string]bool{}
	for _, k := range keys {
		if _, ok := a.Checks[k]; ok {
			gone[k] = true
		}
	}
	if len(gone) == 0 {
		return
	}
	for _, list := range append(lotBidLists(a.Lots), a.Pending) {
		for _, b := range list {
			delete(gone, b.CheckKey())
		}
	}
	for k := range gone {
		_ = a.setCheck(k, nil)
	}
}

// checkOf returns a copy of the check of b, or nil.
func (a *Auction) checkOf(b Bid) *BidCheck {
	if c, ok := a.Checks[b.CheckKey()]; ok {
		return cloneCheck(&c)
	}
	return nil
}

// --- commands ---------------------------------------------------------------------------

// applyCheck hands in the result of a check (internal; ApplyCheckCommand).
type applyCheck struct {
	InboxID string
	Run     int64
	Check   BidCheck
	Guess   *CheckGuess
}

// restoreCheck is the inverse of CheckStarted and CheckChanged.
type restoreCheck struct {
	InboxID string
	To      *BidCheck
}

func (applyCheck) permission() Permission      { return 0 } // ActorAI
func (restoreCheck) permission() Permission    { return PermReviewAI }
func (ChooseCheckItem) permission() Permission { return PermReviewAI }
func (OverrideCheck) permission() Permission   { return PermReviewAI }
func (RecheckBid) permission() Permission      { return PermReviewAI }

// ApplyCheckCommand is the internal command that hands in the result of the check that run
// started (permission 0, run as ActorAI). It yields no events when the payment
// is gone, the check is finished or another run took its place.
// guess is the title AI read in the message when the catalogue does not have it, or nil.
func ApplyCheckCommand(key string, run int64, c BidCheck, guess *CheckGuess) Command {
	return applyCheck{InboxID: key, Run: run, Check: c, Guess: guess}
}

func decideApplyCheck(s *Auction, c applyCheck, ctx DecideContext) ([]Payload, error) {
	if err := c.Check.validate(); err != nil {
		return nil, err
	}
	if g := c.Guess; g != nil {
		if name, err := CleanText("title", g.Title, MaxLotNameLength); err != nil || name != g.Title || !CheckSupported(g.Type) {
			return nil, errorf(CodeInvalid, "check result: guess of type %q", g.Type)
		}
	}
	cur, ok := s.Checks[c.InboxID]
	if !ok || cur.State != CheckRunning || cur.Run != c.Run {
		return nil, nil
	}
	res := c.Check.clone()
	res.Run, res.Recheck = cur.Run, cur.Recheck
	if len(res.Candidates) == 0 {
		res.Candidates = cur.clone().Candidates // a chosen title keeps the list it was chosen from
	}
	checked := BidChecked{InboxID: c.InboxID, Check: res}
	// Only the first check acts, and only on the whole payment waiting in the queue: a person
	// who placed, split or removed it has decided already, and one who typed a bid in places it.
	j := s.PendingIndex(c.InboxID)
	if res.Recheck || j < 0 || !isPaid(s.Pending[j]) || res.State != CheckDone || !ctx.Intake.AI.On || gameOn(s) {
		return []Payload{checked}, nil
	}
	bid := s.Pending[j]
	join, create := false, false
	switch res.Route {
	case RouteAdd:
		join, create = true, true
	case RouteLinks:
		join = ctx.Intake.AutoAdd == AutoAddAlways || ctx.Intake.AutoAdd == AutoAddWhenMatches
		create = ctx.Intake.AutoAdd == AutoAddAlways
	case RouteRejected:
		if ctx.Intake.AI.AutoRefund && res.firm() && Refundable(bid.Source) {
			checked.RefundVersion = ctx.Intake.AI.Version
			plan := planPaid(s, map[string]bool{redemptionKey(bid): true})
			return []Payload{checked, plan.payload(PaidOutcomeRefund, s)}, nil
		}
	}
	if !join {
		return []Payload{checked}, nil
	}
	lot, found, nameTaken := s.lotOf(*res.Item)
	from := BidLocation{Index: j}
	if found {
		if _, ok := addAmount(lot.Total, bid.Amount); !ok {
			return []Payload{checked}, nil // the lot is full: the bid waits
		}
		return []Payload{checked, BidMoved{
			BidID: bid.ID, From: from, To: BidLocation{LotID: lot.ID, Index: len(lot.Bids)}, PlacedByTo: "auto",
		}}, nil
	}
	if !create || checkLotCap(s, ctx, 1) != nil {
		return []Payload{checked}, nil
	}
	name := res.Item.Title
	if nameTaken && res.Item.Year > 0 {
		if n, err := CleanText("name", fmt.Sprintf("%s (%d)", name, res.Item.Year), MaxLotNameLength); err == nil {
			name = n
		}
	}
	added := Lot{ID: ctx.NewID(), Number: s.NextLotNumber, Name: name, Bids: []Bid{}}
	added.setItem(*res.Item)
	return []Payload{checked,
		LotAdded{Lot: added, Index: len(s.Lots)},
		BidMoved{BidID: bid.ID, From: from, To: BidLocation{LotID: added.ID}, PlacedByTo: "auto"},
	}, nil
}

// setItem makes l the lot of a catalogue title, keeping its name.
func (l *Lot) setItem(it CheckItem) {
	l.ItemID, l.Type, l.Links, l.Exclusive = it.ID, it.Type, slices.Clone(it.Links), it.Exclusive
}

// lotOf finds the lot of a title: the same item, else a shared link, else the same name.
// A lot with that name that is another item (a remake) does not count; nameTaken reports it.
func (a *Auction) lotOf(it CheckItem) (lot Lot, found, nameTaken bool) {
	for _, l := range a.Lots {
		if l.ItemID == it.ID {
			return l, true, false
		}
	}
	for _, l := range a.Lots {
		if l.ItemID == "" && slices.ContainsFunc(l.Links, func(k Link) bool { return slices.Contains(it.Links, k) }) {
			return l, true, false
		}
	}
	key := LotNameKey(it.Title)
	for _, l := range a.Lots {
		if LotNameKey(l.Name) != key {
			continue
		}
		if l.ItemID == "" {
			return l, true, false
		}
		nameTaken = true
	}
	return Lot{}, false, nameTaken
}

// reviewable returns the check key and check of a queued bid a person acts on. The check
// is nil when there was none.
func reviewable(s *Auction, bidID string) (string, *BidCheck, error) {
	j := s.PendingIndex(bidID)
	if j < 0 {
		return "", nil, errorf(CodeNotFound, "pending bid %s", bidID)
	}
	id := s.Pending[j].CheckKey()
	c, ok := s.Checks[id]
	if !ok {
		return id, nil, nil
	}
	if c.State == CheckRunning {
		return "", nil, errorf(CodeConflict, "bid %s is being checked", bidID)
	}
	return id, cloneCheck(&c), nil
}

func checksOn(s *Auction, ctx DecideContext) error {
	if !ctx.Intake.AI.On || !CheckSupported(s.Type) {
		return errorf(CodeConflict, "AI checks are off for this auction")
	}
	return nil
}

func decideRecheck(s *Auction, c RecheckBid, ctx DecideContext) ([]Payload, error) {
	id, cur, err := reviewable(s, c.BidID)
	if err != nil {
		return nil, err
	}
	if err := checksOn(s, ctx); err != nil {
		return nil, err
	}
	return []Payload{CheckStarted{InboxID: id, From: cur}}, nil
}

func decideChooseItem(s *Auction, c ChooseCheckItem, ctx DecideContext) ([]Payload, error) {
	id, cur, err := reviewable(s, c.BidID)
	if err != nil {
		return nil, err
	}
	if cur == nil {
		return nil, errorf(CodeNotFound, "bid %s has no check", c.BidID)
	}
	it, ok := cur.title(c.ItemID)
	if !ok {
		return nil, errorf(CodeNotFound, "title %s is not among the candidates", quote(c.ItemID))
	}
	if err := checksOn(s, ctx); err != nil {
		return nil, err
	}
	return []Payload{CheckStarted{InboxID: id, From: cur, Item: &it}}, nil
}

func decideOverrideCheck(s *Auction, c OverrideCheck) ([]Payload, error) {
	if c.Score < 1 || c.Score > 10 {
		return nil, errorf(CodeInvalid, "the score must be 1..10")
	}
	id, cur, err := reviewable(s, c.BidID)
	if err != nil {
		return nil, err
	}
	if cur == nil || cur.State != CheckDone {
		return nil, errorf(CodeConflict, "bid %s has no result", c.BidID)
	}
	if cur.Override == c.Score {
		return nil, nil
	}
	to := cur.clone()
	to.Override = c.Score
	return []Payload{CheckChanged{InboxID: id, From: cur, To: &to}}, nil
}

func decideRestoreCheck(s *Auction, c restoreCheck) ([]Payload, error) {
	if !s.hasChecked(c.InboxID) {
		return nil, errorf(CodeConflict, "the bid of %s is gone", c.InboxID)
	}
	p := CheckChanged{InboxID: c.InboxID, To: cloneCheck(c.To)}
	if cur, ok := s.Checks[c.InboxID]; ok {
		p.From = cloneCheck(&cur)
	}
	return []Payload{p}, nil
}

// checkChecks: every check belongs to a payment in the auction and has a known state, and a
// bid that is being checked names the run.
func checkChecks(s Auction) error {
	if len(s.Checks) == 0 {
		return nil
	}
	have := map[string]bool{}
	for _, list := range append(lotBidLists(s.Lots), s.Pending) {
		for _, b := range list {
			have[b.CheckKey()] = true
		}
	}
	for id, c := range s.Checks {
		switch {
		case id == "" || !have[id]:
			return fmt.Errorf("check of %q has no bid", id)
		case c.State != CheckRunning && c.State != CheckDone && c.State != CheckUnavailable:
			return fmt.Errorf("check of %s has state %q", id, c.State)
		case c.Run <= 0:
			return fmt.Errorf("check of %s has run %d", id, c.Run)
		}
	}
	return nil
}

// describeCheck is the log value of a check; nil when there is none.
func describeCheck(c *BidCheck) any {
	if c == nil {
		return nil
	}
	v := ChangeCheck{State: c.State, Reason: c.Reason, Route: c.Route, Score: c.Score}
	if c.Override != 0 {
		v.Score, v.Person = c.Override, true
	}
	if c.Item != nil {
		v.Title = c.Item.Title
	}
	return v
}
