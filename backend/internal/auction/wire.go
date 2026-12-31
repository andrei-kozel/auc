package auction

// Wire types of the client commands (m1-design §2.5). JSON tags are the wire names; fields
// filled by the server are `json:"-"`. tygo turns this file into
// frontend/src/shared/api/generated/commands.ts, so it holds only types and constants.

// Wire command types: the `type` of a CommandRequest.

const (
	CmdLotAdd         = "lot.add"
	CmdLotRename      = "lot.rename"
	CmdLotDelete      = "lot.delete"
	CmdLotAddCost     = "lot.addCost"
	CmdLotSetAmount   = "lot.setAmount"
	CmdLotPin         = "lot.pin"
	CmdLotLock        = "lot.lock"
	CmdLotMerge       = "lot.merge"
	CmdLotsClear      = "lots.clear"
	CmdLotsReplace    = "lots.replace"
	CmdBidRemove      = "bid.remove"
	CmdQueueAdd       = "queue.add"
	CmdQueuePlace     = "queue.place"
	CmdQueueCreateLot = "queue.createLot"
	CmdQueueSplit     = "queue.split"
	CmdQueueDelete    = "queue.delete"
	CmdTimerStart     = "timer.start"
	CmdTimerPause     = "timer.pause"
	CmdTimerReset     = "timer.reset"
	CmdTimerAdd       = "timer.add"
	CmdTimerSet       = "timer.set"
	CmdAuctionRename  = "auction.rename"
	CmdAuctionSetType = "auction.setType"
	CmdAuctionEnd     = "auction.end"
	CmdUndo           = "undo"
	CmdWheelSpin      = "wheel.spin"
	CmdWheelConfirm   = "wheel.confirm"
	CmdWheelStart     = "wheel.start"
	CmdWheelCancel    = "wheel.cancel"
	CmdWheelExclude   = "wheel.exclude"
	CmdWheelSeal      = "wheel.seal"
	CmdRollback       = "rollback"
	CmdAIChoose       = "ai.choose"
	CmdAIOverride     = "ai.override"
	CmdAIRecheck      = "ai.recheck"
)

// PermissionName is the wire name of one moderator permission (m4-design §3.1). Grants store
// and send permissions as lists of these; the order of the bits behind them never changes.
type PermissionName string

const (
	PermissionNamePlaceBids     PermissionName = "placeBids"
	PermissionNameEditLots      PermissionName = "editLots"
	PermissionNameSplit         PermissionName = "split"
	PermissionNameDelete        PermissionName = "delete"
	PermissionNameChangeAmounts PermissionName = "changeAmounts"
	PermissionNameReviewAI      PermissionName = "reviewAI"
	PermissionNameTimer         PermissionName = "timer"
	PermissionNamePickWinner    PermissionName = "pickWinner"
	PermissionNameRefunds       PermissionName = "refunds"
	PermissionNameViewAmounts   PermissionName = "viewAmounts"
	PermissionNameUndoOthers    PermissionName = "undoOthers"
	PermissionNameGroupLots     PermissionName = "groupLots"
	PermissionNameEditSettings  PermissionName = "editSettings"
	PermissionNameRollback      PermissionName = "rollback"
)

// Preset names a set of permissions a streamer picks for a moderator (m4-design §3.2).
// PresetCustom is any set that equals no preset.
type Preset string

const (
	PresetHelper    Preset = "helper"
	PresetModerator Preset = "moderator"
	PresetCohost    Preset = "cohost"
	PresetCustom    Preset = "custom"
)

// LinkKind names an external catalogue a lot can link to.
type LinkKind string

// Link points a lot at a store or database page (Steam, TMDB, MyAnimeList, ...).
type Link struct {
	Kind LinkKind `json:"kind"`
	URL  string   `json:"url"`
}

// SavedLot is one row of a lot table as saved, exported or imported: the lot total only,
// no bid records and no nicknames (m1-design §8.2).
type SavedLot struct {
	Name     string `json:"name"`
	Amount   int64  `json:"amount"`
	Type     string `json:"type,omitempty"`
	Links    []Link `json:"links,omitempty"`
	Pinned   bool   `json:"pinned,omitempty"`
	LockedBP *int   `json:"lockedBp,omitempty"`
}

// SplitPart is one part of a split pending bid.
type SplitPart struct {
	LotID  string `json:"lotId"`
	Amount int64  `json:"amount"`
}

