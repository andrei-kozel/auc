package history

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db/dbtest"
)

// pjFixture is a streamer with a Twitch viewer, a typed-name viewer and a staff participant
// (the streamer's own manual bids) on a test database. Names start with "pj".
type pjFixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	streamer string
	handle   string
	viewer   string // twitch
	typed    string // manual, name:
	staff    string // manual, user:<streamer>
}

func newPJFixture(t *testing.T) *pjFixture {
	t.Helper()
	f := &pjFixture{t: t, pool: dbtest.New(t), streamer: uuid.NewString(), handle: "pj_streamer",
		viewer: uuid.NewString(), typed: uuid.NewString(), staff: uuid.NewString()}
	f.exec(`INSERT INTO users (id) VALUES ($1)`, f.streamer)
	f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, f.streamer, f.handle)
	f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES
		($1, $4, 'twitch', '1001', 'Viewer'), ($2, $4, 'manual', 'name:typed', 'Typed'), ($3, $4, 'manual', 'user:' || $4, 'Streamer')`,
		f.viewer, f.typed, f.staff, f.streamer)
	return f
}

func (f *pjFixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
}

func (f *pjFixture) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// ended stores an ended auction (row and final snapshot) with three lots: the viewer and the
// staff on lot A (the winner), the typed viewer on lot B, nobody on lot C.
func (f *pjFixture) ended(endedAt time.Time) auction.Auction {
	f.t.Helper()
	id := uuid.NewString()
	b := bfNew(id, "games")
	b.a.StreamerID = f.streamer
	b.a.CreatedAt = endedAt.Add(-time.Hour)
	lotA, lotB, lotC := uuid.NewString(), uuid.NewString(), uuid.NewString()
	b.lot(lotA, "Silksong",
		bfBid(uuid.NewString(), f.viewer, 300, auction.SourceTwitch, 1),
		bfBid(uuid.NewString(), f.staff, 50, auction.SourceManual, 2)).
		with(func(l *auction.Lot) {
			l.Links = []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1030300/"}}
		})
	b.lot(lotB, "Hades", bfBid(uuid.NewString(), f.typed, 100, auction.SourceManual, 3)).
		with(func(l *auction.Lot) { l.Exclusive = auction.ExclusivePlayStation })
	b.lot(lotC, "Nothing")
	a := b.endTop(lotA)
	a.EndedAt = endedAt
	raw, err := json.Marshal(a)
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at, status, ended_at, end_method, final_seq,
	                               winner_lot_id, lot_count, bid_count, total)
		VALUES ($1, $2, $3, 'games', $4, 'ended', $5, 'topBid', $6, $7, 3, 3, 450)`,
		id, f.streamer, a.Name, a.CreatedAt, endedAt, a.Seq, lotA)
	f.exec(`INSERT INTO auction_snapshots (auction_id, seq, v, state) VALUES ($1, $2, 1, $3)`, id, a.Seq, raw)
	return a
}

func (f *pjFixture) tags() []string {
	f.t.Helper()
	rows, _ := f.pool.Query(context.Background(), `SELECT tag FROM cdn_purges ORDER BY tag`)
	tags, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		f.t.Fatal(err)
	}
	f.exec(`DELETE FROM cdn_purges`)
	return tags
}

func newProjector(pool *pgxpool.Pool) *Projector {
	return &Projector{Pool: pool, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)), Metrics: NewMetrics()}
}

