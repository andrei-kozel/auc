package auction

import (
	"slices"
	"time"
)

// AnonymousNickname is the display name of an empty typed nickname (and of erased participants).
const AnonymousNickname = "Anonymous"

// ParticipantRef asks the engine to resolve (upsert) a participant before Decide; the
// resulting ids are bound into the command with BindParticipants (m1-design §2.3).
type ParticipantRef struct {
	Source   Source
	Key      string // source_user_key: "name:<lower>" for typed names, "user:<userId>" for a user
	Nickname string
}

// BidText is a viewer message the engine writes to bid_texts in the commit transaction.
// Messages never enter events (ADR-0013).
type BidText struct {
	BidID         string // the message lookup key (Bid.TextKey)
	ParticipantID string
	Message       string
	ReceivedAt    time.Time
	// Checked: only Guess is written, to the text that is there; nil clears it.
	Checked bool
	Guess   *CheckGuess
}

// CheckGuess is the title AI reads in a message when the catalogue does not have it. It is
// made from the message, so it is kept and erased with it and never enters an event (m6-design
// A3).
type CheckGuess struct {
	Title string `json:"title"`
	Type  string `json:"type"`
	Year  int    `json:"year,omitempty"`
}

// UserParticipantKey is the participant key of a user's own manual bids.
func UserParticipantKey(userID string) string { return "user:" + userID }

// ParticipantRefs returns the participants cmd needs resolved, or nil. Only queue.add names
// a participant; manual bids by the acting user use DecideContext.ActorParticipantID. An
// invalid nickname yields nil; DecideCommand then rejects the command.
func ParticipantRefs(cmd Command) []ParticipantRef {
	if c, ok := cmd.(AddPendingBid); ok {
		display, key, err := NormalizeNickname(c.Nickname)
		if err != nil {
			return nil
		}
		return []ParticipantRef{{Source: SourceManual, Key: key, Nickname: display}}
	}
	return nil
}

// BindParticipants returns cmd with the resolved participant ids filled in, in the order of
// ParticipantRefs. A count mismatch leaves cmd unchanged.
func BindParticipants(cmd Command, ids []string) Command {
	if c, ok := cmd.(AddPendingBid); ok && len(ids) == 1 {
		c.ParticipantID = ids[0]
		return c
	}
	return cmd
}

// NeedsActorParticipant reports whether DecideCommand may read DecideContext.
// ActorParticipantID for cmd: only commands that can place a manual bid by the acting user
// (lot.add with an amount, lot.addCost, lot.setAmount, lots.replace with an amount). For any
// other command the engine may leave it empty and skip resolving the user's participant.
// Undo never creates new manual bids (inverses reuse the logged bids).
func NeedsActorParticipant(cmd Command) bool {
	switch c := cmd.(type) {
	case AddLot:
		return c.Amount != 0
	case AddCost, SetLotAmount:
		return true
	case ReplaceLots:
		return slices.ContainsFunc(c.Lots, func(l SavedLot) bool { return l.Amount != 0 })
	}
	return false
}
