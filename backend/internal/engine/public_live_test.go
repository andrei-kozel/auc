package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// M5 PR 14: the public live board (m5-design §3.3).

type frozenClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFrozenClock() *frozenClock { return &frozenClock{now: time.Now().UTC()} }

func (c *frozenClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *frozenClock) add(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

var allRules = PublicRules{ShowTotals: true, ShowChances: true, ShowNicknames: true, Profanity: true, Version: 1<<20 + 1}

func (h *harness) public(e *Engine, id string, r PublicRules) (PublicSnapshot, dto.PublicLive) {
	h.t.Helper()
	snap, err := e.PublicLive(context.Background(), id, r)
	if err != nil {
		h.t.Fatalf("public live: %v", err)
	}
	var out dto.PublicLive
	if err := json.Unmarshal(snap.Body, &out); err != nil {
		h.t.Fatalf("%v: %s", err, snap.Body)
	}
	return snap, out
}

func (h *harness) pendingID(e *Engine, id, nick string) string {
	h.t.Helper()
	for _, b := range h.state(e, id).Pending {
		if b.Nickname == nick {
			return b.ID
		}
	}
	h.t.Fatalf("no pending bid of %s", nick)
	return ""
}

func boardLot(t *testing.T, b dto.PublicLive, number int) dto.PublicLot {
	t.Helper()
	for _, l := range b.Lots {
		if l.Number == number {
			return l
		}
	}
	t.Fatalf("no lot %d on the board: %+v", number, b.Lots)
	return dto.PublicLot{}
}

func TestPublicLive(t *testing.T) {
	h := newHarness(t)
	clk := newFrozenClock()
	e := h.engine("i1", func(o *Options) { o.Now = clk.Now })
	id := h.create(e, "Fuck Friday", "games")
	ctx := context.Background()
	builds := func() float64 { return counterValue(t, e.m.publicBuilds) }

	// Twitch bids from alice, bob and carol; a staff bid (lot.add with an amount) and a staff
	// addCost; a profane lot name.
	alice, bob, carol := h.inboxRow(500, "alice", ""), h.inboxRow(300, "bob", ""), h.inboxRow(200, "carol", "")
	for _, in := range []auction.IncomingBid{alice, bob, carol} {
		h.deliver(e, in)
	}
	h.submit(e, id, cmdReq(auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: h.pendingID(e, id, "alice"), Name: "Silksong"}))
	silk := lotByName(h.state(e, id), "Silksong")
	h.submit(e, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: h.pendingID(e, id, "bob"), LotID: silk.ID}))
	h.submit(e, id, cmdReq(auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: h.pendingID(e, id, "carol"), Name: "Hades"}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "fuck yeah", Amount: 100}))
	h.submit(e, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: silk.ID, Amount: 50}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Empty"}))
	st := h.state(e, id)
	hades, yeah := lotByName(st, "Hades"), lotByName(st, "fuck yeah")

	snap, b := h.public(e, id, allRules)
	if b.State != dto.PublicLiveRunning || b.Seq != st.Seq || snap.Seq != st.Seq || b.Auction == nil || b.Auction.ID != id ||
		b.Auction.Name != "F*** Friday" || b.Timer == nil || b.Timer.State != "stopped" || b.MoreLots != 0 ||
		b.TotalsHidden || b.ChancesHidden || b.ServerTimeMs != clk.Now().UnixMilli() {
		t.Fatalf("board %s", snap.Body)
	}
	if want := fmt.Sprintf(`W/"%s-%d-%d-`, id, st.Seq, allRules.Version); !strings.HasPrefix(snap.ETag, want) {
		t.Fatalf("etag %q, want prefix %q", snap.ETag, want)
	}
	// By effective amount, ties by number; totals, chances (Σ 10000 here), contributors
	// without the staff participant, profanity masked.
	var names []string
	sum := 0
	for _, l := range b.Lots {
		names = append(names, l.Name)
		if l.ChanceBp != nil {
			sum += *l.ChanceBp
		}
	}
	if strings.Join(names, "|") != "Silksong|Hades|f*** yeah|Empty" || sum != 10_000 {
		t.Fatalf("lots %v, Σ chance %d", names, sum)
	}
	l := boardLot(t, b, silk.Number)
	if *l.Total != 850 || *l.ChanceBp != 7391 || strings.Join(l.Contributors, ",") != "alice,bob" {
		t.Fatalf("silksong %+v", l)
	}
	if l := boardLot(t, b, yeah.Number); *l.Total != 100 || l.Contributors != nil {
		t.Fatalf("staff lot %+v", l)
	}
	if strings.Contains(string(snap.Body), "message") || strings.Contains(string(snap.Body), alice.ParticipantID) {
		t.Fatalf("private data on the board: %s", snap.Body)
	}

	// Cached: the same snapshot, no build.
	n := builds()
	if again, _ := h.public(e, id, allRules); again.ETag != snap.ETag || string(again.Body) != string(snap.Body) || builds() != n {
		t.Fatal("not served from the cache")
	}

	// A command moves the auction on: within 500 ms of the build the old board is served
	// (stale), after it a new one is built.
	h.submit(e, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: hades.ID, Amount: 1}))
	clk.add(100 * time.Millisecond)
	if s, _ := h.public(e, id, allRules); s.Seq != st.Seq || builds() != n {
		t.Fatalf("stale window: seq %d, builds %v", s.Seq, builds()-n)
	}
	clk.add(500 * time.Millisecond)
	if s, _ := h.public(e, id, allRules); s.Seq != st.Seq+1 || builds() != n+1 {
		t.Fatalf("after the stale window: seq %d, builds %v", s.Seq, builds()-n)
	}

	// What the actor is not told of: a redaction (bob), an erasure without the engine call
	// (carol), an admin's lot redaction (Hades). Seen after publicMaxAge.
	h.exec(`INSERT INTO public_redactions (id, streamer_id, kind, participant_id) VALUES ($1, $2, 'participant', $3)`,
		uuid.NewString(), h.user, bob.ParticipantID)
	h.exec(`UPDATE participants SET erased_at = now() WHERE id = $1`, carol.ParticipantID)
	h.exec(`INSERT INTO public_redactions (id, streamer_id, kind, auction_id, lot_id, by_admin) VALUES ($1, $2, 'lot', $3, $4, true)`,
		uuid.NewString(), h.user, id, hades.ID)
	clk.add(time.Second)
	if _, b := h.public(e, id, allRules); strings.Join(boardLot(t, b, silk.Number).Contributors, ",") != "alice,bob" {
		t.Fatal("rebuilt before publicMaxAge")
	}
	clk.add(publicMaxAge)
	_, b = h.public(e, id, allRules)
	if l := boardLot(t, b, silk.Number); strings.Join(l.Contributors, ",") != "alice" {
		t.Fatalf("silksong after redaction %+v", l)
	}
	if l := boardLot(t, b, hades.Number); l.Name != "" || !l.NameHidden || l.Contributors != nil || *l.Total != 201 {
		t.Fatalf("hades after redactions %+v", l)
	}

	// ParticipantsErased drops the cache at once (no stale window).
	h.exec(`UPDATE participants SET nickname = 'Anonymous', erased_at = now() WHERE id = $1`, alice.ParticipantID)
	e.ParticipantsErased(ctx, h.user, []string{alice.ParticipantID})
	if _, b := h.public(e, id, allRules); boardLot(t, b, silk.Number).Contributors != nil {
		t.Fatalf("after erasure %+v", boardLot(t, b, silk.Number))
	}

	// Rules: another version is rebuilt (past the stale window); everything off.
	clk.add(time.Second)
	off := PublicRules{Version: allRules.Version + 1}
	snap, b = h.public(e, id, off)
	if !b.TotalsHidden || !b.ChancesHidden || !strings.Contains(string(snap.Body), `"name":"fuck yeah"`) {
		t.Fatalf("rules off: %s", snap.Body)
	}
	for _, l := range b.Lots {
		if l.Total != nil || l.ChanceBp != nil || l.Contributors != nil {
			t.Fatalf("rules off: %+v", l)
		}
	}

	// A running timer: serverTimeMs is the time of each response, and there is no ETag.
	h.submit(e, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	clk.add(time.Second)
	snap, b = h.public(e, id, off)
	if snap.ETag != "" || b.Timer.State != "running" || b.ServerTimeMs != clk.Now().UnixMilli() {
		t.Fatalf("running: etag %q, %s", snap.ETag, snap.Body)
	}
	clk.add(200 * time.Millisecond)
	n = builds()
	if _, b2 := h.public(e, id, off); b2.ServerTimeMs != clk.Now().UnixMilli() || builds() != n || b2.Seq != b.Seq {
		t.Fatalf("running, cached: %+v", b2)
	}

	// Public reads keep the actor up; without them (and commands) it idles out.
	if err := h.runningActor(e, id).query(ctx, func(a *actor) {
		a.state.Timer.State = auction.TimerStopped // idle() only; the actor stops nothing here
		a.lastCommand = clk.Now().Add(-time.Hour)
		if a.idle() {
			t.Error("idle while the board is read")
		}
		a.pubRead.Store(clk.Now().Add(-time.Hour).UnixNano())
		if !a.idle() {
			t.Error("not idle without readers")
		}
		a.state.Timer.State = auction.TimerRunning
		a.pubRead.Store(clk.Now().UnixNano())
	}); err != nil {
		t.Fatal(err)
	}

	// Ended: not found (the handler answers "none").
	winner := silk.ID
	h.submit(e, id, cmdReq(auction.CmdTimerPause, auction.PauseTimer{}))
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{WinnerLotID: &winner}))
	if _, err := e.PublicLive(ctx, id, allRules); !errors.Is(err, ErrNotFound) {
		t.Fatalf("ended: %v", err)
	}
	if _, err := e.PublicLive(ctx, uuid.NewString(), allRules); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}

