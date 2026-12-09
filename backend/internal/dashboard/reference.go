// Package dashboard is the streamer dashboard (M5-05, M5-06; m5-design §5).
//
// reference.go is the Go reference implementation of every figure of §5.2, computed
// directly from the final snapshots of ended auctions (rule V5). The dashboard's SQL reads
// the history read models; the reconciliation test (dashboard/reconcile_test.go, M5 PR 9)
// requires both to produce exactly the same numbers. The reference is pure and does not use
// history.Build, so a bug in the projection cannot hide in both; it shares only the
// definitions that the domain owns (auction.Bid.TextKey, auction.Effective) and the lot key
// (history.LotKey).
package dashboard

import (
	"cmp"
	"fmt"
	"math/bits"
	"slices"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/history"
)

// Bucket is the auction-count series bucket.
type Bucket string

const (
	BucketWeek  Bucket = "week"  // ISO weeks: Monday 00:00 local
	BucketMonth Bucket = "month" // the 1st 00:00 local
)

// Filter is the common filter F of §5.2.
type Filter struct {
	From, To time.Time      // ended_at ∈ [From, To)
	Type     string         // auctions.type; "" = every type
	Loc      *time.Location // the tz parameter, for bucketing only; nil = UTC
	Bucket   Bucket         // series bucket; "" = week
	// LotType selects the popular-lots figure (lot.Type, else the auction's type). "" = the
	// figure is not computed (Figures.Lots is nil).
	LotType string
}

// Figures are every figure of §5.2 for one filter, untruncated: the endpoints return the
// first 100 viewers / 50 lots / 50 winners in their sort order; the reconciliation test
// sorts these the same way before comparing.
type Figures struct {
	Auctions      AuctionCounts
	Totals        Totals
	ActiveViewers int
	Activity      Activity
	Viewers       []ViewerStat // by participant id
	Lots          []LotStat    // by lot key; nil when Filter.LotType is ""
	Winners       []WinnerRow  // newest first: ended_at desc, auction id desc
}

// AuctionCounts: count(*) of F, by type, and the series of buckets.
type AuctionCounts struct {
	Total  int
	ByType map[string]int
	// Series has one entry per bucket that holds at least one auction, oldest first. A
	// bucket is date_trunc('week'|'month', ended_at AT TIME ZONE tz), named by its local
	// start date "YYYY-MM-DD".
	Series []SeriesBucket
}

// SeriesBucket is one bucket of the auction-count series.
type SeriesBucket struct {
	Start  string // local date of the bucket's first day, "2006-01-02"
	Count  int
	ByType map[string]int
}

// Totals are the point figures over the bids of F.
type Totals struct {
	Points        int64 // Σ amount of every bid record, negative manual corrections and staff bids included; = Σ auctions.total
	ChannelPoints int64 // source counts as channel points (IsChannelPoints)
	Donations     int64 // any other source except manual
	Manual        int64 // source = manual; the three add up to Points
	// Money is Σ original_amount per currency over the bids that have a currency (a bid
	// with a currency and no original amount adds 0). Empty until M7.
	Money map[string]int64
}

// Activity counts original bids by the local date and weekday of their created_at.
type Activity struct {
	// Days has one entry per local date with at least one bid, in date order: the number
	// of distinct text keys among the bids created that day (viewer and manual bids alike).
	Days []DayCount
	// Weekdays[0] is Monday … Weekdays[6] Sunday: the Days counts summed per ISO weekday.
	Weekdays [7]int
}

// DayCount is one day of activity.
type DayCount struct {
	Date string // "2006-01-02", local
	Bids int
}

// ViewerStat is one viewer (a non-staff participant with at least one bid in F).
type ViewerStat struct {
	ParticipantID string
	Amount        int64 // Σ amount of the viewer's bid records
	Bids          int   // distinct text keys of the viewer's bids (a split bid counts once, PD5-11)
	Auctions      int   // auctions of F with ≥ 1 bid record of the viewer
	Wins          int   // auctions where the viewer has a bid record in the winning lot
	// LongestStreak is the longest run of consecutive auctions of F (ordered by ended_at,
	// id) that the viewer joined; CurrentStreak the run that ends at the latest auction of
	// F, 0 if the viewer is not in it (PD5-12).
	LongestStreak int
	CurrentStreak int
}

// LotStat is one popular-lot group: the lots of F with lot type Filter.LotType that share
// a lot key.
type LotStat struct {
	Key      string
	Name     string         // of the latest lot: ended_at desc, auction id desc, lot number asc
	Type     string         // = Filter.LotType
	Links    []auction.Link // of the same latest lot
	Auctions int            // distinct auctions
	Bidders  int            // distinct viewers with a bid record in these lots
	Amount   int64          // Σ lot totals
	Wins     int            // lots of the group that won
}