// TestProjectIdempotent: one transaction writes the rows Build makes, history_version,
// participant_count and the purge tag; a re-run produces the same rows.
func TestProjectIdempotent(t *testing.T) {
	f := newPJFixture(t)
	ctx := context.Background()
	a := f.ended(time.Now().Add(-time.Hour))
	p := newProjector(f.pool)
	var invalidated []string
	p.OnProjected = func(h string) { invalidated = append(invalidated, h) }

	type snapshot struct{ lots, bids, parts int }
	read := func() (snapshot, string) {
		var dump string
		if err := f.pool.QueryRow(ctx, `
			SELECT (SELECT json_agg(hl ORDER BY place)::text FROM history_lots hl WHERE auction_id = $1) ||
			       (SELECT json_agg(hb ORDER BY bid_id)::text FROM history_bids hb WHERE auction_id = $1) ||
			       (SELECT json_agg(hp ORDER BY participant_id)::text FROM history_participants hp WHERE auction_id = $1)`, a.ID).Scan(&dump); err != nil {
			t.Fatal(err)
		}
		return snapshot{
			f.count(`SELECT count(*) FROM history_lots WHERE auction_id = $1`, a.ID),
			f.count(`SELECT count(*) FROM history_bids WHERE auction_id = $1`, a.ID),
			f.count(`SELECT count(*) FROM history_participants WHERE auction_id = $1`, a.ID),
		}, dump
	}

	for run := range 2 {
		ok, err := p.Project(ctx, a.ID)
		if err != nil || !ok {
			t.Fatalf("run %d: %v %v", run, ok, err)
		}
	}
	got, dump1 := read()
	if got != (snapshot{3, 3, 3}) {
		t.Fatalf("rows = %+v", got)
	}
	if n := f.count(`SELECT count(*) FROM auctions WHERE id = $1 AND history_version = $2 AND participant_count = 2`, a.ID, Version); n != 1 {
		t.Fatal("history_version / participant_count not set (staff must not count)")
	}
	if n := f.count(`SELECT count(*) FROM history_lots WHERE auction_id = $1 AND won AND place = 1 AND bidder_count = 1 AND lot_key = 'steam:1030300'`, a.ID); n != 1 {
		t.Fatal("winner lot row wrong")
	}
	if n := f.count(`SELECT count(*) FROM history_bids WHERE auction_id = $1 AND staff AND participant_id = $2`, a.ID, f.staff); n != 1 {
		t.Fatal("staff bid not marked")
	}
	q := &PublicQueries{Pool: f.pool}
	_, lots, err := q.Auction(ctx, f.streamer, a.ID, false)
	if err != nil || len(lots) != 3 || lots[0].Exclusive != "" || lots[1].Exclusive != "playstation" {
		t.Fatalf("lots of the ended auction = %+v, %v", lots, err)
	}
	popular, err := q.PopularLots(ctx, f.streamer, "games")
	if err != nil || len(popular) != 3 {
		t.Fatalf("popular lots = %+v, %v", popular, err)
	}
	for _, l := range popular {
		if (l.Exclusive == "playstation") != (l.Name == "Hades") {
			t.Errorf("popular lot %s: exclusive %q", l.Name, l.Exclusive)
		}
	}
	if tags := f.tags(); !slices.Equal(tags, []string{"s:pj_streamer"}) {
		t.Fatalf("tags = %v", tags)
	}
	if !slices.Equal(invalidated, []string{"pj_streamer", "pj_streamer"}) {
		t.Fatalf("local purge hook = %v", invalidated)
	}
	if _, err := p.Project(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if _, dump3 := read(); dump3 != dump1 {
		t.Fatalf("re-run changed rows:\n%s\n%s", dump1, dump3)
	}
	if v := testutil.ToFloat64(p.Metrics.projections.WithLabelValues(resultOK)); v != 3 {
		t.Fatalf("ok projections = %v", v)
	}

	// A live auction and an unknown id are skipped; a missing snapshot is permanent.
	live := uuid.NewString()
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Live', 'games', now())`, live, f.streamer)
	for _, id := range []string{live, uuid.NewString()} {
		if ok, err := p.Project(ctx, id); ok || err != nil {
			t.Fatalf("%s: %v %v", id, ok, err)
		}
	}
	f.exec(`DELETE FROM auction_snapshots WHERE auction_id = $1`, a.ID)
	if _, err := p.Project(ctx, a.ID); err == nil {
		t.Fatal("missing snapshot projected")
	} else if !isPermanent(err) {
		t.Fatalf("missing snapshot error %v is not permanent", err)
	}
	if got, _ := read(); got != (snapshot{3, 3, 3}) {
		t.Fatal("a failed projection changed rows")
	}
}

// TestSweepBackfillAndVersionBump: the sweep queues every ended auction without a current
// projection (pre-M5 auctions and older versions), oldest first, never live ones.
func TestSweepBackfillAndVersionBump(t *testing.T) {
	f := newPJFixture(t)
	ctx := context.Background()
	old := f.ended(time.Now().Add(-48 * time.Hour))
	newer := f.ended(time.Now().Add(-time.Hour))
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Live', 'games', now())`, uuid.NewString(), f.streamer)
	p := newProjector(f.pool)

	ids, err := Pending(ctx, f.pool, SweepLimit)
	if err != nil || !slices.Equal(ids, []string{old.ID, newer.ID}) {
		t.Fatalf("pending = %v %v", ids, err)
	}
	client, err := river.NewClient(riverpgxv5.New(f.pool), &river.Config{})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second sweep finds the jobs queued already (unique by args)
		if n, err := p.Sweep(ctx, client); err != nil || n != 2 {
			t.Fatalf("sweep = %d %v", n, err)
		}
	}
	if n := f.count(`SELECT count(*) FROM river_job WHERE kind = 'history.project'`); n != 2 {
		t.Fatalf("queued projection jobs = %d", n)
	}

	for _, id := range ids {
		if _, err := p.Project(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if ids, _ := Pending(ctx, f.pool, SweepLimit); len(ids) != 0 {
		t.Fatalf("pending after projection = %v", ids)
	}
	// A version bump: rows of an older version are pending again.
	f.exec(`UPDATE auctions SET history_version = $2 WHERE id = $1`, old.ID, Version-1)
	if ids, _ := Pending(ctx, f.pool, SweepLimit); !slices.Equal(ids, []string{old.ID}) {
		t.Fatalf("pending after a version bump = %v", ids)
	}
}

// TestReconcileRepairs: an injected mismatch is found, counted and re-projected.
func TestReconcileRepairs(t *testing.T) {
	f := newPJFixture(t)
	ctx := context.Background()
	recent := f.ended(time.Now().Add(-time.Hour))
	old := f.ended(time.Now().Add(-30 * 24 * time.Hour))
	p := newProjector(f.pool)
	for _, a := range []auction.Auction{recent, old} {
		if _, err := p.Project(ctx, a.ID); err != nil {
			t.Fatal(err)
		}
	}
	since := time.Now().Add(-reconcileWindow)
	if m, err := p.Reconcile(ctx, since, ReconcileSample); err != nil || len(m) != 0 {
		t.Fatalf("clean reconcile = %v %v", m, err)
	}

	f.exec(`UPDATE history_lots SET total = total + 1 WHERE auction_id = $1 AND place = 1`, recent.ID)
	f.exec(`DELETE FROM history_bids WHERE auction_id = $1 AND lot_id = $2`, old.ID, old.Lots[1].ID)
	m, err := p.Reconcile(ctx, since, ReconcileSample)
	if err != nil || len(m) != 2 {
		t.Fatalf("reconcile = %+v %v", m, err)
	}
	if v := testutil.ToFloat64(p.Metrics.mismatches); v != 2 {
		t.Fatalf("mismatch metric = %v", v)
	}
	if m, err := p.Reconcile(ctx, since, ReconcileSample); err != nil || len(m) != 0 {
		t.Fatalf("after repair = %v %v", m, err)
	}

	// auctions.total disagreeing with the lots is reported too.
	f.exec(`UPDATE auctions SET total = 1 WHERE id = $1`, recent.ID)
	if m, _ := p.Reconcile(ctx, since, 0); len(m) != 1 || m[0].AuctionID != recent.ID {
		t.Fatalf("total mismatch = %+v", m)
	}
}