func (h *harness) exec(sql string, args ...any) {
	h.t.Helper()
	if _, err := h.pool.Exec(context.Background(), sql, args...); err != nil {
		h.t.Fatalf("%s: %v", sql, err)
	}
}

func (h *harness) runningActor(e *Engine, id string) *actor {
	h.t.Helper()
	e.mu.Lock()
	defer e.mu.Unlock()
	a := e.actors[id]
	if a == nil {
		h.t.Fatal("no actor")
	}
	return a
}

func TestPublicLiveTopLots(t *testing.T) {
	h := newHarness(t)
	e := h.engine("i1")
	id := h.create(e, "Many", "games")
	// 103 lots: amounts 1..100 then three of 50 (ties by number).
	for i := 1; i <= 103; i++ {
		amount := int64(i)
		if i > 100 {
			amount = 50
		}
		h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: fmt.Sprintf("Lot %d", i), Amount: amount}))
	}
	_, b := h.public(e, id, allRules)
	if len(b.Lots) != publicLots || b.MoreLots != 3 {
		t.Fatalf("%d lots, %d more", len(b.Lots), b.MoreLots)
	}
	// 100..51, then 50 (lot 50) before 101, 102, 103, then 49..
	if b.Lots[0].Number != 100 || b.Lots[49].Number != 51 || b.Lots[50].Number != 50 || b.Lots[51].Number != 101 ||
		b.Lots[53].Number != 103 || b.Lots[99].Number != 4 {
		t.Fatalf("order %v %v %v %v %v %v", b.Lots[0].Number, b.Lots[49].Number, b.Lots[50].Number, b.Lots[51].Number, b.Lots[53].Number, b.Lots[99].Number)
	}
	// Chances are of the whole pool, so the board's add to less than 10000.
	sum := 0
	for _, l := range b.Lots {
		sum += *l.ChanceBp
	}
	if sum >= 10_000 || sum < 9_900 {
		t.Fatalf("Σ chance %d", sum)
	}
}