// WinnerRow is one auction of F with a winner (method topBid or wheel).
type WinnerRow struct {
	AuctionID   string
	AuctionName string
	Type        string
	LotName     string // Winner.LotName, the name at the end
	Method      auction.EndMethod
	ChanceBp    *int  // Winner.Effective / Winner.PoolTotal in basis points, half up; nil when PoolTotal = 0
	Total       int64 // Winner.Total
	EndedAt     time.Time
}

// IsChannelPoints reports whether bids of the source count as channel points (§5.2:
// twitch; kick and vkvideo when those integrations exist). The SQL uses the same list.
func IsChannelPoints(s auction.Source) bool {
	switch s {
	case auction.SourceTwitch, "kick", "vkvideo":
		return true
	}
	return false
}

// Reference computes every figure of §5.2 from the final snapshots of one streamer's
// auctions. Snapshots that are not ended, or outside the filter, are skipped. staff reports
// whether a participant is staff (a "user:" key, PD5-10); nil means nobody is. Pure.
func Reference(snapshots []auction.Auction, staff func(participantID string) bool, f Filter) (Figures, error) {
	if f.Loc == nil {
		f.Loc = time.UTC
	}
	switch f.Bucket {
	case "":
		f.Bucket = BucketWeek
	case BucketWeek, BucketMonth:
	default:
		return Figures{}, fmt.Errorf("dashboard: unknown bucket %q", f.Bucket)
	}
	if staff == nil {
		staff = func(string) bool { return false }
	}

	// F, ordered by (ended_at, id) for the streaks.
	var inF []*auction.Auction
	for i := range snapshots {
		a := &snapshots[i]
		if a.Status != auction.StatusEnded || a.EndedAt.Before(f.From) || !a.EndedAt.Before(f.To) {
			continue
		}
		if f.Type != "" && a.Type != f.Type {
			continue
		}
		inF = append(inF, a)
	}
	slices.SortFunc(inF, func(x, y *auction.Auction) int {
		return cmp.Or(x.EndedAt.Compare(y.EndedAt), cmp.Compare(x.ID, y.ID))
	})

	out := Figures{
		Auctions: AuctionCounts{ByType: map[string]int{}},
		Totals:   Totals{Money: map[string]int64{}},
	}
	series := map[string]*SeriesBucket{}
	dayTexts := map[string]map[string]struct{}{}
	type viewerAgg struct {
		ViewerStat
		texts  map[string]struct{}
		joined []int // positions in inF, ascending
	}
	viewers := map[string]*viewerAgg{}

	for pos, a := range inF {
		out.Auctions.Total++
		out.Auctions.ByType[a.Type]++
		start := bucketStart(a.EndedAt.In(f.Loc), f.Bucket)
		b := series[start]
		if b == nil {
			b = &SeriesBucket{Start: start, ByType: map[string]int{}}
			series[start] = b
		}
		b.Count++
		b.ByType[a.Type]++

		winnerLot := winnerLotID(a)
		if winnerLot != "" {
			out.Winners = append(out.Winners, winnerRow(a))
		}
		for _, l := range a.Lots {
			for _, bid := range l.Bids {
				out.Totals.Points += bid.Amount
				switch {
				case bid.Source == auction.SourceManual:
					out.Totals.Manual += bid.Amount
				case IsChannelPoints(bid.Source):
					out.Totals.ChannelPoints += bid.Amount
				default:
					out.Totals.Donations += bid.Amount
				}
				if bid.Currency != "" {
					var v int64
					if bid.OriginalAmount != nil {
						v = *bid.OriginalAmount
					}
					out.Totals.Money[bid.Currency] += v
				}
				day := bid.CreatedAt.In(f.Loc).Format(time.DateOnly)
				if dayTexts[day] == nil {
					dayTexts[day] = map[string]struct{}{}
				}
				dayTexts[day][bid.TextKey()] = struct{}{}

				if staff(bid.ParticipantID) {
					continue
				}
				v := viewers[bid.ParticipantID]
				if v == nil {
					v = &viewerAgg{ViewerStat: ViewerStat{ParticipantID: bid.ParticipantID}, texts: map[string]struct{}{}}
					viewers[bid.ParticipantID] = v
				}
				v.Amount += bid.Amount
				v.texts[a.ID+"\x00"+bid.TextKey()] = struct{}{}
				if n := len(v.joined); n == 0 || v.joined[n-1] != pos {
					v.joined = append(v.joined, pos)
					v.Auctions++
				}
			}
		}
		if winnerLot != "" {
			l, _ := a.Lot(winnerLot)
			seen := map[string]bool{}
			for _, bid := range l.Bids {
				if v := viewers[bid.ParticipantID]; v != nil && !seen[bid.ParticipantID] {
					seen[bid.ParticipantID] = true
					v.Wins++
				}
			}
		}
	}

	// series, activity
	for _, b := range series {
		out.Auctions.Series = append(out.Auctions.Series, *b)
	}
	slices.SortFunc(out.Auctions.Series, func(x, y SeriesBucket) int { return cmp.Compare(x.Start, y.Start) })
	for day, texts := range dayTexts {
		out.Activity.Days = append(out.Activity.Days, DayCount{Date: day, Bids: len(texts)})
		d, err := time.Parse(time.DateOnly, day)
		if err != nil {
			return Figures{}, err
		}
		out.Activity.Weekdays[isoWeekday(d)-1] += len(texts)
	}
	slices.SortFunc(out.Activity.Days, func(x, y DayCount) int { return cmp.Compare(x.Date, y.Date) })

	// viewers
	last := len(inF) - 1
	for _, v := range viewers {
		v.Bids = len(v.texts)
		run := 0
		for i, p := range v.joined {
			if i > 0 && p == v.joined[i-1]+1 {
				run++
			} else {
				run = 1
			}
			v.LongestStreak = max(v.LongestStreak, run)
		}
		if n := len(v.joined); n > 0 && v.joined[n-1] == last {
			v.CurrentStreak = run
		}
		out.Viewers = append(out.Viewers, v.ViewerStat)
	}
	slices.SortFunc(out.Viewers, func(x, y ViewerStat) int { return cmp.Compare(x.ParticipantID, y.ParticipantID) })
	out.ActiveViewers = len(out.Viewers)

	// winners: newest first
	slices.SortFunc(out.Winners, func(x, y WinnerRow) int {
		return cmp.Or(y.EndedAt.Compare(x.EndedAt), cmp.Compare(y.AuctionID, x.AuctionID))
	})

	if f.LotType != "" {
		out.Lots = popularLots(inF, staff, f.LotType)
	}
	return out, nil
}

