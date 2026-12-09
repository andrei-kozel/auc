package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/history"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// SQL of the figures of §5.2 over the history read models. Every figure query selects the
// auctions of the filter F in the CTE f (the streamer's ended auctions with ended_at in
// [$2, $3) and, when $4 ≠ '', type $4) and joins the read-model rows to it, so the auction
// counts, the bid figures and the viewer figures always describe the same set of auctions.
// F also requires history_version IS NOT NULL: an auction that ended seconds ago and is not
// projected yet is left out of every figure until its rows exist (As built, M5 PR 9).

const filterF = `a.streamer_id = $1 AND a.status = 'ended' AND a.history_version IS NOT NULL
	   AND a.ended_at >= $2 AND a.ended_at < $3 AND ($4::text = '' OR a.type = $4)`

const cteF = `f AS (SELECT a.id FROM auctions a WHERE ` + filterF + `)`

// Summary: auction counts per bucket and type ($5 = week|month, $6 = time zone), with the
// type label of the group's latest auction (a custom type's name, empty for built-ins).
const qSeries = `
SELECT to_char(date_trunc($5::text, a.ended_at AT TIME ZONE $6::text), 'YYYY-MM-DD'), a.type, count(*),
       (array_agg(a.type_label ORDER BY a.ended_at DESC, a.id DESC))[1]
  FROM auctions a
 WHERE ` + filterF + `
 GROUP BY 1, 2`

// Summary: point totals ($5 = the channel-point sources).
const qTotals = `
WITH ` + cteF + `
SELECT coalesce(sum(hb.amount), 0)::bigint,
       coalesce(sum(hb.amount) FILTER (WHERE hb.source = ANY($5::text[])), 0)::bigint,
       coalesce(sum(hb.amount) FILTER (WHERE hb.source <> 'manual' AND NOT hb.source = ANY($5::text[])), 0)::bigint,
       coalesce(sum(hb.amount) FILTER (WHERE hb.source = 'manual'), 0)::bigint
  FROM history_bids hb JOIN f ON f.id = hb.auction_id
 WHERE hb.streamer_id = $1 AND hb.ended_at >= $2 AND hb.ended_at < $3`

// Summary: money per currency.
const qMoney = `
WITH ` + cteF + `
SELECT hb.currency, coalesce(sum(hb.original_amount), 0)::bigint
  FROM history_bids hb JOIN f ON f.id = hb.auction_id
 WHERE hb.streamer_id = $1 AND hb.ended_at >= $2 AND hb.ended_at < $3 AND hb.currency IS NOT NULL
 GROUP BY hb.currency`

// Summary: original bids per local date of created_at ($5 = time zone). DISTINCT first,
// then count: a hash aggregate instead of sorting every bid for count(DISTINCT).
const qActivity = `
WITH ` + cteF + `
SELECT d, count(*)
  FROM (SELECT DISTINCT to_char((hb.created_at AT TIME ZONE $5::text)::date, 'YYYY-MM-DD') AS d, hb.text_key
          FROM history_bids hb JOIN f ON f.id = hb.auction_id
         WHERE hb.streamer_id = $1 AND hb.ended_at >= $2 AND hb.ended_at < $3) x
 GROUP BY d`

// Summary: active viewers.
const qActiveViewers = `
WITH ` + cteF + `
SELECT count(DISTINCT hp.participant_id)
  FROM history_participants hp JOIN f ON f.id = hp.auction_id
 WHERE hp.streamer_id = $1 AND NOT hp.staff AND hp.ended_at >= $2 AND hp.ended_at < $3`