func TestPublicLiveConcurrentBuild(t *testing.T) {
	// Concurrent misses share one build; blocked streamers get ErrBlocked.
	h := newHarness(t)
	e := h.engine("i1")
	id := h.create(e, "Busy", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A", Amount: 10}))
	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for range 20 {
		wg.Go(func() {
			if _, err := e.PublicLive(context.Background(), id, allRules); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if n := counterValue(t, e.m.publicBuilds); n != 1 {
		t.Fatalf("%v builds for 20 concurrent reads", n)
	}
	if err := e.Block(context.Background(), h.user); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PublicLive(context.Background(), id, allRules); !errors.Is(err, ErrBlocked) {
		t.Fatalf("blocked: %v", err)
	}
}

func TestPublicLiveOverflowSafeChanceAndContributorOrder(t *testing.T) {
	h := newHarness(t)
	clk := newFrozenClock()
	e := h.engine("i1", func(o *Options) { o.Now = clk.Now })
	id := h.create(e, "OrderAndBig", "games")

	// Alice enters the queue first, Bob enters later, but Bob is placed into the lot first:
	// contributors must still list Alice before Bob (earliest CreatedAt).
	alice := h.inboxRow(100, "alice", "")
	h.deliver(e, alice)
	clk.add(time.Minute)
	bob := h.inboxRow(100, "bob", "")
	h.deliver(e, bob)
	h.submit(e, id, cmdReq(auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: h.pendingID(e, id, "bob"), Name: "Main"}))
	mainLot := lotByName(h.state(e, id), "Main")
	h.submit(e, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: h.pendingID(e, id, "alice"), LotID: mainLot.ID}))

	// Add a large unlocked lot and a 9999 bp locked lot whose effective amount overflows eff*20000 in int64.
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Huge", Amount: 1_000_000_000}))
	huge := lotByName(h.state(e, id), "Huge")
	for range 49 {
		h.submit(e, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: huge.ID, Amount: 1_000_000_000}))
	}
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Locked", Amount: 100}))
	locked := lotByName(h.state(e, id), "Locked")
	bp := 9999
	h.submit(e, id, cmdReq(auction.CmdLotLock, auction.LockLot{LotID: locked.ID, LockedBP: &bp}))

	_, b := h.public(e, id, allRules)
	lMain := boardLot(t, b, mainLot.Number)
	if len(lMain.Contributors) != 2 || lMain.Contributors[0] != "alice" || lMain.Contributors[1] != "bob" {
		t.Fatalf("contributors = %v, want [alice bob]", lMain.Contributors)
	}
	lLocked := boardLot(t, b, locked.Number)
	if lLocked.ChanceBp == nil || *lLocked.ChanceBp != 9999 {
		t.Fatalf("locked chanceBp = %v, want 9999", lLocked.ChanceBp)
	}
}

