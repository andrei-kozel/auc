package dto

import (
	"time"

	"auc/backend/internal/history"
)

// Public audience: the anonymous responses of /api/public (docs/architecture/m5-design.md
// §3.1, §3.6). Rule V1: no type in this file has a field that can hold a per-person amount, a
// bid message, a bid id, a participant id, an external id, a currency or a user id; lot totals
// and chances appear only when the streamer shows them, nicknames only with Show nicknames.
// The streamer's own settings for the page (PublicSettings, PublicRedaction) are account
// audience and live in publicpage.go, so a reflection test can hold every type here to the
// allow-list. The history builders are at the end of this file (M5 PR 7).

// Values of PublicLive.State.
const (
	PublicLiveRunning = "live" // a visible live auction
	PublicLiveNone    = "none" // no live auction, or the streamer hid it
)

// PublicStreamer is the public profile behind /@handle (GET /api/public/s/{handle}). A
// private page answers 200 with Private set (the other public endpoints answer 404 private).
type PublicStreamer struct {
	Handle      string `json:"handle"`
	DisplayName string `json:"displayName"`
	Private     bool   `json:"private"`
	// ShowNicknames: the page shows the participants tab and the nickname filter.
	ShowNicknames bool `json:"showNicknames"`
	// ShowTotals: history lot totals and chances are shown (the live board says per response).
	ShowTotals bool `json:"showTotals"`
}

// PublicWinner is the winning lot of an ended auction on the public page.
type PublicWinner struct {
	LotNumber  int    `json:"lotNumber"`
	Name       string `json:"name"` // profanity-filtered; "" when NameHidden
	NameHidden bool   `json:"nameHidden,omitempty"`
	Method     string `json:"method"` // topBid | wheel | dropout | battle
	// ChanceBp is Winner.Effective / Winner.PoolTotal in basis points, rounded half up; only
	// with history totals and a known pool.
	ChanceBp *int `json:"chanceBp,omitempty"`
}

// PublicAuctionSummary is one ended auction in the public list.
type PublicAuctionSummary struct {
	ID               string        `json:"id"`
	Name             string        `json:"name"`
	Type             string        `json:"type"`
	TypeLabel        string        `json:"typeLabel"`
	EndedAt          time.Time     `json:"endedAt"`
	DurationMs       int64         `json:"durationMs"` // ended_at − created_at (PD5-25)
	LotCount         int           `json:"lotCount"`
	ParticipantCount int           `json:"participantCount"` // non-staff participants
	Winner           *PublicWinner `json:"winner,omitempty"` // absent for end method none
}

// PublicAuctionList answers GET /api/public/s/{handle}/auctions (≤ 20, newest first). Pass
// NextCursor as `cursor` for the next page; it is absent on the last page.
type PublicAuctionList struct {
	Items      []PublicAuctionSummary `json:"items"`
	NextCursor string                 `json:"nextCursor,omitempty"`
}

// PublicHistoryLot is a lot of an ended auction on the public detail page.
type PublicHistoryLot struct {
	PublicLot   `tstype:",extends"` // number, name, nameHidden?, type, links, total?, contributors?, chanceBp?
	Place       int                 `json:"place"` // 1-based rank by effective amount
	Won         bool                `json:"won"`
	BidderCount int                 `json:"bidderCount"` // non-staff participants who bid on it
}

// PublicAuctionDetail answers GET /api/public/s/{handle}/auctions/{id}.
type PublicAuctionDetail struct {
	PublicAuctionSummary `tstype:",extends"`
	Lots                 []PublicHistoryLot `json:"lots"` // every lot (≤ 2,000), by place
	TotalsHidden         bool               `json:"totalsHidden"`
	NicknamesHidden      bool               `json:"nicknamesHidden"`
}

// PublicParticipant is one row of the most active participants (last 366 days).
type PublicParticipant struct {
	Nickname string `json:"nickname"`
	Bids     int    `json:"bids"` // one original bid each (a split bid counts once)
	Auctions int    `json:"auctions"`
	Wins     int    `json:"wins"`
}

// PublicParticipantList answers GET /api/public/s/{handle}/participants (top 50). Hidden
// is true, with no items, while the streamer hides nicknames.
type PublicParticipantList struct {
	Hidden bool                `json:"hidden"`
	Items  []PublicParticipant `json:"items"`
}

// PublicPopularLot is one "same lot" group (matched by link, else by name; m5-design §2.3).
type PublicPopularLot struct {
	Name  string `json:"name"` // of the latest auction it was in
	Type  string `json:"type"`
	Links []Link `json:"links"`
	// Exclusive is the console family a game is exclusive to: playstation | xbox.
	Exclusive string `json:"exclusive,omitempty"`
	Auctions  int    `json:"auctions"`
	Bidders   int    `json:"bidders"`
	Wins      int    `json:"wins"`
}

// PublicPopularLots answers GET /api/public/s/{handle}/lots?type= (top 50, last 366 days).
type PublicPopularLots struct {
	Type  string             `json:"type"`
	Items []PublicPopularLot `json:"items"`
}

// PublicLiveAuction is the running auction's header on the public live board.
type PublicLiveAuction struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	TypeLabel string    `json:"typeLabel"`
	CreatedAt time.Time `json:"createdAt"`
}