// Viewers: per viewer amount, bids, auctions, wins and the streaks (gaps and islands over
// the auctions of F numbered by (ended_at, id)). %s is the ORDER BY of the sort.
const qViewers = `
WITH fp AS (
  SELECT a.id, row_number() OVER (ORDER BY a.ended_at, a.id) AS pos
    FROM auctions a WHERE ` + filterF + `),
j AS (
  SELECT hp.participant_id, fp.pos, hp.amount, hp.bids, hp.won,
         fp.pos - row_number() OVER (PARTITION BY hp.participant_id ORDER BY fp.pos) AS grp
    FROM history_participants hp JOIN fp ON fp.id = hp.auction_id
   WHERE hp.streamer_id = $1 AND NOT hp.staff AND hp.ended_at >= $2 AND hp.ended_at < $3),
runs AS (
  SELECT participant_id, count(*) AS len, max(pos) AS last_pos FROM j GROUP BY participant_id, grp),
streaks AS (
  SELECT participant_id, max(len) AS longest,
         coalesce(max(len) FILTER (WHERE last_pos = (SELECT max(pos) FROM fp)), 0) AS current
    FROM runs GROUP BY participant_id),
agg AS (
  SELECT participant_id, sum(amount)::bigint AS amount, sum(bids)::bigint AS bids, count(*) AS auctions,
         count(*) FILTER (WHERE won) AS wins
    FROM j GROUP BY participant_id)
SELECT agg.participant_id::text, p.nickname, p.source, p.erased_at IS NOT NULL,
       agg.amount, agg.bids, agg.auctions, agg.wins, s.longest, s.current
  FROM agg JOIN streaks s USING (participant_id) JOIN participants p ON p.id = agg.participant_id
 ORDER BY %s
 LIMIT 100`

// Popular lots of one lot type ($5). %s is the ORDER BY of the sort.
const qLots = `
WITH ` + cteF + `,
l AS (
  SELECT hl.auction_id, hl.lot_id, hl.lot_key, hl.number, hl.name, hl.links, hl.total, hl.won, hl.ended_at
    FROM history_lots hl JOIN f ON f.id = hl.auction_id
   WHERE hl.streamer_id = $1 AND hl.type = $5 AND hl.ended_at >= $2 AND hl.ended_at < $3),
b AS (
  SELECT l.lot_key, count(DISTINCT hb.participant_id) AS bidders
    FROM l JOIN history_bids hb ON hb.auction_id = l.auction_id AND hb.lot_id = l.lot_id AND NOT hb.staff
   WHERE hb.streamer_id = $1 AND hb.ended_at >= $2 AND hb.ended_at < $3
   GROUP BY l.lot_key),
g AS (
  SELECT l.lot_key,
         (array_agg(l.name ORDER BY l.ended_at DESC, l.auction_id DESC, l.number))[1] AS name,
         (array_agg(l.links ORDER BY l.ended_at DESC, l.auction_id DESC, l.number))[1] AS links,
         count(DISTINCT l.auction_id) AS auctions, sum(l.total)::bigint AS amount,
         count(*) FILTER (WHERE l.won) AS wins
    FROM l GROUP BY l.lot_key)
SELECT g.lot_key, g.name, g.links, g.auctions, coalesce(b.bidders, 0) AS bidders, g.amount, g.wins
  FROM g LEFT JOIN b USING (lot_key)
 ORDER BY %s
 LIMIT 50`

// Winners, newest first, keyset by (ended_at, id) < ($5, $6) when $5 is not null.
const qWinners = `
SELECT a.id::text, a.name, a.type, a.type_label, coalesce(a.winner_name, ''), a.end_method,
       coalesce(a.winner_effective, 0), coalesce(a.winner_pool, 0), coalesce(a.winner_total, 0), a.ended_at
  FROM auctions a
 WHERE ` + filterF + ` AND a.end_method IN ('topBid', 'wheel')
   AND ($5::timestamptz IS NULL OR (a.ended_at, a.id) < ($5::timestamptz, $6::uuid))
 ORDER BY a.ended_at DESC, a.id DESC
 LIMIT $7`

// Viewer search: prefix of lower(nickname) ($2 is the escaped prefix), viewers only.
const qSearch = `
SELECT id::text, nickname, source
  FROM participants
 WHERE streamer_id = $1 AND lower(nickname) LIKE lower($2::text) || '%' ESCAPE '\'
   AND erased_at IS NULL AND source_user_key NOT LIKE 'user:%'
 ORDER BY lower(nickname) COLLATE "C", id
 LIMIT 20`