// ReplaceMode says whether lots.replace replaces the table or appends to it.
type ReplaceMode string

const (
	ReplaceModeReplace ReplaceMode = "replace"
	ReplaceModeAppend  ReplaceMode = "append"
)

// ReplaceReason says why lots were replaced; it is recorded in LotsReplaced.
type ReplaceReason string

const (
	ReplaceReasonClear  ReplaceReason = "clear"
	ReplaceReasonLoad   ReplaceReason = "load"
	ReplaceReasonImport ReplaceReason = "import"
	ReplaceReasonUndo   ReplaceReason = "undo"
)

// AddLot adds a lot at the end of the table. A positive Amount also places a manual bid by
// the acting user's own participant.
type AddLot struct {
	Name   string `json:"name"`
	Amount int64  `json:"amount,omitempty"`
}

// RenameLot changes a lot's name.
type RenameLot struct {
	LotID string `json:"lotId"`
	Name  string `json:"name"`
}

// PaidChoice says what happens to paid bids a command takes out of the auction (m3-design
// §2.2): refund them, or remove them without a refund (the payments are accepted). A command
// that would remove paid bids without it is refused with paid_choice_required.
type PaidChoice string

const (
	PaidRefund PaidChoice = "refund" // points returned: redemptions canceled at the provider
	PaidAccept PaidChoice = "accept" // "remove without refund": points stay spent, redemptions fulfilled
)

// DeleteLot removes a lot; its queue entries go back to the pending queue, other manual bids
// are discarded, and its paid bids (whole redemptions) leave as PaidBids says.
type DeleteLot struct {
	LotID    string     `json:"lotId"`
	PaidBids PaidChoice `json:"paidBids,omitempty"`
}

// AddCost places a manual bid on a lot ("Add Cost").
type AddCost struct {
	LotID  string `json:"lotId"`
	Amount int64  `json:"amount"`
}

// SetLotAmount sets a lot's total by placing a manual correction bid (may be negative).
type SetLotAmount struct {
	LotID  string `json:"lotId"`
	Amount int64  `json:"amount"`
}

// PinLot pins or unpins a lot.
type PinLot struct {
	LotID  string `json:"lotId"`
	Pinned bool   `json:"pinned"`
}

// LockLot locks a lot at a share of the pool in basis points, or unlocks it (null).
type LockLot struct {
	LotID    string `json:"lotId"`
	LockedBP *int   `json:"lockedBp" tstype:"number | null,required"`
}

// MergeLots moves every bid of the source lots into the target and removes the sources.
type MergeLots struct {
	TargetLotID  string   `json:"targetLotId"`
	SourceLotIDs []string `json:"sourceLotIds"`
}

// ClearLots removes every lot ("clear all"); queue entries go back to the queue, paid bids
// leave as PaidBids says.
type ClearLots struct {
	PaidBids PaidChoice `json:"paidBids,omitempty"`
}

// ReplaceLots loads a saved or imported lot table, replacing the current one or appending.
type ReplaceLots struct {
	Mode       ReplaceMode   `json:"mode"`
	Reason     ReplaceReason `json:"reason" tstype:"'load' | 'import'"`
	SourceName string        `json:"sourceName,omitempty"`
	Lots       []SavedLot    `json:"lots"`
	PaidBids   PaidChoice    `json:"paidBids,omitempty"` // mode replace: what happens to paid bids
}

// RemoveBid deletes one bid record from a lot; a paid bid leaves with all parts of its
// redemption, as PaidBids says.
type RemoveBid struct {
	LotID    string     `json:"lotId"`
	BidID    string     `json:"bidId"`
	PaidBids PaidChoice `json:"paidBids,omitempty"`
}

// AddPendingBid adds a manual entry to the pending queue.
type AddPendingBid struct {
	Nickname string `json:"nickname"`
	Message  string `json:"message"`
	Amount   int64  `json:"amount"`

	ParticipantID string `json:"-"` // bound by the engine (BindParticipants)
}

// PlacePendingBid moves a pending bid into a lot.
type PlacePendingBid struct {
	BidID string `json:"bidId"`
	LotID string `json:"lotId"`
}

// CreateLotFromBid creates a lot and moves a pending bid into it. With ItemID, a title the
// bid's AI check lists, the lot gets that title's type and links.
type CreateLotFromBid struct {
	BidID  string `json:"bidId"`
	Name   string `json:"name"`
	ItemID string `json:"itemId,omitempty"`
}

