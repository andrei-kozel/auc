package dashboard

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/engine"
	"auc/backend/internal/history"
	"auc/backend/internal/httpapi/dto"
)

// Test data for the dashboard: ended auctions produced by the real engine from random
// commands, projected into the read models by projectForTest. projectForTest stands in for
// engineer B's history.project worker (M5 PR 5, not merged into this branch): it writes the
// same rows history.Build returns, in one transaction, and sets history_version and
// participant_count. Names start with "gen" or "fx".

// fxClock is the engine's clock in tests: it moves only when told.
type fxClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fxClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fxClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func (c *fxClock) add(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
	return c.t
}

// fxUser inserts a user with a login display name and, when handle is not empty, a handle.
func fxUser(t testing.TB, pool *pgxpool.Pool, handle string) string {
	t.Helper()
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_logins (provider, provider_user_id, user_id, display_name)
		VALUES ('twitch', $1::text, $1::uuid, $2)`, id, "Name_"+id[len(id)-6:]); err != nil {
		t.Fatal(err)
	}
	if handle != "" {
		if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// staffOf loads the streamer's staff participants (manual "user:" keys, PD5-10), as the
// projection worker does.
func staffOf(t testing.TB, pool *pgxpool.Pool, streamerID string) func(string) bool {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT id::text FROM participants
		WHERE streamer_id = $1 AND source = 'manual' AND source_user_key LIKE 'user:%'`, streamerID)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	set := map[string]bool{}
	for _, id := range ids {
		set[id] = true
	}
	return func(pid string) bool { return set[pid] }
}

