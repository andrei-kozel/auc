package history

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"auc/backend/internal/auction"
	"auc/backend/internal/cdn"
	"auc/backend/internal/platform/db"
)

// ErrSnapshotMissing: an ended auction has no final snapshot at final_seq.
var ErrSnapshotMissing = errors.New("history: final snapshot missing")

// Metrics of the projection. Labels are bounded.
type Metrics struct {
	projections *prometheus.CounterVec // result: ok | skipped | failed
	mismatches  prometheus.Counter
}

// Projection results.
const (
	resultOK      = "ok"
	resultSkipped = "skipped" // not ended (yet), or gone
	resultFailed  = "failed"
)

// NewMetrics returns unregistered metrics; register Collectors in the process registry.
func NewMetrics() *Metrics {
	m := &Metrics{
		projections: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "auc_history_projections_total",
			Help: "history.project runs by result (ok, skipped = not an ended auction, failed).",
		}, []string{"result"}),
		mismatches: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "auc_history_mismatch_total",
			Help: "Auctions whose read models disagreed with their final snapshot (history.reconcile); alert above 0.",
		}),
	}
	for _, r := range []string{resultOK, resultSkipped, resultFailed} {
		m.projections.WithLabelValues(r)
	}
	return m
}

// Collectors returns every metric, for the process registry.
func (m *Metrics) Collectors() []prometheus.Collector {
	return []prometheus.Collector{m.projections, m.mismatches}
}

// Projector writes the read models of ended auctions (m5-design §2.2, V4).
type Projector struct {
	Pool    *pgxpool.Pool
	Logger  *slog.Logger
	Metrics *Metrics // may be nil
	// OnProjected runs after a commit with the streamer's handle (the local purge hook that
	// drops the public resolution cache); may be nil.
	OnProjected func(handle string)
}

func (p *Projector) count(result string) {
	if p.Metrics != nil {
		p.Metrics.projections.WithLabelValues(result).Inc()
	}
}

// ended is the auctions row of an ended auction the projection needs.
type ended struct {
	streamerID, handle string
	finalSeq           int64
}

// loadEnded returns the auction's row, or ok false when it is not ended (or does not exist).
func loadEnded(ctx context.Context, q pgx.Tx, auctionID string) (ended, bool, error) {
	var (
		e      ended
		status string
		seq    *int64
	)
	err := q.QueryRow(ctx, `
		SELECT a.streamer_id::text, s.handle, a.status, a.final_seq
		  FROM auctions a JOIN streamers s ON s.user_id = a.streamer_id
		 WHERE a.id = $1
		   FOR UPDATE OF a`, auctionID).Scan(&e.streamerID, &e.handle, &status, &seq)
	if db.IsNoRows(err) {
		return ended{}, false, nil
	}
	if err != nil {
		return ended{}, false, fmt.Errorf("history: load auction: %w", err)
	}
	if status != "ended" || seq == nil {
		return ended{}, false, nil
	}
	e.finalSeq = *seq
	return e, true, nil
}

// finalSnapshot loads the final snapshot of an ended auction.
func finalSnapshot(ctx context.Context, q pgx.Tx, auctionID string, seq int64) (auction.Auction, error) {
	var raw []byte
	err := q.QueryRow(ctx, `SELECT state FROM auction_snapshots WHERE auction_id = $1 AND seq = $2`, auctionID, seq).Scan(&raw)
	if db.IsNoRows(err) {
		return auction.Auction{}, fmt.Errorf("%w: auction %s seq %d", ErrSnapshotMissing, auctionID, seq)
	}
	if err != nil {
		return auction.Auction{}, fmt.Errorf("history: load snapshot: %w", err)
	}
	var a auction.Auction
	if err := json.Unmarshal(raw, &a); err != nil {
		return auction.Auction{}, fmt.Errorf("history: decode snapshot: %w", err)
	}
	return a, nil
}

