// Package history holds the public-history read models (m5-design §2): rows projected once
// from an ended auction's final snapshot, keyed by ids only. Nicknames are joined from
// participants at read time, so erasure never edits these rows (ADR-0013, V4, V7).
//
// build.go and lotkey.go are pure (no I/O, no clock); the projection worker, queries and
// jobs live in the other files of the package.
package history

import (
	"cmp"
	"errors"
	"fmt"
	"math/bits"
	"slices"
	"time"

	"auc/backend/internal/auction"
)

// Version is the version of Build's output, stored in auctions.history_version. Bump it
// whenever Build (or LotKey) changes what it produces; the sweep then re-projects every
// ended auction (m5-design §2.2).
const Version = 1

// Rows are the read-model rows of one ended auction, in a deterministic order: lots by
// place, bids by lot place then position in the lot, participants by participant id.
type Rows struct {
	Lots         []LotRow
	Bids         []BidRow
	Participants []ParticipantRow
	// ParticipantCount is auctions.participant_count: distinct non-staff participants with
	// at least one bid record.
	ParticipantCount int
}

// LotRow is one history_lots row.
type LotRow struct {
	AuctionID   string
	LotID       string
	StreamerID  string
	EndedAt     time.Time
	Number      int
	Name        string
	Type        string // lot.Type, else the auction's type
	Links       []auction.Link
	Exclusive   string // the console a game is exclusive to
	LotKey      string
	Total       int64
	Effective   int64 // auction.Effective at the end (≠ Total for locked lots)
	Place       int   // 1-based rank by Effective descending, ties by Number ascending
	Won         bool  // the lot is the winner (method topBid or wheel)
	BidCount    int   // distinct text keys among the lot's bids (a split bid counts once)
	BidderCount int   // distinct non-staff participants among the lot's bids
}

// BidRow is one history_bids row: one bid record of a lot.
type BidRow struct {
	AuctionID      string
	BidID          string
	StreamerID     string
	LotID          string
	ParticipantID  string
	TextKey        string // bid.TextKey(): the original bid of a split part
	Source         auction.Source
	Amount         int64 // negative for a manual set-amount correction
	OriginalAmount *int64
	Currency       string // "" = none (NULL)
	Staff          bool
	CreatedAt      time.Time
	EndedAt        time.Time
}

// ParticipantRow is one history_participants row: a participant's part in one auction.
type ParticipantRow struct {
	AuctionID     string
	ParticipantID string
	StreamerID    string
	EndedAt       time.Time
	AuctionType   string
	Bids          int   // distinct text keys
	Amount        int64 // Σ amount of the participant's bid records
	Lots          int   // distinct lots with a bid record of the participant
	Won           bool  // has a bid record in the winning lot
	Staff         bool
}

// ErrNotProjectable is returned (wrapped) for a snapshot that cannot be projected.
var ErrNotProjectable = errors.New("history: snapshot cannot be projected")