const qParticipant = `
SELECT p.nickname, p.source, p.erased_at IS NOT NULL
  FROM participants p WHERE p.streamer_id = $1 AND p.id = $2`

const qProfileTotals = `
SELECT coalesce(sum(amount), 0)::bigint, coalesce(sum(bids), 0)::bigint, count(*), count(*) FILTER (WHERE won)
  FROM history_participants WHERE streamer_id = $1 AND participant_id = $2`

const qProfileSpan = `
SELECT min(created_at), max(created_at) FROM history_bids WHERE streamer_id = $1 AND participant_id = $2`

// Profile bids, newest first, keyset by (created_at, bid_id) < ($3, $4) when $3 is not null.
// $5 is now: a message is shown while its bid_texts row has not expired; messageExpired says
// it is gone because of the 12-month retention.
const qProfileBids = `
WITH page AS (
  SELECT hb.bid_id, hb.auction_id, hb.lot_id, hb.text_key, hb.ended_at, hb.amount, hb.source, hb.created_at
    FROM history_bids hb
   WHERE hb.streamer_id = $1 AND hb.participant_id = $2
     AND ($3::timestamptz IS NULL OR (hb.created_at, hb.bid_id) < ($3::timestamptz, $4::uuid))
   ORDER BY hb.created_at DESC, hb.bid_id DESC
   LIMIT $6)
SELECT hb.bid_id::text, hb.auction_id::text, a.name, a.public_hidden, hb.ended_at, hl.number, hl.name,
       hb.amount, hb.source, hb.created_at,
       CASE WHEN t.expires_at > $5 THEN t.message END,
       CASE WHEN t.bid_id IS NULL THEN hb.created_at <= $5::timestamptz - interval '12 months'
            ELSE t.expires_at <= $5 END
  FROM page hb
  JOIN auctions a ON a.id = hb.auction_id
  JOIN history_lots hl ON hl.auction_id = hb.auction_id AND hl.lot_id = hb.lot_id
  LEFT JOIN bid_texts t ON t.bid_id = hb.text_key
 ORDER BY hb.created_at DESC, hb.bid_id DESC`

// ChannelPointSources are the bid sources that count as channel points (§5.2); the SQL and
// IsChannelPoints use this list.
var ChannelPointSources = []string{string(auction.SourceTwitch), "kick", "vkvideo"}

// Store reads the dashboard figures.
type Store struct {
	pool *pgxpool.Pool
	page int // page size of the paged lists (DefaultPage; tests use less)
}

// NewStore returns a Store on pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool, page: DefaultPage} }

// Query is a figure filter as the handlers parse it.
type Query struct {
	StreamerID string
	From, To   time.Time
	Type       string // "" = every type
	TZ         string // IANA zone for bucketing
	Bucket     Bucket
	LotType    string
	Sort       string
	Cursor     *Cursor
}

// Cursor is a keyset position: a time and a uuid.
type Cursor struct {
	At time.Time
	ID string
}

func (q Query) args() []any { return []any{q.StreamerID, q.From, q.To, q.Type} }

// readTx runs f in a read-only repeatable-read transaction, so the queries of one response
// see one state of the read models.
func (s *Store) readTx(ctx context.Context, f func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, f)
}