// staffOf returns the streamer's staff participants: the streamer's and moderators' own
// manual bids (source manual, key user:<id>; PD5-10).
func staffOf(ctx context.Context, q pgx.Tx, streamerID string) (func(string) bool, error) {
	rows, err := q.Query(ctx, `
		SELECT id::text FROM participants
		 WHERE streamer_id = $1 AND source = 'manual' AND source_user_key LIKE 'user:%'`, streamerID)
	if err != nil {
		return nil, fmt.Errorf("history: load staff: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("history: load staff: %w", err)
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return func(id string) bool { return set[id] }, nil
}

// Project replaces the read-model rows of one ended auction with a fresh projection of its
// final snapshot, sets history_version and participant_count, and queues the page's purge
// tag, in one transaction. Idempotent. An auction that is not ended (or is gone) is skipped
// (ok false, nil error). ErrNotProjectable and ErrSnapshotMissing are permanent.
func (p *Projector) Project(ctx context.Context, auctionID string) (bool, error) {
	var handle string
	var projected bool
	err := db.InTx(ctx, p.Pool, func(tx pgx.Tx) error {
		e, ok, err := loadEnded(ctx, tx, auctionID)
		if err != nil || !ok {
			return err
		}
		snap, err := finalSnapshot(ctx, tx, auctionID, e.finalSeq)
		if err != nil {
			return err
		}
		staff, err := staffOf(ctx, tx, e.streamerID)
		if err != nil {
			return err
		}
		rows, err := Build(snap, staff)
		if err != nil {
			return err
		}
		if err := writeRows(ctx, tx, auctionID, e.streamerID, rows); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE auctions SET history_version = $2, participant_count = $3 WHERE id = $1`,
			auctionID, Version, rows.ParticipantCount); err != nil {
			return fmt.Errorf("history: mark projected: %w", err)
		}
		if err := cdn.Queue(ctx, tx, cdn.StreamerTag(e.handle)); err != nil {
			return err
		}
		handle, projected = e.handle, true
		return nil
	})
	switch {
	case err != nil:
		p.count(resultFailed)
		return false, err
	case !projected:
		p.count(resultSkipped)
		return false, nil
	}
	p.count(resultOK)
	if p.OnProjected != nil {
		p.OnProjected(handle)
	}
	return true, nil
}

// writeRows deletes the auction's read-model rows and copies the new ones in.
func writeRows(ctx context.Context, tx pgx.Tx, auctionID, streamerID string, rows Rows) error {
	for _, table := range []string{"history_bids", "history_participants", "history_lots"} {
		// security: table is one of three constants above.
		if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE auction_id = $1`, auctionID); err != nil {
			return fmt.Errorf("history: clear %s: %w", table, err)
		}
	}
	// bidder_ids (migration 00014): each lot's distinct non-staff bidders, sorted, for the
	// popular-lots ranking (§3.4, As built M5 PR 7).
	bidders := map[string][]string{}
	seen := map[[2]string]bool{}
	for _, b := range rows.Bids {
		k := [2]string{b.LotID, b.ParticipantID}
		if b.Staff || seen[k] {
			continue
		}
		seen[k] = true
		bidders[b.LotID] = append(bidders[b.LotID], b.ParticipantID)
	}
	lots := make([][]any, len(rows.Lots))
	for i, l := range rows.Lots {
		links := l.Links
		if links == nil {
			links = []auction.Link{}
		}
		raw, err := json.Marshal(links)
		if err != nil {
			return err
		}
		ids := bidders[l.LotID]
		slices.Sort(ids)
		if ids == nil {
			ids = []string{}
		}
		lots[i] = []any{l.AuctionID, l.LotID, streamerID, l.EndedAt, l.Number, l.Name, l.Type, raw, l.LotKey,
			l.Total, l.Effective, l.Place, l.Won, l.BidCount, l.BidderCount, ids, l.Exclusive}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"history_lots"},
		[]string{"auction_id", "lot_id", "streamer_id", "ended_at", "number", "name", "type", "links", "lot_key",
			"total", "effective", "place", "won", "bid_count", "bidder_count", "bidder_ids", "exclusive"},
		pgx.CopyFromRows(lots)); err != nil {
		return fmt.Errorf("history: copy lots: %w", err)
	}
	bids := make([][]any, len(rows.Bids))
	for i, b := range rows.Bids {
		var currency *string
		if b.Currency != "" {
			currency = &b.Currency
		}
		bids[i] = []any{b.AuctionID, b.BidID, streamerID, b.LotID, b.ParticipantID, b.TextKey, string(b.Source),
			b.Amount, b.OriginalAmount, currency, b.Staff, b.CreatedAt, b.EndedAt}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"history_bids"},
		[]string{"auction_id", "bid_id", "streamer_id", "lot_id", "participant_id", "text_key", "source",
			"amount", "original_amount", "currency", "staff", "created_at", "ended_at"},
		pgx.CopyFromRows(bids)); err != nil {
		return fmt.Errorf("history: copy bids: %w", err)
	}
	parts := make([][]any, len(rows.Participants))
	for i, pr := range rows.Participants {
		parts[i] = []any{pr.AuctionID, pr.ParticipantID, streamerID, pr.EndedAt, pr.AuctionType, pr.Bids,
			pr.Amount, pr.Lots, pr.Won, pr.Staff}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"history_participants"},
		[]string{"auction_id", "participant_id", "streamer_id", "ended_at", "auction_type", "bids", "amount",
			"lots", "won", "staff"},
		pgx.CopyFromRows(parts)); err != nil {
		return fmt.Errorf("history: copy participants: %w", err)
	}
	return nil
}

