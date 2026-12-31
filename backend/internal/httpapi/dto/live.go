package dto

import "time"

// Live auction state and the ops that keep a client copy of it current
// (docs/architecture/m1-design.md §6.3, §6.4). Privileged audience: the streamer (and
// moderators from M4). Clients never compute authoritative state; they apply ops in seq order.

// AuctionState is the full privileged state of one auction at Seq. It is sent in a WebSocket
// `snapshot` message, returned by GET /api/v1/auctions/{id} and carried by the `reset` op.
type AuctionState struct {
	Seq     int64       `json:"seq"`
	Auction AuctionMeta `json:"auction"`
	Timer   Timer       `json:"timer"`
	Lots    []Lot       `json:"lots"`    // server order
	Pending []Bid       `json:"pending"` // queue order (arrival); the display sort is client-side
	Limits  Limits      `json:"limits"`
	// Spin is the latest spin of the auction wheel (kept after the end), or null. A tab that
	// subscribes mid-spin plays it from the current progress. The `spin` op replaces it only
	// when a new spin is drawn; `spin.current` flips its current flag.
	Spin *Spin `json:"spin" tstype:"Spin | null,required"`
	// Game is the wheel game, until it is given up or a normal spin follows it, or null. Seal is
	// the seal of the next verifiable spin or game, or null. WheelOut are the lots taken off
	// the wheel.
	Game     *WheelGame `json:"game" tstype:"WheelGame | null,required"`
	Seal     *Seal      `json:"seal" tstype:"Seal | null,required"`
	WheelOut []string   `json:"wheelOut"`
	// Viewer is what the receiving user may do; Team is the streamer and the active
	// moderators (docs/architecture/m4-design.md §7.2). Snapshots and GET state carry both; the
	// `reset` op, shared by every subscriber, carries neither: the client keeps the ones it has.
	Viewer Viewer       `json:"viewer,omitzero"`
	Team   []TeamMember `json:"team,omitempty"`
	// Hidden: the streamer hid the auction from the public page (PUT …/visibility,
	// m5-design §3.2). Set by GET /api/v1/auctions/{id} only; WebSocket snapshots and ops
	// never carry it (the client keeps the value from GET or from its own PUT). Omitted when
	// false.
	Hidden bool `json:"hidden,omitempty"`
}