// Summary answers the summary figures (auctions, totals, active viewers, activity).
func (s *Store) Summary(ctx context.Context, q Query) (dto.DashboardSummary, error) {
	out := dto.DashboardSummary{
		Range:    dto.DashboardRange{From: q.From.UTC(), To: q.To.UTC(), TZ: q.TZ, Type: q.Type, Bucket: string(q.Bucket)},
		Auctions: dto.DashboardAuctions{ByType: []dto.TypeCount{}, Series: []dto.DashboardBucket{}},
		Totals:   dto.DashboardTotals{Money: []dto.MoneyTotal{}},
		Activity: dto.DashboardActivity{Days: []dto.DayCount{}, Weekdays: make([]int, 7)},
	}
	err := s.readTx(ctx, func(tx pgx.Tx) error {
		// series and counts
		rows, err := tx.Query(ctx, qSeries, append(q.args(), string(q.Bucket), q.TZ)...)
		if err != nil {
			return err
		}
		byType := map[string]int{}
		series := map[string]map[string]int{}
		// labels: each type's label from its latest bucket, which holds its latest auction
		// (buckets are named by their local start date, so they order as strings).
		labels, labelAt := map[string]string{}, map[string]string{}
		var start, typ, label string
		var n int
		if _, err := pgx.ForEachRow(rows, []any{&start, &typ, &n, &label}, func() error {
			out.Auctions.Total += n
			byType[typ] += n
			if series[start] == nil {
				series[start] = map[string]int{}
			}
			series[start][typ] += n
			if at, seen := labelAt[typ]; !seen || start > at {
				labels[typ], labelAt[typ] = label, start
			}
			return nil
		}); err != nil {
			return err
		}
		out.Auctions.ByType = typeCounts(byType, labels)
		for _, start := range sortedKeys(series) {
			b := dto.DashboardBucket{Start: start, ByType: typeCounts(series[start], labels)}
			for _, c := range b.ByType {
				b.Count += c.Count
			}
			out.Auctions.Series = append(out.Auctions.Series, b)
		}

		// totals
		t := &out.Totals
		if err := tx.QueryRow(ctx, qTotals, append(q.args(), ChannelPointSources)...).
			Scan(&t.Points, &t.ChannelPoints, &t.Donations, &t.Manual); err != nil {
			return err
		}
		rows, err = tx.Query(ctx, qMoney, q.args()...)
		if err != nil {
			return err
		}
		money := map[string]int64{}
		var cur string
		var amount int64
		if _, err := pgx.ForEachRow(rows, []any{&cur, &amount}, func() error { money[cur] = amount; return nil }); err != nil {
			return err
		}
		for _, c := range sortedKeys(money) {
			t.Money = append(t.Money, dto.MoneyTotal{Currency: c, Amount: money[c]})
		}

		// active viewers
		if err := tx.QueryRow(ctx, qActiveViewers, q.args()...).Scan(&out.ActiveViewers); err != nil {
			return err
		}

		// activity
		rows, err = tx.Query(ctx, qActivity, append(q.args(), q.TZ)...)
		if err != nil {
			return err
		}
		var day string
		if _, err := pgx.ForEachRow(rows, []any{&day, &n}, func() error {
			out.Activity.Days = append(out.Activity.Days, dto.DayCount{Date: day, Bids: n})
			d, err := time.Parse(time.DateOnly, day)
			if err != nil {
				return err
			}
			out.Activity.Weekdays[isoWeekday(d)-1] += n
			return nil
		}); err != nil {
			return err
		}
		sortDays(out.Activity.Days)
		return nil
	})
	if err != nil {
		return dto.DashboardSummary{}, fmt.Errorf("dashboard: summary: %w", err)
	}
	return out, nil
}

// viewerOrders are the ORDER BY clauses of the viewer sorts: the figure descending, then
// amount descending, then participant id (byte order, like the reference's string order).
var viewerOrders = map[string]string{
	dto.ViewerSortAmount:   "agg.amount DESC, agg.participant_id",
	dto.ViewerSortBids:     "agg.bids DESC, agg.amount DESC, agg.participant_id",
	dto.ViewerSortAuctions: "agg.auctions DESC, agg.amount DESC, agg.participant_id",
	dto.ViewerSortWins:     "agg.wins DESC, agg.amount DESC, agg.participant_id",
}

