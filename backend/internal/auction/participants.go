package auction

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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
}

// NormalizeNickname cleans a typed nickname: trimmed, inner whitespace collapsed to one
// space, at most MaxNicknameLength runes; an empty name becomes "Anonymous". The key is the
// participant key of a typed name ("name:" + lower case).
func NormalizeNickname(raw string) (display, key string, err error) {
	if !utf8.ValidString(raw) {
		return "", "", errorf(CodeInvalid, "nickname is not valid UTF-8")
	}
	display = strings.Join(strings.Fields(raw), " ")
	if strings.ContainsFunc(display, unicode.IsControl) {
		return "", "", errorf(CodeInvalid, "nickname contains control characters")
	}
	if utf8.RuneCountInString(display) > MaxNicknameLength {
		return "", "", errorf(CodeInvalid, "nickname is longer than %d characters", MaxNicknameLength)
	}
	if display == "" {
		display = AnonymousNickname
	}
	return display, "name:" + strings.ToLower(display), nil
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
