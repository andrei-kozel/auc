package dto

import "time"

// Streamer dashboard and viewer profile (docs/architecture/m5-design.md §5): privileged
// audience. The figures are read by the streamer and by moderators with View amounts
// (`?streamer=<handle>`); the viewer search and profile by the streamer only. Every figure is
// defined in §5.2 over the read models; amounts are in points unless a currency is given.

// Bucket sizes of DashboardSummary (query `bucket`).
const (
	DashboardBucketWeek  = "week" // ISO weeks, starting Monday
	DashboardBucketMonth = "month"
)

// Sort orders of DashboardViewers (query `sort`).
const (
	ViewerSortAmount   = "amount"
	ViewerSortBids     = "bids"
	ViewerSortAuctions = "auctions"
	ViewerSortWins     = "wins"
)

// Sort orders of DashboardLots (query `sort`).
const (
	LotSortAuctions = "auctions"
	LotSortBidders  = "bidders"
	LotSortAmount   = "amount"
	LotSortWins     = "wins"
)

// DashboardRange echoes the filter a response was computed for.
type DashboardRange struct {
	From   time.Time `json:"from"` // inclusive, by auctions.ended_at
	To     time.Time `json:"to"`   // exclusive
	TZ     string    `json:"tz"`   // IANA zone used for bucketing
	Type   string    `json:"type,omitempty"`
	Bucket string    `json:"bucket,omitempty"` // week | month
}

// TypeCount is a count per auction type.
type TypeCount struct {
	Type      string `json:"type"`
	TypeLabel string `json:"typeLabel,omitempty"` // display name of a custom type, absent for built-ins
	Count     int    `json:"count"`
}

// DashboardBucket is one point of the auction-count series.
type DashboardBucket struct {
	Start  string      `json:"start"` // local date YYYY-MM-DD of the bucket's first day
	Count  int         `json:"count"`
	ByType []TypeCount `json:"byType"`
}

// DashboardAuctions counts the auctions of the filter.
type DashboardAuctions struct {
	Total  int               `json:"total"`
	ByType []TypeCount       `json:"byType"`
	Series []DashboardBucket `json:"series"`
}

// MoneyTotal is Σ original_amount of the bids in one currency (minor units as received).
type MoneyTotal struct {
	Currency string `json:"currency"`
	Amount   int64  `json:"amount"`
}

// DashboardTotals: ChannelPoints + Donations + Manual = Points (negative manual
// corrections included).
type DashboardTotals struct {
	Points        int64        `json:"points"`
	ChannelPoints int64        `json:"channelPoints"`
	Donations     int64        `json:"donations"`
	Manual        int64        `json:"manual"`
	Money         []MoneyTotal `json:"money"`
}

// DayCount is the number of original bids on one local date.
type DayCount struct {
	Date string `json:"date"` // YYYY-MM-DD in the requested zone
	Bids int    `json:"bids"`
}

// DashboardActivity: Days lists only days with bids; Weekdays has 7 entries, Monday first.
type DashboardActivity struct {
	Days     []DayCount `json:"days"`
	Weekdays []int      `json:"weekdays"`
}

// DashboardSummary answers GET /api/v1/dashboard/summary.
type DashboardSummary struct {
	Range         DashboardRange    `json:"range"`
	Auctions      DashboardAuctions `json:"auctions"`
	Totals        DashboardTotals   `json:"totals"`
	ActiveViewers int               `json:"activeViewers"`
	Activity      DashboardActivity `json:"activity"`
}

// ViewerStat is one viewer (non-staff participant) over the filter. ParticipantID is
// omitted for moderators, who cannot open viewer profiles (PD5-6).
type ViewerStat struct {
	ParticipantID string `json:"participantId,omitempty"`
	Nickname      string `json:"nickname"`
	Source        string `json:"source"`
	Amount        int64  `json:"amount"`
	Bids          int    `json:"bids"` // original bids (a split bid counts once)
	Auctions      int    `json:"auctions"`
	Wins          int    `json:"wins"`
	LongestStreak int    `json:"longestStreak"`
	CurrentStreak int    `json:"currentStreak"`
}

// DashboardViewers answers GET /api/v1/dashboard/viewers (≤ 100).
type DashboardViewers struct {
	Items []ViewerStat `json:"items"`
}

// LotStat is one "same lot" group of a lot type over the filter.
type LotStat struct {
	Key      string `json:"key"` // history lot key (m5-design §2.3)
	Name     string `json:"name"`
	Type     string `json:"type"`
	Links    []Link `json:"links"`
	Auctions int    `json:"auctions"`
	Bidders  int    `json:"bidders"`
	Amount   int64  `json:"amount"`
	Wins     int    `json:"wins"`
}

// DashboardLots answers GET /api/v1/dashboard/lots?lotType= (≤ 50).
type DashboardLots struct {
	Items []LotStat `json:"items"`
}

// WinnerRow is one auction of the filter that has a winner.
type WinnerRow struct {
	AuctionID   string    `json:"auctionId"`
	AuctionName string    `json:"auctionName"`
	Type        string    `json:"type"`
	TypeLabel   string    `json:"typeLabel,omitempty"` // display name of a custom type, absent for built-ins
	LotName     string    `json:"lotName"`
	Method      string    `json:"method"`             // topBid | wheel | dropout | battle
	ChanceBp    *int      `json:"chanceBp,omitempty"` // absent when the pool is unknown or 0
	Total       int64     `json:"total"`
	EndedAt     time.Time `json:"endedAt"`
}

// DashboardWinners answers GET /api/v1/dashboard/winners (≤ 50, newest first).
type DashboardWinners struct {
	Items      []WinnerRow `json:"items"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

// ViewerMatch is one result of the viewer search.
type ViewerMatch struct {
	ParticipantID string `json:"participantId"`
	Nickname      string `json:"nickname"`
	Source        string `json:"source"`
}

// ViewerSearch answers GET /api/v1/dashboard/viewers/search?q= (prefix, ≤ 20).
type ViewerSearch struct {
	Items []ViewerMatch `json:"items"`
}

// ViewerBid is one bid record of a viewer in an ended auction. Message is the viewer's text
// while it is kept; MessageExpired says it was deleted after 12 months.
type ViewerBid struct {
	AuctionID      string    `json:"auctionId"`
	AuctionName    string    `json:"auctionName"`
	AuctionHidden  bool      `json:"auctionHidden"`
	EndedAt        time.Time `json:"endedAt"`
	LotNumber      int       `json:"lotNumber"`
	LotName        string    `json:"lotName"`
	Amount         int64     `json:"amount"`
	Source         string    `json:"source"`
	CreatedAt      time.Time `json:"createdAt"`
	Message        string    `json:"message,omitempty"`
	MessageExpired bool      `json:"messageExpired"`
}

// ViewerProfile answers GET /api/v1/dashboard/viewers/{participantId} (all time, ended
// auctions only; ≤ 50 bids per page, newest first).
type ViewerProfile struct {
	ParticipantID string      `json:"participantId"`
	Nickname      string      `json:"nickname"`
	Source        string      `json:"source"`
	Erased        bool        `json:"erased"`
	FirstBidAt    *time.Time  `json:"firstBidAt,omitempty"`
	LastBidAt     *time.Time  `json:"lastBidAt,omitempty"`
	Amount        int64       `json:"amount"`
	Bids          int         `json:"bids"`
	Auctions      int         `json:"auctions"`
	Wins          int         `json:"wins"`
	Items         []ViewerBid `json:"items"`
	NextCursor    string      `json:"nextCursor,omitempty"`
}