// ChooseCheckItem picks one of the titles a bid's AI check lists and judges it again. It
// never moves the bid.
type ChooseCheckItem struct {
	BidID  string `json:"bidId"`
	ItemID string `json:"itemId"`
}

// OverrideCheck puts a person's score (1..10) in place of the AI's. It never moves the bid.
type OverrideCheck struct {
	BidID string `json:"bidId"`
	Score int    `json:"score"`
}

// RecheckBid checks a queued paid bid again, or for the first time. It never moves the bid.
type RecheckBid struct {
	BidID string `json:"bidId"`
}

// SplitBid splits a pending bid into parts placed in different lots.
type SplitBid struct {
	BidID string      `json:"bidId"`
	Parts []SplitPart `json:"parts"`
}

// DeletePendingBid removes a bid from the pending queue; a paid bid leaves as PaidBids says.
type DeletePendingBid struct {
	BidID    string     `json:"bidId"`
	PaidBids PaidChoice `json:"paidBids,omitempty"`
}

// StartTimer starts or resumes the timer.
type StartTimer struct{}

// PauseTimer pauses a running timer.
type PauseTimer struct{}

// ResetTimer stops the timer and sets it to the initial time.
type ResetTimer struct{}

// AddTime adds (or with a negative delta removes) time.
type AddTime struct {
	DeltaMs int64 `json:"deltaMs"`
}

// SetTime sets the remaining time.
type SetTime struct {
	RemainingMs int64 `json:"remainingMs"`
}

// RenameAuction changes the auction's name.
type RenameAuction struct {
	Name string `json:"name"`
}

// SetAuctionType changes the auction's type; a custom type carries its display label.
type SetAuctionType struct {
	Type      string `json:"type"`
	TypeLabel string `json:"typeLabel,omitempty"`
}

// EndAuction ends the auction with the given top lot as winner, or without a winner (null).
type EndAuction struct {
	WinnerLotID *string `json:"winnerLotId" tstype:"string | null,required"`
}

// WheelSpin spins the auction wheel: the server draws the ticket and the duration and records
// them in WheelSpun (m2-design §2.2). Refused while the timer runs or bids wait in the queue.
// While a game is not over it plays the next round, with bids in the queue too.
//
// Game names the game whose next round is meant: a request that comes after its end, or after
// it was given up, is spin_stale instead of a normal spin that would replace the result.
type WheelSpin struct {
	Game string `json:"game,omitempty"`
}

// WheelStart starts a wheel game (m7-wheels-design §3) and plays its opening; wheel.spin then
// plays its rounds. Refused like wheel.spin, and while another game is not over (game_running).
type WheelStart struct {
	Format string `json:"format" tstype:"'dropout' | 'dropoutClassic' | 'battle'"`
	Group  int    `json:"group"` // battle: lots per duel, 2..4; 0 = 2
	Show   int    `json:"show"`  // lots left when the spins begin, 2..50; 0 = 10
}

// WheelCancel gives up the wheel game.
type WheelCancel struct{}

// WheelExclude takes a lot off the wheel (out) or puts it back. The lot keeps its points.
type WheelExclude struct {
	LotID string `json:"lotId"`
	Out   bool   `json:"out"`
}

// WheelSeal prepares verifiable random: the fingerprint of the next spin is shown from then
// on. Nothing happens when there is one already.
type WheelSeal struct{}

// WheelConfirm ends the auction with the winner of the latest spin, named by the seq of its
// WheelSpun. Refused when that spin is not the latest or the lots changed since
// (spin_stale), and while bids wait in the queue (queue_not_empty).
type WheelConfirm struct {
	SpinSeq int64 `json:"spinSeq"`
}

// WheelItem is one row of a streamer's own wheel list (m2-design §5): a name and its weight.
type WheelItem struct {
	Name   string `json:"name"`
	Amount int64  `json:"amount"`
}

// Undo reverses the events with the given seqs (and nothing else; dependents must be listed).
type Undo struct {
	Seqs []int64 `json:"seqs"`
}

// Rollback returns the auction to the state right after event ToSeq (m4-design §4.5).
// SeenSeq is the seq the client's preview was computed at: if a person acted after it, the
// rollback is refused with conflict and the client previews again.
type Rollback struct {
	ToSeq   int64 `json:"toSeq"`
	SeenSeq int64 `json:"seenSeq"`

	in *RollbackInput // bound by the engine (BindHistory); nil → invalid
}
