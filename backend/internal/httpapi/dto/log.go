package dto

import (
	"time"

	"auc/backend/internal/auction"
)

// The event log and rollback preview (docs/architecture/m4-design.md §4.2, §4.5, §7.2).
// Privileged audience: the streamer and every active moderator of the auction's streamer;
// bid amounts in Changes are masked without View amounts. Names are joined at read time and
// never stored in events (P4).

// EventLog is GET /api/v1/auctions/{id}/events: newest first, at most 50 entries, paged by
// seq (pass NextBefore as ?before=).
type EventLog struct {
	Items      []LogEntry `json:"items"`
	NextBefore int64      `json:"nextBefore,omitempty"` // absent on the last page
	// People maps user ids (streamer, moderators) to their display name and participant ids
	// (bidders in Changes) to their nickname. A deleted user is absent: "Deleted user".
	People map[string]string `json:"people"`
	Lots   map[string]LogLot `json:"lots"` // lot id → number and name
}

// LogEntry is one event of the log.
type LogEntry struct {
	Seq      int64      `json:"seq"`
	CmdSeq   int64      `json:"cmdSeq"` // first seq of the command that produced it (grouping, "undo this action")
	Type     string     `json:"type"`
	Category string     `json:"category"` // auction.Category
	At       time.Time  `json:"at"`
	Actor    EventActor `json:"actor"`
	// Causation is set on events produced by an undo.
	Causation    int64            `json:"causation,omitempty"`
	Changes      []auction.Change `json:"changes"`                // masked per audience
	Undoable     bool             `json:"undoable"`               // static hint; the server decides on undo
	UndoneBy     int64            `json:"undoneBy,omitempty"`     // seq of the UndoApplied
	RolledBackBy int64            `json:"rolledBackBy,omitempty"` // seq of the RolledBack whose range holds it
}

// LogLot is a lot's current or last known number and name, for "lot #12 Silksong".
type LogLot struct {
	Number int    `json:"number"`
	Name   string `json:"name"`
}

// RollbackPreview.Blocked values: the confirm would fail.
const (
	RollbackBlockedNegativeLot = "negative_lot"
	RollbackBlockedLimit       = "limit"
)

// RollbackPreview is GET /api/v1/auctions/{id}/rollback-preview?toSeq=. The client sends
// rollback{toSeq, seenSeq} with SeenSeq from here.
type RollbackPreview struct {
	ToSeq              int64 `json:"toSeq"`
	SeenSeq            int64 `json:"seenSeq"`
	LotsRestored       int   `json:"lotsRestored"`
	LotsRemoved        int   `json:"lotsRemoved"`
	LotsChanged        int   `json:"lotsChanged"`
	ManualBidsRestored int   `json:"manualBidsRestored"`
	ManualBidsRemoved  int   `json:"manualBidsRemoved"`
	Requeued           int   `json:"requeued"`    // paid bids that go to the queue (arrived after toSeq)
	KeptRemoved        int   `json:"keptRemoved"` // paid bids removed after toSeq that stay removed
	MetaChanged        bool  `json:"metaChanged"`
	QueueChanged       bool  `json:"queueChanged,omitempty"` // the pending queue changes (including order-only changes)
	// People are the names of the humans whose actions are reverted.
	People  []string `json:"people"`
	Blocked string   `json:"blocked,omitempty"` // negative_lot | limit
}