// Viewers answers the first 100 viewers in q.Sort order. withIDs = false leaves out the
// participant ids (moderators).
func (s *Store) Viewers(ctx context.Context, q Query, withIDs bool) (dto.DashboardViewers, error) {
	order, ok := viewerOrders[q.Sort]
	if !ok {
		return dto.DashboardViewers{}, fmt.Errorf("dashboard: unknown viewer sort %q", q.Sort)
	}
	out := dto.DashboardViewers{Items: []dto.ViewerStat{}}
	rows, err := s.pool.Query(ctx, fmt.Sprintf(qViewers, order), q.args()...)
	if err != nil {
		return out, fmt.Errorf("dashboard: viewers: %w", err)
	}
	var (
		v      dto.ViewerStat
		erased bool
		bids   int64
	)
	_, err = pgx.ForEachRow(rows, []any{&v.ParticipantID, &v.Nickname, &v.Source, &erased, &v.Amount, &bids,
		&v.Auctions, &v.Wins, &v.LongestStreak, &v.CurrentStreak}, func() error {
		item := v
		item.Bids = int(bids)
		if erased {
			item.Nickname = dto.Anonymous
		}
		if !withIDs {
			item.ParticipantID = ""
		}
		out.Items = append(out.Items, item)
		return nil
	})
	if err != nil {
		return dto.DashboardViewers{}, fmt.Errorf("dashboard: viewers: %w", err)
	}
	return out, nil
}

// lotOrders are the ORDER BY clauses of the lot sorts: the figure descending, then the
// number of auctions descending, then the key in byte order.
var lotOrders = map[string]string{
	dto.LotSortAuctions: `g.auctions DESC, g.lot_key COLLATE "C"`,
	dto.LotSortBidders:  `bidders DESC, g.auctions DESC, g.lot_key COLLATE "C"`,
	dto.LotSortAmount:   `g.amount DESC, g.auctions DESC, g.lot_key COLLATE "C"`,
	dto.LotSortWins:     `g.wins DESC, g.auctions DESC, g.lot_key COLLATE "C"`,
}

// Lots answers the first 50 popular-lot groups of q.LotType in q.Sort order.
func (s *Store) Lots(ctx context.Context, q Query) (dto.DashboardLots, error) {
	order, ok := lotOrders[q.Sort]
	if !ok {
		return dto.DashboardLots{}, fmt.Errorf("dashboard: unknown lot sort %q", q.Sort)
	}
	out := dto.DashboardLots{Items: []dto.LotStat{}}
	rows, err := s.pool.Query(ctx, fmt.Sprintf(qLots, order), append(q.args(), q.LotType)...)
	if err != nil {
		return out, fmt.Errorf("dashboard: lots: %w", err)
	}
	var (
		l     dto.LotStat
		links []byte
	)
	_, err = pgx.ForEachRow(rows, []any{&l.Key, &l.Name, &links, &l.Auctions, &l.Bidders, &l.Amount, &l.Wins}, func() error {
		item := l
		item.Type = q.LotType
		item.Links = []dto.Link{}
		if err := json.Unmarshal(links, &item.Links); err != nil {
			return err
		}
		if item.Links == nil {
			item.Links = []dto.Link{}
		}
		out.Items = append(out.Items, item)
		return nil
	})
	if err != nil {
		return dto.DashboardLots{}, fmt.Errorf("dashboard: lots: %w", err)
	}
	return out, nil
}

// DefaultPage is the page size of the winners list and of a viewer's bids.
const DefaultPage = 50

// Winners answers one page of the auctions of F with a winner, newest first.
func (s *Store) Winners(ctx context.Context, q Query) (dto.DashboardWinners, error) {
	out := dto.DashboardWinners{Items: []dto.WinnerRow{}}
	var at *time.Time
	var id *string
	if q.Cursor != nil {
		at, id = &q.Cursor.At, &q.Cursor.ID
	}
	rows, err := s.pool.Query(ctx, qWinners, append(q.args(), at, id, s.page+1)...)
	if err != nil {
		return out, fmt.Errorf("dashboard: winners: %w", err)
	}
	var (
		w         dto.WinnerRow
		eff, pool int64
	)
	_, err = pgx.ForEachRow(rows, []any{&w.AuctionID, &w.AuctionName, &w.Type, &w.TypeLabel, &w.LotName, &w.Method, &eff, &pool, &w.Total, &w.EndedAt}, func() error {
		item := w
		item.EndedAt = item.EndedAt.UTC()
		item.ChanceBp = history.ChanceBp(eff, pool)
		out.Items = append(out.Items, item)
		return nil
	})
	if err != nil {
		return dto.DashboardWinners{}, fmt.Errorf("dashboard: winners: %w", err)
	}
	if len(out.Items) > s.page {
		out.Items = out.Items[:s.page]
		last := out.Items[s.page-1]
		out.NextCursor = encodeCursor(Cursor{At: last.EndedAt, ID: last.AuctionID})
	}
	return out, nil
}