// AuctionMeta is the auction's own fields (the `auction` op replaces them).
type AuctionMeta struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Type      string     `json:"type"`      // games|movies|series|anime|videos|other|custom:<id>
	TypeLabel string     `json:"typeLabel"` // display name of a custom type, "" for built-ins
	Status    string     `json:"status"`    // live | ended
	CreatedAt time.Time  `json:"createdAt"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Winner    *Winner    `json:"winner,omitempty"`
}

// Winner is how an ended auction ended. LotID and LotName are empty for method "none".
// The chance of winning is effective/poolTotal and the chance of any lot at or below the
// winner atOrBelow/poolTotal; poolTotal absent (auctions ended before M2, method none) means
// unknown.
type Winner struct {
	LotID     string `json:"lotId,omitempty"`
	LotName   string `json:"lotName,omitempty"`
	Total     int64  `json:"total"`
	Effective int64  `json:"effective"`
	Method    string `json:"method"`              // topBid | wheel | dropout | battle | none
	PoolTotal int64  `json:"poolTotal,omitempty"` // Σ effective of the lots that could win
	AtOrBelow int64  `json:"atOrBelow,omitempty"` // Σ effective of the lots with effective ≤ the winner's
	SpinSeq   int64  `json:"spinSeq,omitempty"`   // wheel, dropout, battle: seq of the confirmed spin
}

// Timer is a deadline, never a ticking counter. Running: remaining = endsAtMs − server now.
// Paused or stopped: remainingMs. Total run time = runMs (+ now − runningSinceMs if running).
type Timer struct {
	State          string `json:"state"`                    // stopped | running | paused
	EndsAtMs       int64  `json:"endsAtMs,omitempty"`       // running: deadline, Unix ms
	RemainingMs    int64  `json:"remainingMs"`              // stopped/paused
	RunMs          int64  `json:"runMs"`                    // time run before the current run
	RunningSinceMs int64  `json:"runningSinceMs,omitempty"` // running: start of the current run, Unix ms
}

// Limits are the auction's caps; the client shows "limit reached" messages from them.
type Limits struct {
	MaxBids int `json:"maxBids"`
	MaxLots int `json:"maxLots"`
}

// LotHeader is a lot without its bids (the `lot.update` op replaces it).
type LotHeader struct {
	ID     string `json:"id"`
	Number int    `json:"number"`
	Name   string `json:"name"`
	Type   string `json:"type,omitempty"`
	Links  []Link `json:"links"`
	// Exclusive is the console family a game came out on only: playstation | xbox.
	Exclusive string `json:"exclusive,omitempty"`
	Pinned    bool   `json:"pinned"`
	LockedBP  *int   `json:"lockedBp,omitempty"` // basis points 1..9999 (25.5 % = 2550); absent = unlocked
	Total     int64  `json:"total"`              // always the sum of the lot's bids
	// Effective drives chance, leader and the wheel: Total for an unlocked lot, the locked
	// share of the unlocked totals for a locked one. chance = effective / Σeffective.
	Effective int64 `json:"effective"`
}

// Lot is a lot with its bids, as the streamer and moderators see it.
type Lot struct {
	LotHeader `tstype:",extends"`
	Bids      []Bid `json:"bids"`
}

// Link points a lot at a catalogue page.
type Link struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// Bid is a bid record as the streamer and moderators see it. Amount fields are present only
// for users with the View amounts permission. Message (the viewer's text) is joined in from
// bid_texts (split parts share the original's text) and is empty after the 12-month retention.
type Bid struct {
	ID             string    `json:"id"`
	ParticipantID  string    `json:"participantId"`
	Nickname       string    `json:"nickname"`
	Message        string    `json:"message,omitempty"`
	Amount         *int64    `json:"amount,omitempty"`
	OriginalAmount *int64    `json:"originalAmount,omitempty"`
	Currency       string    `json:"currency,omitempty"`
	Source         string    `json:"source"` // manual | twitch | donationalerts | donatepay
	FromQueue      bool      `json:"fromQueue,omitempty"`
	CreatedAt      time.Time `json:"createdAt"`
	PlacedBy       string    `json:"placedBy"` // "auto" or a user id
	SplitGroupID   string    `json:"splitGroupId,omitempty"`
	// RedemptionID is the inbox id of a paid bid, on every part of a split bid: the parts of
	// one redemption leave the auction together (docs/architecture/m3-design.md §2.2).
	RedemptionID string `json:"redemptionId,omitempty"`
	// Staff: the participant is the streamer's or a moderator's own (`user:<id>`, e.g. Add
	// cost; m5-design §2.2). Never shown publicly, so never offered for "hide publicly".
	// Omitted when false. Filled by the engine's view (A).
	Staff bool `json:"staff,omitempty"`
	// Check is the AI check of a bid in the queue (M6); absent when there was none, and
	// on bids in lots.
	Check *BidCheck `json:"check,omitempty"`
}

// BidCheck is an AI result as the streamer and moderators see it. Titles come from the
// catalogue, rule texts from the streamer; nothing here comes from the viewer or, except an
// estimate's short value and the guess, from a model. Never public.
type BidCheck struct {
	State  string `json:"state" tstype:"'checking' | 'done' | 'unavailable'"`
	Reason string `json:"reason,omitempty" tstype:"'timeout' | 'provider' | 'allowance' | 'notFound' | 'refused' | 'off'"`
	// Route is what the result means: added at once, for review, suggested for a refund, or
	// (without rules) only the title and its links.
	Route      string         `json:"route,omitempty" tstype:"'add' | 'review' | 'rejected' | 'links'"`
	Score      int            `json:"score,omitempty"`    // 1..10, the AI's
	Override   int            `json:"override,omitempty"` // 1..10, a person's
	Item       *CheckItem     `json:"item,omitempty"`
	Candidates []CheckItem    `json:"candidates,omitempty"` // at most 3, to choose from
	Verdicts   []CheckVerdict `json:"verdicts,omitempty"`
	RulesHash  string         `json:"rulesHash,omitempty"` // differs from the current rules' = older rules
	// Guess is the title AI reads in the message when our catalogue does not have it: the
	// model's own words, not confirmed, without links.
	Guess *CheckGuess `json:"guess,omitempty"`
}

// CheckGuess is a title that is not in the catalogue.
type CheckGuess struct {
	Title string `json:"title"`
	Type  string `json:"type"`
	Year  int    `json:"year,omitempty"`
}

// CheckItem is a catalogue title.
type CheckItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Type      string `json:"type"`
	Year      int    `json:"year,omitempty"`
	Links     []Link `json:"links"`
	Exclusive string `json:"exclusive,omitempty"` // playstation | xbox
}

// CheckVerdict is the answer to one rule. An estimate is the model's guess, not a fact.
type CheckVerdict struct {
	RuleID   string `json:"ruleId"`
	Text     string `json:"text"`
	Hard     bool   `json:"hard,omitempty"`
	Result   string `json:"result" tstype:"'pass' | 'partly' | 'fail' | 'unknown'"`
	Estimate bool   `json:"estimate,omitempty"`
	Value    string `json:"value,omitempty"`
}

// LiveEvent is one committed event as ops. A WebSocket `events` frame carries the events of
// one commit batch, with consecutive seqs.
type LiveEvent struct {
	Seq       int64      `json:"seq"`
	Type      string     `json:"type"` // the domain event type, e.g. LotAdded (informational)
	At        time.Time  `json:"at"`
	Actor     EventActor `json:"actor"`
	Causation int64      `json:"causation,omitempty"` // set on events produced by an undo
	Ops       []Op       `json:"ops"`
}

// EventActor is who caused an event.
type EventActor struct {
	Kind string `json:"kind"` // streamer | moderator | system | integration
	ID   string `json:"id,omitempty"`
}

// Op kinds (the exact vocabulary of §6.4).
const (
	OpAuction     = "auction"      // auction: replace meta
	OpTimer       = "timer"        // timer: replace timer
	OpLotAdd      = "lot.add"      // lot, index: insert the lot (with its bids) at index (clamped)
	OpLotUpdate   = "lot.update"   // header: replace the header of an existing lot, keep its bids
	OpLotRemove   = "lot.remove"   // lotId: delete the lot and its bids
	OpLotOrder    = "lot.order"    // lotIds: replace the lot order (a permutation of existing ids)
	OpBidAdd      = "bid.add"      // where, index, bid: insert into a lot's bids or the pending list
	OpBidRemove   = "bid.remove"   // bidId: remove the bid wherever it is; unknown id → ignore
	OpBidCheck    = "bid.check"    // bidId, check: replace the check of a queued bid; check absent = none
	OpNames       = "names"        // names: set nickname of every bid whose participantId is a key
	OpSpin        = "spin"         // spin: replace spin (a new spin; spin absent = null)
	OpSpinCurrent = "spin.current" // current: set spin.current (lot weights changed or were restored)
	OpGame        = "game"         // game: replace game (a new one; absent = null)
	OpGameRound   = "game.round"   // round: move the game on; the op spin of the round follows
	OpGameCurrent = "game.current" // current: set game.current
	OpSeal        = "seal"         // seal: replace seal
	OpWheelOut    = "wheel.out"    // lotIds: replace wheelOut
	OpReset       = "reset"        // state: replace the whole state
)

// WherePending is the `where` of a bid.add op that targets the pending queue.
const WherePending = "pending"

// Op is one state change. Ops of one event are applied in array order; then seq = event.seq.
type Op struct {
	Op      string            `json:"op"`
	Auction *AuctionMeta      `json:"auction,omitempty"` // auction
	Timer   *Timer            `json:"timer,omitempty"`   // timer
	Lot     *Lot              `json:"lot,omitempty"`     // lot.add (with bids)
	Header  *LotHeader        `json:"header,omitempty"`  // lot.update
	LotID   string            `json:"lotId,omitempty"`   // lot.remove
	LotIDs  []string          `json:"lotIds,omitempty"`  // lot.order, wheel.out (absent = empty)
	Where   string            `json:"where,omitempty"`   // bid.add: lot id or "pending"
	Index   *int              `json:"index,omitempty"`   // lot.add, bid.add
	Bid     *Bid              `json:"bid,omitempty"`     // bid.add
	BidID   string            `json:"bidId,omitempty"`   // bid.remove, bid.check
	Check   *BidCheck         `json:"check,omitempty"`   // bid.check
	Names   map[string]string `json:"names,omitempty"`   // names
	State   *AuctionState     `json:"state,omitempty"`   // reset
	Spin    *Spin             `json:"spin,omitempty"`    // spin
	Current *bool             `json:"current,omitempty"` // spin.current, game.current
	Game    *WheelGame        `json:"game,omitempty"`    // game
	Round   *WheelRound       `json:"round,omitempty"`   // game.round
	Seal    *Seal             `json:"seal,omitempty"`    // seal
}