// Build projects an ended auction's final snapshot into read-model rows (m5-design §2.2).
// staff reports whether a participant is staff (a "user:" key: the streamer's or a
// moderator's own manual bids, PD5-10); nil means nobody is. The snapshot must be ended with
// an empty queue and satisfy auction.Check. Deterministic; no I/O; a has no field changed.
func Build(a auction.Auction, staff func(participantID string) bool) (Rows, error) {
	switch {
	case a.Status != auction.StatusEnded:
		return Rows{}, fmt.Errorf("%w: auction %s is %s, not ended", ErrNotProjectable, a.ID, a.Status)
	case len(a.Pending) > 0:
		return Rows{}, fmt.Errorf("%w: auction %s has %d pending bids", ErrNotProjectable, a.ID, len(a.Pending))
	}
	if err := auction.Check(a); err != nil {
		return Rows{}, fmt.Errorf("%w: auction %s: %v", ErrNotProjectable, a.ID, err)
	}
	if staff == nil {
		staff = func(string) bool { return false }
	}
	isStaff := map[string]bool{}
	staffOf := func(pid string) bool {
		v, ok := isStaff[pid]
		if !ok {
			v = staff(pid)
			isStaff[pid] = v
		}
		return v
	}

	winnerLot := ""
	if w := a.Winner; w != nil && (w.Method == auction.EndTopBid || w.Method == auction.EndWheel) {
		winnerLot = w.LotID
	}
	eff := auction.Effective(a.Lots)
	order := Places(a.Lots, eff)

	type partAgg struct {
		texts  map[string]struct{}
		lots   map[string]struct{}
		amount int64
		won    bool
	}
	parts := map[string]*partAgg{}
	var rows Rows
	rows.Lots = make([]LotRow, 0, len(a.Lots))
	for place, i := range order {
		l := a.Lots[i]
		typ := l.Type
		if typ == "" {
			typ = a.Type
		}
		texts := map[string]struct{}{}
		bidders := map[string]struct{}{}
		for _, b := range l.Bids {
			if b.ParticipantID == "" {
				return Rows{}, fmt.Errorf("%w: bid %s has no participant", ErrNotProjectable, b.ID)
			}
			st := staffOf(b.ParticipantID)
			texts[b.TextKey()] = struct{}{}
			if !st {
				bidders[b.ParticipantID] = struct{}{}
			}
			p := parts[b.ParticipantID]
			if p == nil {
				p = &partAgg{texts: map[string]struct{}{}, lots: map[string]struct{}{}}
				parts[b.ParticipantID] = p
			}
			p.texts[b.TextKey()] = struct{}{}
			p.lots[l.ID] = struct{}{}
			p.amount += b.Amount // Check proved every lot sum fits; Σ over lots is bounded by the caps
			p.won = p.won || l.ID == winnerLot
			rows.Bids = append(rows.Bids, BidRow{
				AuctionID: a.ID, BidID: b.ID, StreamerID: a.StreamerID, LotID: l.ID,
				ParticipantID: b.ParticipantID, TextKey: b.TextKey(), Source: b.Source,
				Amount: b.Amount, OriginalAmount: cloneInt(b.OriginalAmount), Currency: b.Currency,
				Staff: st, CreatedAt: b.CreatedAt, EndedAt: a.EndedAt,
			})
		}
		rows.Lots = append(rows.Lots, LotRow{
			AuctionID: a.ID, LotID: l.ID, StreamerID: a.StreamerID, EndedAt: a.EndedAt,
			Number: l.Number, Name: l.Name, Type: typ, Links: slices.Clone(l.Links), Exclusive: l.Exclusive, LotKey: LotKey(l),
			Total: l.Total, Effective: eff[i], Place: place + 1, Won: l.ID == winnerLot,
			BidCount: len(texts), BidderCount: len(bidders),
		})
	}

	ids := make([]string, 0, len(parts))
	for id := range parts {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	rows.Participants = make([]ParticipantRow, 0, len(ids))
	for _, id := range ids {
		p := parts[id]
		st := staffOf(id)
		if !st {
			rows.ParticipantCount++
		}
		rows.Participants = append(rows.Participants, ParticipantRow{
			AuctionID: a.ID, ParticipantID: id, StreamerID: a.StreamerID, EndedAt: a.EndedAt,
			AuctionType: a.Type, Bids: len(p.texts), Amount: p.amount, Lots: len(p.lots),
			Won: p.won, Staff: st,
		})
	}
	return rows, nil
}

// Places returns the indexes of lots in place order: effective descending, ties by number
// ascending (m5-design §2.2). eff is auction.Effective(lots).
func Places(lots []auction.Lot, eff []int64) []int {
	order := make([]int, len(lots))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(x, y int) int {
		return cmp.Or(cmp.Compare(eff[y], eff[x]), cmp.Compare(lots[x].Number, lots[y].Number))
	})
	return order
}

func cloneInt(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// ChanceBp is effective/pool in basis points rounded half up (m5-design §2.2 "winner
// chance"); nil when pool ≤ 0. Uses 128-bit arithmetic so 9999 bp locked pools up to
// math.MaxInt64 never overflow. The dashboard and the public history builders (dto) share
// it; it lives here, not in dashboard, because dashboard imports dto.
func ChanceBp(effective, pool int64) *int {
	if pool <= 0 || effective < 0 {
		return nil
	}
	q, r := effective/pool, effective%pool
	hi, lo := bits.Mul64(uint64(r), 20_000)
	lo, carry := bits.Add64(lo, uint64(pool), 0)
	hi += carry
	remBp, _ := bits.Div64(hi, lo, 2*uint64(pool))
	bp := int(uint64(q)*10_000 + remBp)
	return &bp
}