// SearchViewers answers up to 20 viewers whose nickname starts with prefix (any case).
func (s *Store) SearchViewers(ctx context.Context, streamerID, prefix string) (dto.ViewerSearch, error) {
	out := dto.ViewerSearch{Items: []dto.ViewerMatch{}}
	rows, err := s.pool.Query(ctx, qSearch, streamerID, escapeLike(prefix))
	if err != nil {
		return out, fmt.Errorf("dashboard: search viewers: %w", err)
	}
	var m dto.ViewerMatch
	if _, err := pgx.ForEachRow(rows, []any{&m.ParticipantID, &m.Nickname, &m.Source}, func() error {
		out.Items = append(out.Items, m)
		return nil
	}); err != nil {
		return dto.ViewerSearch{}, fmt.Errorf("dashboard: search viewers: %w", err)
	}
	return out, nil
}

// ErrNotFound: the participant is not one of the streamer's.
var ErrNotFound = errors.New("dashboard: participant not found")

// Viewer answers a viewer's profile over all ended auctions, with one page of their bids.
func (s *Store) Viewer(ctx context.Context, streamerID, participantID string, after *Cursor, now time.Time) (dto.ViewerProfile, error) {
	out := dto.ViewerProfile{ParticipantID: participantID, Items: []dto.ViewerBid{}}
	err := s.readTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, qParticipant, streamerID, participantID).Scan(&out.Nickname, &out.Source, &out.Erased)
		if db.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if out.Erased {
			out.Nickname = dto.Anonymous
		}
		var bids int64
		if err := tx.QueryRow(ctx, qProfileTotals, streamerID, participantID).
			Scan(&out.Amount, &bids, &out.Auctions, &out.Wins); err != nil {
			return err
		}
		out.Bids = int(bids)
		if err := tx.QueryRow(ctx, qProfileSpan, streamerID, participantID).Scan(&out.FirstBidAt, &out.LastBidAt); err != nil {
			return err
		}
		for _, p := range []*time.Time{out.FirstBidAt, out.LastBidAt} {
			if p != nil {
				*p = p.UTC()
			}
		}
		var at *time.Time
		var id *string
		if after != nil {
			at, id = &after.At, &after.ID
		}
		rows, err := tx.Query(ctx, qProfileBids, streamerID, participantID, at, id, now, s.page+1)
		if err != nil {
			return err
		}
		var (
			b     dto.ViewerBid
			bidID string
			msg   *string
		)
		var ids []string
		if _, err := pgx.ForEachRow(rows, []any{&bidID, &b.AuctionID, &b.AuctionName, &b.AuctionHidden, &b.EndedAt,
			&b.LotNumber, &b.LotName, &b.Amount, &b.Source, &b.CreatedAt, &msg, &b.MessageExpired}, func() error {
			item := b
			item.EndedAt, item.CreatedAt = item.EndedAt.UTC(), item.CreatedAt.UTC()
			item.Message = ""
			if msg != nil {
				item.Message = *msg
			}
			out.Items = append(out.Items, item)
			ids = append(ids, bidID)
			return nil
		}); err != nil {
			return err
		}
		if len(out.Items) > s.page {
			out.Items = out.Items[:s.page]
			out.NextCursor = encodeCursor(Cursor{At: out.Items[s.page-1].CreatedAt, ID: ids[s.page-1]})
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return dto.ViewerProfile{}, err
		}
		return dto.ViewerProfile{}, fmt.Errorf("dashboard: viewer profile: %w", err)
	}
	return out, nil
}
