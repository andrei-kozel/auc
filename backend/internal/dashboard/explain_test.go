package dashboard

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

// TestExplain prints EXPLAIN (ANALYZE, BUFFERS) of the dashboard queries on the fixture of
// m5-design §12.2 (one streamer with 500 auctions over a year and 500,000 bids, plus a second
// streamer of the same size so the indexes have to select). It is slow and only runs with
// AUC_DASHBOARD_EXPLAIN=1:
//
//	AUC_DASHBOARD_EXPLAIN=1 AUC_TEST_DATABASE_URL=… go test -run TestExplain -v ./internal/dashboard
func TestExplain(t *testing.T) {
	if os.Getenv("AUC_DASHBOARD_EXPLAIN") == "" {
		t.Skip("set AUC_DASHBOARD_EXPLAIN=1 to explain the dashboard queries on the large fixture")
	}
	pool := dbtest.New(t)
	ctx := context.Background()
	end := time.Now().UTC().Truncate(24 * time.Hour)
	var streamer string
	for i := range 2 {
		s := fxUser(t, pool, fmt.Sprintf("explain%d", i))
		started := time.Now()
		err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = 0`); err != nil {
				return err
			}
			for _, q := range explainFixture {
				if _, err := tx.Exec(ctx, q, s, end, 500, 1000, 20, 5000); err != nil {
					return fmt.Errorf("%w\n%s", err, q)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("fixture: %v", err)
		}
		t.Logf("fixture for streamer %d: %s", i, time.Since(started).Round(time.Millisecond))
		streamer = s
	}
	if _, err := pool.Exec(ctx, `ANALYZE`); err != nil {
		t.Fatal(err)
	}
	var pid string
	if err := pool.QueryRow(ctx, `SELECT participant_id::text FROM history_participants WHERE streamer_id = $1
		GROUP BY 1 ORDER BY count(*) DESC LIMIT 1`, streamer).Scan(&pid); err != nil {
		t.Fatal(err)
	}

	f90 := Query{StreamerID: streamer, From: end.Add(-90 * 24 * time.Hour), To: end, TZ: "Europe/Moscow", Bucket: BucketWeek}
	f366 := f90
	f366.From = end.Add(-366 * 24 * time.Hour)
	type explained struct {
		name, sql string
		args      []any
	}
	var all []explained
	for _, f := range []struct {
		label string
		q     Query
	}{{"90d", f90}, {"366d", f366}} {
		a := f.q.args()
		all = append(all,
			explained{"series " + f.label, qSeries, append(a, "week", f.q.TZ)},
			explained{"totals " + f.label, qTotals, append(a, ChannelPointSources)},
			explained{"money " + f.label, qMoney, a},
			explained{"activity " + f.label, qActivity, append(a, f.q.TZ)},
			explained{"active viewers " + f.label, qActiveViewers, a},
			explained{"viewers " + f.label, fmt.Sprintf(qViewers, viewerOrders[dto.ViewerSortAmount]), a},
			explained{"lots " + f.label, fmt.Sprintf(qLots, lotOrders[dto.LotSortAuctions]), append(a, "games")},
			explained{"winners " + f.label, qWinners, append(a, nil, nil, DefaultPage+1)},
		)
	}
	all = append(all,
		explained{"search", qSearch, []any{streamer, escapeLike("viewer_12")}},
		explained{"profile totals", qProfileTotals, []any{streamer, pid}},
		explained{"profile span", qProfileSpan, []any{streamer, pid}},
		explained{"profile bids", qProfileBids, []any{streamer, pid, nil, nil, time.Now(), DefaultPage + 1}},
	)
	for _, e := range all {
		// Twice: the first run warms the cache; the second is the one reported.
		var plan []string
		for range 2 {
			rows, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+e.sql, e.args...)
			if err != nil {
				t.Fatalf("%s: %v", e.name, err)
			}
			if plan, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
				t.Fatalf("%s: %v", e.name, err)
			}
		}
		t.Logf("=== %s: %s\n%s", e.name, plan[len(plan)-1], strings.Join(plan, "\n"))
	}
}

// explainFixture builds one streamer's data: $1 streamer, $2 end, $3 auctions over the year
// before $2, $4 bids per auction, $5 lots per auction, $6 participants (viewer i bids with a
// skew towards low i; one bid in 20 is the streamer's own, staff).
var explainFixture = []string{
	`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
	 SELECT md5($1::text || 'p' || i)::uuid, $1::text::uuid, 'twitch', 'tw-' || i, 'Viewer_' || i
	   FROM generate_series(1, $6::int) i
	 UNION ALL SELECT md5($1::text || 'staff')::uuid, $1::text::uuid, 'manual', 'user:' || $1::text, 'Streamer'
	 WHERE $2::timestamptz IS NOT NULL AND $3::int > 0 AND $4::int > 0 AND $5::int > 0`,
	`INSERT INTO auctions (id, streamer_id, name, type, status, created_at, ended_at, end_method, winner_lot_id,
	        winner_name, winner_total, lot_count, bid_count, total, final_seq, winner_effective, winner_pool,
	        history_version, participant_count, public_hidden)
	 SELECT md5($1::text || 'a' || k)::uuid, $1::text::uuid, 'Auction ' || k, (ARRAY['games','movies','anime','series'])[1 + k % 4],
	        'ended', e - interval '3 hours', e, CASE WHEN k % 10 = 0 THEN 'none' ELSE 'topBid' END,
	        CASE WHEN k % 10 = 0 THEN NULL ELSE md5($1::text || 'l' || k || '-1')::uuid END,
	        CASE WHEN k % 10 = 0 THEN NULL ELSE 'Lot 1' END, CASE WHEN k % 10 = 0 THEN NULL ELSE 5000 END,
	        $5, $4, 100 * $4, 3000, CASE WHEN k % 10 = 0 THEN NULL ELSE 5000 END,
	        CASE WHEN k % 10 = 0 THEN NULL ELSE 100 * $4 END, 1, 300, k % 50 = 0
	   FROM generate_series(1, $3::int) k,
	        LATERAL (SELECT $2::timestamptz - (k * interval '365 days' / $3::int) AS e) t
	  WHERE $6::int > 0`,
	`INSERT INTO history_lots (auction_id, lot_id, streamer_id, ended_at, number, name, type, links, lot_key, total,
	        effective, place, won, bid_count, bidder_count)
	 SELECT a.id, md5($1::text || 'l' || k || '-' || j)::uuid, $1::text::uuid, a.ended_at, j, 'Lot ' || ((k * 7 + j) % 300), a.type,
	        '[]', 'name:lot ' || ((k * 7 + j) % 300), 100 * $4 / $5, 100 * $4 / $5, j, j = 1, $4 / $5, $4 / $5
	   FROM generate_series(1, $3::int) k JOIN auctions a ON a.id = md5($1::text || 'a' || k)::uuid,
	        generate_series(1, $5::int) j
	  WHERE $2::timestamptz IS NOT NULL AND $6::int > 0`,
	`INSERT INTO history_bids (auction_id, bid_id, streamer_id, lot_id, participant_id, text_key, source, amount,
	        original_amount, currency, staff, created_at, ended_at)
	 SELECT a.id, b.id, $1::text::uuid, md5($1::text || 'l' || k || '-' || (1 + i % $5::int))::uuid,
	        CASE WHEN i % 20 = 0 THEN md5($1::text || 'staff')::uuid
	             ELSE md5($1::text || 'p' || (1 + floor(power(((k * 7919 + i * 104729) % 10007) / 10007.0, 2) * $6::int)::int))::uuid END,
	        b.id, CASE WHEN i % 20 = 0 THEN 'manual' WHEN i % 7 = 0 THEN 'donationalerts' ELSE 'twitch' END, 100,
	        CASE WHEN i % 7 = 0 AND i % 20 <> 0 THEN 300 END, CASE WHEN i % 7 = 0 AND i % 20 <> 0 THEN 'RUB' END,
	        i % 20 = 0, a.ended_at - (i * interval '10 seconds'), a.ended_at
	   FROM generate_series(1, $3::int) k JOIN auctions a ON a.id = md5($1::text || 'a' || k)::uuid,
	        generate_series(1, $4::int) i,
	        LATERAL (SELECT md5($1::text || 'b' || k || '-' || i)::uuid AS id) b
	  WHERE $2::timestamptz IS NOT NULL`,
	`INSERT INTO history_participants (auction_id, participant_id, streamer_id, ended_at, auction_type, bids, amount,
	        lots, won, staff)
	 SELECT hb.auction_id, hb.participant_id, $1::text::uuid, hb.ended_at, a.type, count(DISTINCT hb.text_key), sum(hb.amount),
	        count(DISTINCT hb.lot_id), coalesce(bool_or(hb.lot_id = a.winner_lot_id), false), bool_or(hb.staff)
	   FROM history_bids hb JOIN auctions a ON a.id = hb.auction_id
	  WHERE hb.streamer_id = $1::text::uuid AND $2::timestamptz IS NOT NULL AND $3::int > 0 AND $4::int > 0 AND $5::int > 0 AND $6::int > 0
	  GROUP BY hb.auction_id, hb.participant_id, hb.ended_at, a.type`,
	`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
	 SELECT hb.bid_id, $1::text::uuid, hb.participant_id, 'message', hb.created_at, hb.created_at + interval '12 months'
	   FROM history_bids hb
	  WHERE hb.streamer_id = $1::text::uuid AND NOT hb.staff AND hb.created_at > $2::timestamptz - interval '200 days'
	    AND $3::int > 0 AND $4::int > 0 AND $5::int > 0 AND $6::int > 0`,
}