// popularLots groups the lots of F whose type (lot.Type, else the auction's) is lotType by
// history.LotKey.
func popularLots(inF []*auction.Auction, staff func(string) bool, lotType string) []LotStat {
	type group struct {
		LotStat
		auctions map[string]struct{}
		bidders  map[string]struct{}
		// the latest lot, for name and links
		latestAt  time.Time
		latestAID string
		latestNum int
	}
	groups := map[string]*group{}
	for _, a := range inF {
		won := winnerLotID(a)
		for _, l := range a.Lots {
			typ := l.Type
			if typ == "" {
				typ = a.Type
			}
			if typ != lotType {
				continue
			}
			key := history.LotKey(l)
			g := groups[key]
			if g == nil {
				g = &group{
					LotStat:  LotStat{Key: key, Type: lotType},
					auctions: map[string]struct{}{}, bidders: map[string]struct{}{},
				}
				groups[key] = g
			}
			g.auctions[a.ID] = struct{}{}
			g.Amount += l.Total
			if l.ID == won {
				g.Wins++
			}
			for _, b := range l.Bids {
				if !staff(b.ParticipantID) {
					g.bidders[b.ParticipantID] = struct{}{}
				}
			}
			newer := g.latestAID == "" || cmp.Or(a.EndedAt.Compare(g.latestAt), cmp.Compare(a.ID, g.latestAID),
				cmp.Compare(g.latestNum, l.Number)) > 0
			if newer {
				g.latestAt, g.latestAID, g.latestNum = a.EndedAt, a.ID, l.Number
				g.Name, g.Links = l.Name, slices.Clone(l.Links)
			}
		}
	}
	out := make([]LotStat, 0, len(groups))
	for _, g := range groups {
		g.Auctions, g.Bidders = len(g.auctions), len(g.bidders)
		out = append(out, g.LotStat)
	}
	slices.SortFunc(out, func(x, y LotStat) int { return cmp.Compare(x.Key, y.Key) })
	return out
}

// winnerLotID is the winning lot of an ended auction, "" for method none.
func winnerLotID(a *auction.Auction) string {
	if w := a.Winner; w != nil && (w.Method == auction.EndTopBid || w.Method == auction.EndWheel) {
		return w.LotID
	}
	return ""
}

func winnerRow(a *auction.Auction) WinnerRow {
	w := a.Winner
	return WinnerRow{
		AuctionID: a.ID, AuctionName: a.Name, Type: a.Type, LotName: w.LotName, Method: w.Method,
		ChanceBp: ChanceBp(w.Effective, w.PoolTotal), Total: w.Total, EndedAt: a.EndedAt,
	}
}

// ChanceBp is effective/pool in basis points rounded half up (§2.2 "winner chance"); nil
// when pool ≤ 0. Uses 128-bit arithmetic so 9999 bp locked pools up to math.MaxInt64 never
// overflow.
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

// bucketStart is date_trunc('week'|'month', local) as a local date.
func bucketStart(local time.Time, b Bucket) string {
	y, m, d := local.Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if b == BucketMonth {
		return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
	}
	return day.AddDate(0, 0, 1-isoWeekday(day)).Format(time.DateOnly)
}

// isoWeekday is 1 for Monday … 7 for Sunday.
func isoWeekday(t time.Time) int {
	if wd := int(t.Weekday()); wd != 0 {
		return wd
	}
	return 7
}