// finalSnapshots loads every ended auction's final snapshot of the streamer.
func finalSnapshots(t testing.TB, pool *pgxpool.Pool, streamerID string) []auction.Auction {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT s.state FROM auctions a
		JOIN auction_snapshots s ON s.auction_id = a.id AND s.seq = a.final_seq
		WHERE a.streamer_id = $1 AND a.status = 'ended' ORDER BY a.id`, streamerID)
	if err != nil {
		t.Fatal(err)
	}
	raws, err := pgx.CollectRows(rows, pgx.RowTo[[]byte])
	if err != nil {
		t.Fatal(err)
	}
	out := make([]auction.Auction, len(raws))
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &out[i]); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

// projectForTest writes the read-model rows of one ended snapshot (see the file comment).
func projectForTest(t testing.TB, pool *pgxpool.Pool, a auction.Auction, staff func(string) bool) {
	t.Helper()
	rows, err := history.Build(a, staff)
	if err != nil {
		t.Fatalf("build %s: %v", a.ID, err)
	}
	ctx := context.Background()
	err = pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		for _, table := range []string{"history_lots", "history_bids", "history_participants"} {
			if _, err := tx.Exec(ctx, `DELETE FROM `+table+` WHERE auction_id = $1`, a.ID); err != nil {
				return err
			}
		}
		lots := make([][]any, len(rows.Lots))
		for i, l := range rows.Lots {
			links, err := json.Marshal(l.Links)
			if err != nil {
				return err
			}
			if l.Links == nil {
				links = []byte("[]")
			}
			lots[i] = []any{l.AuctionID, l.LotID, l.StreamerID, l.EndedAt, l.Number, l.Name, l.Type, string(links),
				l.LotKey, l.Total, l.Effective, l.Place, l.Won, l.BidCount, l.BidderCount}
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"history_lots"}, []string{"auction_id", "lot_id", "streamer_id",
			"ended_at", "number", "name", "type", "links", "lot_key", "total", "effective", "place", "won",
			"bid_count", "bidder_count"}, pgx.CopyFromRows(lots)); err != nil {
			return fmt.Errorf("copy lots: %w", err)
		}
		bids := make([][]any, len(rows.Bids))
		for i, b := range rows.Bids {
			var cur *string
			if b.Currency != "" {
				cur = &b.Currency
			}
			bids[i] = []any{b.AuctionID, b.BidID, b.StreamerID, b.LotID, b.ParticipantID, b.TextKey, string(b.Source),
				b.Amount, b.OriginalAmount, cur, b.Staff, b.CreatedAt, b.EndedAt}
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"history_bids"}, []string{"auction_id", "bid_id", "streamer_id",
			"lot_id", "participant_id", "text_key", "source", "amount", "original_amount", "currency", "staff",
			"created_at", "ended_at"}, pgx.CopyFromRows(bids)); err != nil {
			return fmt.Errorf("copy bids: %w", err)
		}
		parts := make([][]any, len(rows.Participants))
		for i, p := range rows.Participants {
			parts[i] = []any{p.AuctionID, p.ParticipantID, p.StreamerID, p.EndedAt, p.AuctionType, p.Bids, p.Amount,
				p.Lots, p.Won, p.Staff}
		}
		if _, err := tx.CopyFrom(ctx, pgx.Identifier{"history_participants"}, []string{"auction_id", "participant_id",
			"streamer_id", "ended_at", "auction_type", "bids", "amount", "lots", "won", "staff"}, pgx.CopyFromRows(parts)); err != nil {
			return fmt.Errorf("copy participants: %w", err)
		}
		_, err := tx.Exec(ctx, `UPDATE auctions SET history_version = $2, participant_count = $3 WHERE id = $1`,
			a.ID, history.Version, rows.ParticipantCount)
		return err
	})
	if err != nil {
		t.Fatalf("project %s: %v", a.ID, err)
	}
}

// --- the engine-driven generator ---------------------------------------------------------

const genConn = "0193a000-0000-7000-8000-00000000c0c0"

var genLotNames = []string{"Silksong", "silksong", "Hades II", "Elden Ring", "Celeste", "Dune", "Arrival",
	"Frieren", "Mushishi", "Outer Wilds", "Disco Elysium", "Balatro"}

// genLinked are lots loaded with links: two spellings of Silksong with the same Steam page
// (with and without the slug) make one lot key.
var genLinked = []auction.SavedLot{
	{Name: "Hollow Knight: Silksong", Links: []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1030300/Hollow_Knight_Silksong/"}}},
	{Name: "HK Silksong", Links: []auction.Link{{Kind: "steam", URL: "https://store.steampowered.com/app/1030300"}}},
	{Name: "Frieren (MAL)", Links: []auction.Link{{Kind: "mal", URL: "https://myanimelist.net/anime/52991/Sousou_no_Frieren"}}},
	{Name: "Dune Part Two", Links: []auction.Link{{Kind: "imdb", URL: "https://www.imdb.com/title/tt15239678/"}}},
}

var genTypes = []string{"games", "movies", "anime", "series"}

// genCustomType is the custom type every fourth auction switches to, with one of two labels
// in turn, so the dashboard has to name it by its latest auction (TypeCount.typeLabel).
const genCustomType = auction.CustomTypePrefix + "speedruns"

var genCustomLabels = [2]string{"Speedruns", "Speed runs"}

// generator drives one streamer's auctions through the engine.
type generator struct {
	t        testing.TB
	pool     *pgxpool.Pool
	e        *engine.Engine
	clock    *fxClock
	rnd      *rand.Rand
	streamer string
	twitch   []string // participant ids of the Twitch viewers
	typed    []string // nicknames typed into the queue (manual, non-staff)
	cmd      atomic.Int64
	ctx      context.Context
}

func newGenerator(t testing.TB, pool *pgxpool.Pool, seed uint64, start time.Time) *generator {
	t.Helper()
	g := &generator{t: t, pool: pool, clock: &fxClock{t: start}, rnd: rand.New(rand.NewPCG(seed, seed^0x5eed)),
		ctx: context.Background()}
	g.streamer = fxUser(t, pool, "dash_"+uuid.NewString()[:8])
	for i := range 18 {
		id := uuid.Must(uuid.NewV7()).String()
		if _, err := pool.Exec(g.ctx, `INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
			VALUES ($1, $2, 'twitch', $3, $4)`, id, g.streamer, fmt.Sprintf("tw-%d", i), fmt.Sprintf("Viewer_%02d", i)); err != nil {
			t.Fatal(err)
		}
		g.twitch = append(g.twitch, id)
	}
	for i := range 10 {
		g.typed = append(g.typed, fmt.Sprintf("Typed_%02d", i))
	}
	draw := rand.New(rand.NewPCG(seed, 7))
	g.e = engine.New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, engine.Options{
		InstanceID: "dash-test", CheckInvariants: true, Now: g.clock.Now,
		Random: func(n int64) (int64, error) { return draw.Int64N(n), nil },
		// Generous budgets: the generator sends commands back to back.
		HeavyBurst: 1000, UndoBurst: 1000, SpinBurst: 1000,
	})
	ctx, cancel := context.WithCancel(context.Background())
	g.e.Start(ctx)
	t.Cleanup(func() {
		dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer dcancel()
		_ = g.e.Drain(dctx)
		cancel()
	})
	return g
}

// submit sends one command; domain refusals are expected (random commands) and return false.
func (g *generator) submit(id, typ string, payload any) (dto.CommandResult, bool) {
	g.t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		g.t.Fatal(err)
	}
	g.clock.add(time.Duration(10+g.rnd.IntN(300)) * time.Second)
	ctx, cancel := context.WithTimeout(g.ctx, 10*time.Second)
	defer cancel()
	res, err := g.e.Submit(ctx, g.streamer, id, dto.CommandRequest{
		ClientCmdID: fmt.Sprintf("c%d", g.cmd.Add(1)), Type: typ, Payload: raw})
	if err != nil {
		if auction.CodeOf(err) != "" {
			return res, false
		}
		g.t.Fatalf("submit %s %s: %v", typ, raw, err)
	}
	return res, true
}

// twitchBid delivers one channel-points redemption (into the queue: default intake rules).
func (g *generator) twitchBid() {
	g.t.Helper()
	at := g.clock.add(time.Duration(5+g.rnd.IntN(120)) * time.Second).UTC().Truncate(time.Microsecond)
	pid := g.twitch[g.rnd.IntN(len(g.twitch))]
	id := uuid.Must(uuid.NewV7()).String()
	amount := int64(100 * (1 + g.rnd.IntN(20)))
	// One paid bid in five is a donation with a currency (the money figure, M7's shape).
	src, cur := auction.SourceTwitch, ""
	var orig *int64
	var curArg *string
	if g.rnd.IntN(5) == 0 {
		src, cur = auction.SourceDonationAlerts, []string{"RUB", "USD"}[g.rnd.IntN(2)]
		v := amount * 3
		orig, curArg = &v, &cur
	}
	if _, err := g.pool.Exec(g.ctx, `INSERT INTO inbox (id, streamer_id, source, external_id, participant_id, amount,
		received_at, original_amount, currency) VALUES ($1, $2, $7, $3, $4, $5, $6, $8, $9)`,
		id, g.streamer, "redemption-"+id, pid, amount, at, string(src), orig, curArg); err != nil {
		g.t.Fatal(err)
	}
	msg := ""
	if g.rnd.IntN(2) == 0 {
		msg = genLotNames[g.rnd.IntN(len(genLotNames))] + " please"
		if _, err := g.pool.Exec(g.ctx, `INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at)
			VALUES ($1, $2, $3, $4, $5::timestamptz, $5::timestamptz + interval '12 months')`, id, g.streamer, pid, msg, at); err != nil {
			g.t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(g.ctx, 10*time.Second)
	defer cancel()
	res, err := g.e.Deliver(ctx, g.streamer, genConn, auction.IncomingBid{
		InboxID: id, ParticipantID: pid, Source: src, ExternalID: "redemption-" + id,
		Amount: amount, OriginalAmount: orig, Currency: cur, ReceivedAt: at, Message: msg})
	if err != nil || res.Outcome != engine.DeliverDelivered {
		g.t.Fatalf("deliver: %+v %v", res, err)
	}
}

func (g *generator) state(id string) dto.AuctionState {
	g.t.Helper()
	st, err := g.e.State(g.ctx, g.streamer, id)
	if err != nil {
		g.t.Fatalf("state: %v", err)
	}
	return st
}

func (g *generator) randomLot(st dto.AuctionState) (dto.Lot, bool) {
	if len(st.Lots) == 0 {
		return dto.Lot{}, false
	}
	return st.Lots[g.rnd.IntN(len(st.Lots))], true
}

// step sends one random command to the live auction id.
func (g *generator) step(id string, lastSeq *int64) {
	st := g.state(id)
	lot, hasLot := g.randomLot(st)
	pending := len(st.Pending) > 0
	var res dto.CommandResult
	ok := false
	switch r := g.rnd.IntN(100); {
	case r < 14:
		amount := int64(0)
		if g.rnd.IntN(3) == 0 {
			amount = int64(50 * (1 + g.rnd.IntN(10))) // the streamer's own manual bid: staff
		}
		res, ok = g.submit(id, auction.CmdLotAdd, auction.AddLot{Name: genLotNames[g.rnd.IntN(len(genLotNames))], Amount: amount})
	case r < 34:
		g.twitchBid()
	case r < 44:
		res, ok = g.submit(id, auction.CmdQueueAdd, auction.AddPendingBid{
			Nickname: g.typed[g.rnd.IntN(len(g.typed))], Message: "typed", Amount: int64(10 * (1 + g.rnd.IntN(30)))})
	case r < 62 && pending && hasLot:
		res, ok = g.submit(id, auction.CmdQueuePlace, auction.PlacePendingBid{BidID: st.Pending[0].ID, LotID: lot.ID})
	case r < 67 && pending && len(st.Lots) >= 2:
		b := st.Pending[0]
		if b.Amount == nil || *b.Amount < 2 {
			return
		}
		other := st.Lots[(g.rnd.IntN(len(st.Lots)-1)+1+indexOf(st.Lots, lot.ID))%len(st.Lots)]
		half := *b.Amount / 2
		res, ok = g.submit(id, auction.CmdQueueSplit, auction.SplitBid{BidID: b.ID, Parts: []auction.SplitPart{
			{LotID: lot.ID, Amount: half}, {LotID: other.ID, Amount: *b.Amount - half}}})
	case r < 72 && pending:
		res, ok = g.submit(id, auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: st.Pending[0].ID,
			Name: genLotNames[g.rnd.IntN(len(genLotNames))]})
	case r < 77 && hasLot:
		res, ok = g.submit(id, auction.CmdLotAddCost, auction.AddCost{LotID: lot.ID, Amount: int64(25 * (1 + g.rnd.IntN(8)))})
	case r < 80 && hasLot:
		res, ok = g.submit(id, auction.CmdLotSetAmount, auction.SetLotAmount{LotID: lot.ID, Amount: lot.Total / 2})
	case r < 83 && len(st.Lots) >= 2:
		other := st.Lots[(indexOf(st.Lots, lot.ID)+1)%len(st.Lots)]
		res, ok = g.submit(id, auction.CmdLotMerge, auction.MergeLots{TargetLotID: lot.ID, SourceLotIDs: []string{other.ID}})
	case r < 86 && hasLot && len(lot.Bids) > 0:
		b := lot.Bids[g.rnd.IntN(len(lot.Bids))]
		res, ok = g.submit(id, auction.CmdBidRemove, auction.RemoveBid{LotID: lot.ID, BidID: b.ID, PaidBids: auction.PaidAccept})
	case r < 88 && hasLot:
		res, ok = g.submit(id, auction.CmdLotDelete, auction.DeleteLot{LotID: lot.ID, PaidBids: auction.PaidAccept})
	case r < 91 && hasLot:
		var bp *int
		if g.rnd.IntN(2) == 0 {
			v := 500 + g.rnd.IntN(3000)
			bp = &v
		}
		res, ok = g.submit(id, auction.CmdLotLock, auction.LockLot{LotID: lot.ID, LockedBP: bp})
	case r < 94 && *lastSeq > 0:
		res, ok = g.submit(id, auction.CmdUndo, auction.Undo{Seqs: []int64{*lastSeq}})
	case r < 95 && st.Seq > 3:
		res, ok = g.submit(id, auction.CmdRollback, auction.Rollback{ToSeq: st.Seq - 1 - int64(g.rnd.IntN(3)), SeenSeq: st.Seq})
	case r < 97:
		n := 1 + g.rnd.IntN(2)
		lots := make([]auction.SavedLot, n)
		for i := range lots {
			lots[i] = genLinked[g.rnd.IntN(len(genLinked))]
			if g.rnd.IntN(2) == 0 {
				lots[i].Amount = int64(100 * (1 + g.rnd.IntN(5)))
			}
		}
		res, ok = g.submit(id, auction.CmdLotsReplace, auction.ReplaceLots{Mode: auction.ReplaceModeAppend,
			Reason: auction.ReplaceReasonLoad, Lots: lots})
	case r < 99:
		// Lots added before keep their type: lot types then differ from the auction's.
		res, ok = g.submit(id, auction.CmdAuctionSetType, auction.SetAuctionType{Type: genTypes[g.rnd.IntN(len(genTypes))]})
	default:
		res, ok = g.submit(id, auction.CmdAuctionRename, auction.RenameAuction{Name: fmt.Sprintf("Renamed %d", g.rnd.IntN(100))})
	}
	if ok && res.FirstSeq > 0 {
		*lastSeq = res.Seq
	}
}

func indexOf(lots []dto.Lot, id string) int {
	for i, l := range lots {
		if l.ID == id {
			return i
		}
	}
	return 0
}

// end places every pending bid and ends the auction: top bid, wheel or no winner.
func (g *generator) end(id string, mode int) {
	g.t.Helper()
	for range 200 {
		st := g.state(id)
		if len(st.Pending) == 0 {
			break
		}
		if lot, ok := g.randomLot(st); ok && g.rnd.IntN(3) > 0 {
			g.submit(id, auction.CmdQueuePlace, auction.PlacePendingBid{BidID: st.Pending[0].ID, LotID: lot.ID})
		} else {
			g.submit(id, auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: st.Pending[0].ID, Name: "From queue"})
		}
	}
	st := g.state(id)
	switch mode {
	case 0: // top bid
		var top *dto.Lot
		for i := range st.Lots {
			if top == nil || st.Lots[i].Effective > top.Effective {
				top = &st.Lots[i]
			}
		}
		if top != nil && top.Effective > 0 {
			if _, ok := g.submit(id, auction.CmdAuctionEnd, auction.EndAuction{WinnerLotID: &top.ID}); ok {
				return
			}
		}
	case 1: // wheel
		if res, ok := g.submit(id, auction.CmdWheelSpin, auction.WheelSpin{}); ok {
			if _, ok := g.submit(id, auction.CmdWheelConfirm, auction.WheelConfirm{SpinSeq: res.Seq}); ok {
				return
			}
		}
	}
	if _, ok := g.submit(id, auction.CmdAuctionEnd, auction.EndAuction{}); !ok {
		g.t.Fatalf("end %s without a winner was refused", id)
	}
}

// auction creates, plays and ends one auction starting at the clock's time.
func (g *generator) auction(i, steps int) string {
	g.t.Helper()
	ctx, cancel := context.WithTimeout(g.ctx, 10*time.Second)
	defer cancel()
	sum, err := g.e.Create(ctx, g.streamer, dto.CreateAuctionRequest{Name: fmt.Sprintf("Auction %d", i), Type: genTypes[g.rnd.IntN(len(genTypes))]})
	if err != nil {
		g.t.Fatalf("create: %v", err)
	}
	var last int64
	if i%4 == 3 {
		set := auction.SetAuctionType{Type: genCustomType, TypeLabel: genCustomLabels[(i/4)%2]}
		if res, ok := g.submit(sum.ID, auction.CmdAuctionSetType, set); !ok {
			g.t.Fatalf("set custom type on %s was refused", sum.ID)
		} else {
			last = res.Seq
		}
	}
	for range steps {
		g.step(sum.ID, &last)
	}
	g.end(sum.ID, i%3)
	return sum.ID
}

// genFixture plays n auctions over days days ending before end, projects them, erases one
// Twitch viewer and hides one auction. It returns the streamer and the final snapshots.
func genFixture(t testing.TB, pool *pgxpool.Pool, seed uint64, n, days, steps int, end time.Time) (*generator, []auction.Auction) {
	t.Helper()
	start := end.Add(-time.Duration(days) * 24 * time.Hour)
	g := newGenerator(t, pool, seed, start)
	var ids []string
	for i := range n {
		// Auctions start in the evening (UTC 15:00–23:59) and run a few hours, so bids and
		// ends cross local midnights in Moscow, Los Angeles and Tokyo.
		day := start.Add(time.Duration(i*days/n) * 24 * time.Hour)
		at := time.Date(day.Year(), day.Month(), day.Day(), 15+g.rnd.IntN(9), g.rnd.IntN(60), 0, 0, time.UTC)
		if at.After(g.clock.Now()) {
			g.clock.set(at)
		}
		ids = append(ids, g.auction(i, steps))
	}
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `UPDATE participants SET nickname = 'Anonymous', erased_at = now() WHERE id = $1`, g.twitch[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `UPDATE auctions SET public_hidden = true WHERE id = $1`, ids[len(ids)/2]); err != nil {
		t.Fatal(err)
	}
	snaps := finalSnapshots(t, pool, g.streamer)
	if len(snaps) != n {
		t.Fatalf("%d final snapshots, want %d", len(snaps), n)
	}
	staff := staffOf(t, pool, g.streamer)
	for _, a := range snaps {
		projectForTest(t, pool, a, staff)
	}
	return g, snaps
}