// TestPublicLiveSwitchMatrix: every combination of the page's switches decides alone what the
// board carries (m5-design §3.2, §12.2).
func TestPublicLiveSwitchMatrix(t *testing.T) {
	h := newHarness(t)
	clk := newFrozenClock()
	e := h.engine("i1", func(o *Options) { o.Now = clk.Now })
	id := h.create(e, "Matrix", "games")
	h.deliver(e, h.inboxRow(500, "fuckface", "secretmsg"))
	h.submit(e, id, cmdReq(auction.CmdQueueCreateLot, auction.CreateLotFromBid{BidID: h.pendingID(e, id, "fuckface"), Name: "fuck"}))
	for i := range 16 {
		r := PublicRules{ShowTotals: i&1 != 0, ShowChances: i&2 != 0, ShowNicknames: i&4 != 0, Profanity: i&8 != 0, Version: int64(100 + i)}
		clk.add(time.Second) // past the stale window
		snap, b := h.public(e, id, r)
		l, body := b.Lots[0], string(snap.Body)
		if (l.Total != nil) != r.ShowTotals || b.TotalsHidden == r.ShowTotals ||
			(l.ChanceBp != nil) != r.ShowChances || b.ChancesHidden == r.ShowChances ||
			(len(l.Contributors) == 1) != r.ShowNicknames || strings.Contains(body, "face") != (r.ShowNicknames && !r.Profanity) ||
			strings.Contains(body, "fuck") == r.Profanity || strings.Contains(body, "secretmsg") {
			t.Errorf("%+v: %s", r, body)
		}
	}
}

// TestPublicLiveLoad is the §12.2 budget: 200 concurrent readers of a 2,000-lot auction that
// keeps changing cost at most two builds per second. The 5 ms p99 of a cache hit is logged,
// and only a gross miss fails: CI machines share their cores and run the race detector.
func TestPublicLiveLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("load test")
	}
	h := newHarness(t)
	e := h.engine("i1")
	id := h.create(e, "Load", "games")
	lots := make([]auction.SavedLot, 2000)
	for i := range lots {
		lots[i] = auction.SavedLot{Name: fmt.Sprintf("Lot %d", i), Amount: int64(i + 1)}
	}
	h.submit(e, id, cmdReq(auction.CmdLotsReplace, auction.ReplaceLots{Mode: "replace", Reason: "import", Lots: lots}))
	first := h.state(e, id).Lots[0].ID
	h.public(e, id, allRules)
	before, start := counterValue(t, e.m.publicBuilds), time.Now()
	const window = 2 * time.Second
	var wg sync.WaitGroup
	times := make([][]time.Duration, 200)
	for i := range times {
		wg.Go(func() {
			for time.Since(start) < window {
				at := time.Now()
				if _, err := e.PublicLive(context.Background(), id, allRules); err != nil {
					t.Errorf("public live: %v", err)
					return
				}
				times[i] = append(times[i], time.Since(at))
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
	for time.Since(start) < window {
		h.submit(e, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: first, Amount: 1}))
		time.Sleep(100 * time.Millisecond)
	}
	wg.Wait()
	builds, elapsed := counterValue(t, e.m.publicBuilds)-before, time.Since(start)
	if limit := 2*elapsed.Seconds() + 1; builds < 1 || builds > limit {
		t.Errorf("%v builds in %v, want 1 to %.0f", builds, elapsed, limit)
	}
	all := slices.Concat(times...)
	slices.Sort(all)
	p99 := all[len(all)*99/100]
	t.Logf("%d reads, %v builds, p50 %v, p99 %v", len(all), builds, all[len(all)/2], p99)
	if p99 > 250*time.Millisecond {
		t.Errorf("p99 %v (budget 5 ms on a quiet machine)", p99)
	}
}