// PublicLive answers GET /api/public/s/{handle}/live (polled; cached 1 s at the edge). With
// State "none" only ServerTimeMs is set besides the flags. The client computes the timer as
// endsAtMs − (serverTimeMs + Age × 1000) from the Age response header.
type PublicLive struct {
	State        string             `json:"state"` // live | none
	ServerTimeMs int64              `json:"serverTimeMs"`
	Seq          int64              `json:"seq,omitempty"`
	Auction      *PublicLiveAuction `json:"auction,omitempty"`
	Timer        *Timer             `json:"timer,omitempty"`
	Lots         []PublicLot        `json:"lots"`     // top 100 by effective amount (PD5-22)
	MoreLots     int                `json:"moreLots"` // lots beyond the first 100
	// TotalsHidden and ChancesHidden say why Total and ChanceBp are absent (the streamer's
	// Live totals switch, the board's Hide amounts or Show chances).
	TotalsHidden  bool `json:"totalsHidden"`
	ChancesHidden bool `json:"chancesHidden"`
}

// PublicClientConfig answers GET /api/public/config: the values the public report and
// privacy forms need before they can submit (m5-design §6.1, As built M5 PR 1).
type PublicClientConfig struct {
	// TurnstileSiteKey is empty when reports and privacy requests are switched off.
	TurnstileSiteKey string `json:"turnstileSiteKey"`
}

// --- Builders (V1: the only way public history responses are made) ----------------------

// Each builder takes clean, which cleans a text shown on public pages: the profanity
// filter while the streamer keeps it on, nil for none.

func publicText(clean func(string) string, s string) string {
	if clean == nil || s == "" {
		return s
	}
	return clean(s)
}

// NewPublicAuctionSummary builds an ended auction of the public list.
func NewPublicAuctionSummary(a history.AuctionRow, s PublicSettings, clean func(string) string) PublicAuctionSummary {
	out := PublicAuctionSummary{
		ID: a.ID, Name: publicText(clean, a.Name), Type: a.Type, TypeLabel: publicText(clean, a.TypeLabel),
		EndedAt: a.EndedAt.UTC(), DurationMs: a.EndedAt.Sub(a.CreatedAt).Milliseconds(),
		LotCount: a.LotCount, ParticipantCount: a.ParticipantCount,
	}
	if out.DurationMs < 0 {
		out.DurationMs = 0
	}
	if a.HasWinner() {
		w := &PublicWinner{LotNumber: a.WinnerNumber, Method: a.EndMethod}
		if a.WinnerNameHidden {
			w.NameHidden = true
		} else {
			w.Name = publicText(clean, a.WinnerName)
		}
		if s.ShowHistoryTotals && a.WinnerEffective != nil && a.WinnerPool != nil {
			w.ChanceBp = history.ChanceBp(*a.WinnerEffective, *a.WinnerPool)
		}
		out.Winner = w
	}
	return out
}

// NewPublicAuctionList builds a page of the public list.
func NewPublicAuctionList(rows []history.AuctionRow, next string, s PublicSettings, clean func(string) string) PublicAuctionList {
	out := PublicAuctionList{Items: make([]PublicAuctionSummary, len(rows)), NextCursor: next}
	for i, a := range rows {
		out.Items[i] = NewPublicAuctionSummary(a, s, clean)
	}
	return out
}

// NewPublicAuctionDetail builds the public detail of an ended auction: every lot by place;
// totals and chances only with history totals, contributors only with nicknames shown, an
// admin-hidden lot name as "" with nameHidden.
func NewPublicAuctionDetail(a history.AuctionRow, lots []history.LotRowPublic, s PublicSettings, clean func(string) string) PublicAuctionDetail {
	out := PublicAuctionDetail{
		PublicAuctionSummary: NewPublicAuctionSummary(a, s, clean),
		Lots:                 make([]PublicHistoryLot, len(lots)),
		TotalsHidden:         !s.ShowHistoryTotals,
		NicknamesHidden:      !s.ShowNicknames,
	}
	var pool int64
	for _, l := range lots {
		pool += l.Effective
	}
	for i, l := range lots {
		pl := PublicLot{Number: l.Number, Type: l.Type, Links: links(l.Links), Exclusive: l.Exclusive}
		h := PublicHistoryLot{Place: l.Place, Won: l.Won, BidderCount: l.BidderCount}
		if l.NameHidden {
			pl.NameHidden = true
		} else {
			pl.Name = publicText(clean, l.Name)
		}
		if s.ShowHistoryTotals {
			total := l.Total
			pl.Total = &total
			pl.ChanceBp = history.ChanceBp(l.Effective, pool)
		}
		if s.ShowNicknames && len(l.Contributors) > 0 {
			pl.Contributors = make([]string, len(l.Contributors))
			for j, n := range l.Contributors {
				pl.Contributors[j] = publicText(clean, n)
			}
		}
		h.PublicLot = pl
		out.Lots[i] = h
	}
	return out
}

// NewPublicParticipantList builds the most active participants; with nicknames hidden it
// is {hidden: true, items: []} whatever rows says.
func NewPublicParticipantList(rows []history.ParticipantRank, s PublicSettings, clean func(string) string) PublicParticipantList {
	if !s.ShowNicknames {
		return PublicParticipantList{Hidden: true, Items: []PublicParticipant{}}
	}
	out := PublicParticipantList{Items: make([]PublicParticipant, len(rows))}
	for i, r := range rows {
		out.Items[i] = PublicParticipant{Nickname: publicText(clean, r.Nickname), Bids: r.Bids, Auctions: r.Auctions, Wins: r.Wins}
	}
	return out
}

// NewPublicPopularLots builds the popular lots of one lot type.
func NewPublicPopularLots(lotType string, rows []history.PopularLot, clean func(string) string) PublicPopularLots {
	out := PublicPopularLots{Type: lotType, Items: make([]PublicPopularLot, len(rows))}
	for i, r := range rows {
		out.Items[i] = PublicPopularLot{Name: publicText(clean, r.Name), Type: lotType, Links: links(r.Links), Exclusive: r.Exclusive,
			Auctions: r.Auctions, Bidders: r.Bidders, Wins: r.Wins}
	}
	return out
}
