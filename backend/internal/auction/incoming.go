package auction

import (
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Paid bids from integrations (M3, m3-design §2). The domain receives a fully resolved
// IncomingBid and never knows which provider sent it (I5): the engine hands it over with
// ReceiveBidCommand, and every removal of a paid bid is recorded as PaidBidsRemoved with the
// redemption statuses the engine writes to the inbox (Decision.Redemptions).

// IncomingBid is one payment, resolved by the ingest path (participant upserted, text
// cleaned) and handed to the live auction once (I1).
type IncomingBid struct {
	InboxID        string    // inbox row id (UUIDv7); becomes the bid id and the bid_texts key
	ParticipantID  string    //
	Source         Source    // ≠ manual
	ExternalID     string    // provider id of the payment (Twitch redemption id)
	Amount         int64     // 1..MaxBidAmount (reward cost at redemption time)
	OriginalAmount *int64    // tip services (later)
	Currency       string    //
	ReceivedAt     time.Time // redeemed_at; the bid's CreatedAt
	Nickname       string    // display name, for NameFrom=username; never stored in events
	Message        string    // sanitised message, for matching/naming; never stored in events
}

// AutoAdd says what happens to a paid bid when it arrives (m3-design §2.2).
type AutoAdd string

const (
	AutoAddAlways      AutoAdd = "always"      // join the lot with the same name, else create one
	AutoAddWhenMatches AutoAdd = "whenMatches" // join the lot with the same name, else queue
	AutoAddNever       AutoAdd = "never"       // always queue
)

// NameFrom says which text names the lot of an auto-added bid.
type NameFrom string

const (
	NameFromMessage  NameFrom = "message"
	NameFromUsername NameFrom = "username"
)

// IntakeRules are the streamer's rules for incoming paid bids. The zero value is
// never/message: everything queues.
type IntakeRules struct {
	AutoAdd  AutoAdd
	NameFrom NameFrom
}

// RedemptionStatus is the provider status a removal asks for (I3: kept in the inbox row).
type RedemptionStatus string

const (
	RedemptionFulfilled RedemptionStatus = "fulfilled" // points stay spent
	RedemptionCanceled  RedemptionStatus = "canceled"  // points returned
)

// RedemptionRequest asks the engine to settle one inbox row in the commit transaction.
type RedemptionRequest struct {
	InboxID string
	Status  RedemptionStatus
}

// CodePaidChoiceRequired: a command would take paid bids out of the auction and does not say
// whether to refund them (paidBids). Error.Count = the affected redemptions.
const CodePaidChoiceRequired Code = "paid_choice_required"

// MaxRefundIDs bounds one refundBids command.
const MaxRefundIDs = 100

// receiveBid hands one inbox row to the auction (internal; Deliver builds it).
type receiveBid struct{ In IncomingBid }

// refundBids refunds redemptions by inbox id (internal; the redemptions page).
type refundBids struct{ InboxIDs []string }

// twitchCanceled removes the bids of a redemption canceled on the provider's side.
type twitchCanceled struct{ InboxID string }

func (receiveBid) permission() Permission     { return 0 } // the integration actor
func (refundBids) permission() Permission     { return PermDelete | PermRefunds }
func (twitchCanceled) permission() Permission { return 0 } // the integration actor

// ReceiveBidCommand is the internal command that delivers one paid bid (permission 0, run
// as the integration actor).
func ReceiveBidCommand(in IncomingBid) Command { return receiveBid{In: in} }

// RefundCommand refunds 1..MaxRefundIDs distinct redemptions by inbox id (Delete + Refunds).
func RefundCommand(inboxIDs []string) Command {
	return refundBids{InboxIDs: append([]string(nil), inboxIDs...)}
}

// CanceledOnTwitchCommand removes the bids of a redemption that was canceled on the
// provider's side (permission 0, run as the integration actor).
func CanceledOnTwitchCommand(inboxID string) Command { return twitchCanceled{InboxID: inboxID} }

// Refundable reports whether payments of src can be given back (Twitch points); money
// donations cannot, so removing them always settles as accepted (m3-design §2.2 rule 5).
func Refundable(src Source) bool { return src == SourceTwitch }

// LotNameKey is the key two lot names match by: trimmed and lower-cased. It is the Go twin of
// the frontend's nameKey (derive.ts: trim + toLocaleLowerCase); testdata/namekey.json holds
// the shared vectors. Like JavaScript's trim it also trims U+FEFF. Known differences, which
// the vectors avoid: JavaScript lowers a word-final capital sigma to ς (Go: σ) and 'İ' to
// "i̇" (Go: "i"), and does not trim U+0085 (a control character, refused in lot names).
func LotNameKey(name string) string {
	return strings.ToLower(strings.TrimFunc(name, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' }))
}

// CleanIncomingMessage sanitises provider text (I4: never rejected, a bad character must not
// lose a payment): invalid UTF-8 becomes U+FFFD, CRLF and CR become LF, tabs become spaces,
// every other control character and bidi override/isolate is removed, the result is trimmed
// and cut to MaxMessageLength runes.
func CleanIncomingMessage(raw string) string {
	s := strings.ToValidUTF8(raw, "�")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", " ").Replace(s)
	s = strings.Map(func(r rune) rune {
		if (r != '\n' && unicode.IsControl(r)) || isBidiControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > MaxMessageLength {
		s = strings.TrimSpace(string([]rune(s)[:MaxMessageLength]))
	}
	return s
}

// CleanIncomingNickname is the display name of a provider user: NormalizeNickname(display)
// if it succeeds and is not empty, else of login, else "Anonymous"; at most
// MaxNicknameLength runes.
func CleanIncomingNickname(display, login string) string {
	for _, raw := range []string{display, login} {
		if !utf8.ValidString(raw) {
			continue
		}
		// Collapsed and cut first, so a long name is shortened instead of refused.
		collapsed := cutRunes(strings.Join(strings.Fields(strings.Map(dropFormat, raw)), " "), MaxNicknameLength)
		if collapsed == "" {
			continue
		}
		if n, _, err := NormalizeNickname(collapsed); err == nil {
			return n
		}
	}
	return AnonymousNickname
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// SettleFlags say where a redemption ended up when its auction ended.
type SettleFlags struct {
	Winner bool // a part is in the winner lot
	First  bool // a part is in a lot with the top effective amount (> 0); ties are all first
}

// SettleGroups maps every redemption (inbox id) with a bid in a lot of s to its flags, OR-ed
// over its parts (m3-design §2.4). Pending bids are not counted (the queue is empty at end).
func SettleGroups(s Auction) map[string]SettleFlags {
	out := map[string]SettleFlags{}
	eff := Effective(s.Lots)
	var top int64
	for _, e := range eff {
		top = max(top, e)
	}
	winner := ""
	if s.Winner != nil {
		winner = s.Winner.LotID
	}
	for i, l := range s.Lots {
		isWinner := winner != "" && l.ID == winner
		isFirst := top > 0 && eff[i] == top
		for _, b := range l.Bids {
			if b.InboxID == "" {
				continue
			}
			f := out[b.InboxID]
			f.Winner = f.Winner || isWinner
			f.First = f.First || isFirst
			out[b.InboxID] = f
		}
	}
	return out
}

// CommandInboxID returns the inbox id an internal command is about (receiveBid,
// twitchCanceled), or "".
func CommandInboxID(cmd Command) string {
	switch c := cmd.(type) {
	case receiveBid:
		return c.In.InboxID
	case twitchCanceled:
		return c.InboxID
	}
	return ""
}

// CommandName is the name of a command for logs, metrics and rate limits: the wire type, the
// internal command's name, or "undo" for undo inverses.
func CommandName(cmd Command) string { return commandName(cmd) }