// Pending returns ended auctions without a projection of the current Version, oldest first
// (the sweep's backfill and re-projection after a version bump).
func Pending(ctx context.Context, pool *pgxpool.Pool, limit int) ([]string, error) {
	rows, err := pool.Query(ctx, `
		SELECT id::text FROM auctions
		 WHERE status = 'ended' AND (history_version IS NULL OR history_version < $1)
		 ORDER BY ended_at, id LIMIT $2`, Version, limit)
	if err != nil {
		return nil, fmt.Errorf("history: pending projections: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("history: pending projections: %w", err)
	}
	return ids, nil
}

// Mismatch is one disagreement found by Reconcile.
type Mismatch struct {
	AuctionID string
	Detail    string
}

// Reconcile compares the read models of auctions ended since `since`, plus `sample` random
// older projected ones, with their final snapshots: per lot Σ history_bids.amount =
// history_lots.total = the snapshot's lot total, and Σ history_lots.total = auctions.total.
// Each mismatch is counted, logged and re-projected. Auctions not projected yet are left to
// the sweep.
func (p *Projector) Reconcile(ctx context.Context, since time.Time, sample int) ([]Mismatch, error) {
	rows, err := p.Pool.Query(ctx, `
		(SELECT id::text FROM auctions WHERE status = 'ended' AND history_version IS NOT NULL AND ended_at >= $1)
		UNION
		(SELECT id::text FROM auctions WHERE status = 'ended' AND history_version IS NOT NULL AND ended_at < $1
		  ORDER BY random() LIMIT $2)`, since, sample)
	if err != nil {
		return nil, fmt.Errorf("history: reconcile ids: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("history: reconcile ids: %w", err)
	}
	var out []Mismatch
	for _, id := range ids {
		detail, err := p.check(ctx, id)
		if err != nil {
			return out, err
		}
		if detail == "" {
			continue
		}
		out = append(out, Mismatch{AuctionID: id, Detail: detail})
		if p.Metrics != nil {
			p.Metrics.mismatches.Inc()
		}
		if p.Logger != nil {
			p.Logger.ErrorContext(ctx, "history: read models disagree with the snapshot; re-projecting", "auction", id, "detail", detail)
		}
		if _, err := p.Project(ctx, id); err != nil {
			return out, err
		}
	}
	return out, nil
}

// check returns "" when the auction's read models agree with its final snapshot.
func (p *Projector) check(ctx context.Context, auctionID string) (string, error) {
	var detail string
	err := pgx.BeginFunc(ctx, p.Pool, func(tx pgx.Tx) error {
		var (
			seq   *int64
			total *int64
		)
		err := tx.QueryRow(ctx, `SELECT final_seq, total FROM auctions WHERE id = $1 AND status = 'ended'`, auctionID).Scan(&seq, &total)
		if db.IsNoRows(err) || (err == nil && seq == nil) {
			return nil // deleted meanwhile
		}
		if err != nil {
			return fmt.Errorf("history: reconcile auction: %w", err)
		}
		snap, err := finalSnapshot(ctx, tx, auctionID, *seq)
		if err != nil {
			return err
		}
		want := make(map[string]int64, len(snap.Lots))
		for _, l := range snap.Lots {
			want[l.ID] = l.Total
		}
		rows, err := tx.Query(ctx, `
			SELECT hl.lot_id::text, hl.total,
			       COALESCE((SELECT sum(hb.amount) FROM history_bids hb WHERE hb.auction_id = hl.auction_id AND hb.lot_id = hl.lot_id), 0)::bigint
			  FROM history_lots hl WHERE hl.auction_id = $1`, auctionID)
		if err != nil {
			return fmt.Errorf("history: reconcile lots: %w", err)
		}
		type lotSums struct {
			id         string
			total, bid int64
		}
		got, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (lotSums, error) {
			var s lotSums
			return s, r.Scan(&s.id, &s.total, &s.bid)
		})
		if err != nil {
			return fmt.Errorf("history: reconcile lots: %w", err)
		}
		var sum int64
		for _, g := range got {
			w, ok := want[g.id]
			switch {
			case !ok:
				detail = fmt.Sprintf("lot %s is not in the snapshot", g.id)
				return nil
			case g.total != w || g.bid != w:
				detail = fmt.Sprintf("lot %s: snapshot %d, history_lots %d, history_bids %d", g.id, w, g.total, g.bid)
				return nil
			}
			sum += g.total
		}
		if len(got) != len(want) {
			detail = fmt.Sprintf("%d lots in history_lots, %d in the snapshot", len(got), len(want))
			return nil
		}
		if total != nil && sum != *total {
			detail = fmt.Sprintf("Σ history_lots.total %d, auctions.total %d", sum, *total)
		}
		return nil
	})
	return detail, err
}
