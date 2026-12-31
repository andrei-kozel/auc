package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/engine"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
	"auc/backend/internal/twitch/eventsub"
)

// End-to-end with the real engine and River (m3-design §10.2, B): signed webhook → inbox →
// inbox.deliver → engine commit → the subscriber's `events` frame.

// frames records bid.add ops of a subscription with their arrival time.
type frames struct {
	mu   sync.Mutex
	seen map[string]time.Time // bid id → first time seen
	adds map[string]int       // bid id → bid.add ops seen
}

func (s *frames) Enqueue(msg []byte) {
	now := time.Now()
	var m realtime.ServerMessage
	if json.Unmarshal(msg, &m) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	add := func(b *dto.Bid) {
		if _, ok := s.seen[b.ID]; !ok {
			s.seen[b.ID] = now
		}
		s.adds[b.ID]++
	}
	for _, ev := range m.Events {
		for _, op := range ev.Ops {
			if op.Op == dto.OpBidAdd && op.Bid != nil && op.Where == dto.WherePending {
				add(op.Bid)
			}
		}
	}
}

func (s *frames) Ended(string) {}

func (s *frames) at(id string) (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.seen[id]
	return t, ok
}

// liveSetup is a fixture with a real engine, a running worker and a live auction.
func liveSetup(t *testing.T, f *fixture, instance string, mod ...func(*engine.Options)) *engine.Engine {
	t.Helper()
	opts := engine.Options{InstanceID: instance, CheckInvariants: true, OnRedemptions: f.svc.RedemptionsWanted,
		LeaseTTL: 2 * time.Second, RenewEvery: 500 * time.Millisecond, AcquireRetry: 300 * time.Millisecond}
	for _, m := range mod {
		m(&opts)
	}
	eng := engine.New(f.pool, slog.New(slog.DiscardHandler), nil, opts)
	ctx, cancel := context.WithCancel(f.ctx)
	eng.Start(ctx)
	t.Cleanup(func() {
		d, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = eng.Drain(d)
		cancel()
	})
	f.svc.SetEngine(eng)
	go f.svc.Run(ctx)
	f.exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1::text, $1::uuid, 'Streamer')
		ON CONFLICT DO NOTHING`, f.streamer)
	return eng
}

func createAuction(t *testing.T, f *fixture, eng *engine.Engine) string {
	t.Helper()
	sum, err := eng.Create(f.ctx, f.streamer, dto.CreateAuctionRequest{Name: "Live", Type: "games"})
	if err != nil {
		t.Fatal(err)
	}
	return sum.ID
}

func (f *fixture) inboxID(external string) string {
	f.t.Helper()
	var id string
	if err := f.pool.QueryRow(f.ctx, `SELECT id::text FROM inbox WHERE external_id = $1`, external).Scan(&id); err != nil {
		f.t.Fatalf("inbox row of %s: %v", external, err)
	}
	return id
}

func waitFor(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// The 2-second target and exactly-once under resends: 50 redemptions, each sent three times
// (the same message id, then a new one), every bid in the subscriber's frames within 2 s and
// exactly once.
func TestLiveDeliveryWithinTwoSecondsExactlyOnce(t *testing.T) {
	f := newFixture(t)
	eng := liveSetup(t, f, "inst-1")
	f.runWorker()
	auctionID := createAuction(t, f, eng)
	sub := &frames{seen: map[string]time.Time{}, adds: map[string]int{}}
	cancel, err := eng.Subscribe(f.ctx, realtime.Principal{UserID: f.streamer}, auctionID, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	const n = 50
	sent := map[string]time.Time{}
	for i := range n {
		ext := fmt.Sprintf("r-%03d", i)
		b := body(t, eventsub.TypeRedemptionAdd, redemption(ext, fmt.Sprintf("Viewer%d", i), "Lot", 100, ourReward))
		start := time.Now()
		for j, msgID := range []string{"m-" + ext, "m-" + ext, "m2-" + ext} {
			if rec := sendTo(f.server, b, req{msgID: msgID}, time.Now()); rec.Code != 204 {
				t.Fatalf("%s send %d: %d", ext, j, rec.Code)
			}
		}
		sent[f.inboxID(ext)] = start
		time.Sleep(20 * time.Millisecond)
	}
	waitFor(t, 10*time.Second, "every bid in the frames", func() bool {
		for id := range sent {
			if _, ok := sub.at(id); !ok {
				return false
			}
		}
		return true
	})
	var lat []time.Duration
	for id, at := range sent {
		seen, _ := sub.at(id)
		d := seen.Sub(at)
		lat = append(lat, d)
		if d >= 2*time.Second {
			t.Errorf("redemption %s took %v", id, d)
		}
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	t.Logf("webhook → events frame: p50 %v, p99 %v, max %v", lat[len(lat)/2], lat[len(lat)*99/100], lat[len(lat)-1])

	time.Sleep(300 * time.Millisecond) // any late duplicate would arrive now
	sub.mu.Lock()
	for id, c := range sub.adds {
		if c != 1 {
			t.Errorf("bid %s added %d times", id, c)
		}
	}
	sub.mu.Unlock()
	st, err := eng.State(f.ctx, f.streamer, auctionID)
	if err != nil || len(st.Pending) != n {
		t.Fatalf("pending = %d, %v", len(st.Pending), err)
	}
	if n := f.count(`SELECT count(*) FROM inbox WHERE state = 'delivered' AND auction_id = $1`, auctionID); n != 50 {
		t.Fatalf("%d delivered rows", n)
	}
	if v, err := eng.Verify(f.ctx, f.streamer, auctionID); err != nil || !v.OK {
		t.Fatalf("verify: %+v %v", v, err)
	}
	if got := metricValue(f.svc.m.delivery); got != n {
		t.Fatalf("delivery histogram has %v samples, want one per delivered row (%d)", got, n)
	}
}

// A restart between the webhook's commit and the delivery: the job waits in the table and is
// delivered once when a worker starts; repeated and concurrent runs of the job (recover,
// retries, a crash after the commit) add nothing.
func TestLiveRestartAndRepeatedJobsDeliverOnce(t *testing.T) {
	f := newFixture(t)
	eng := liveSetup(t, f, "inst-1")
	auctionID := createAuction(t, f, eng)
	for i := range 5 {
		if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption(fmt.Sprintf("r-%d", i), "V", "", 100, ourReward)), req{}); rec.Code != 204 {
			t.Fatal(rec.Code)
		}
	}
	// "Restart": no worker ran yet; the rows are pending with their jobs.
	if n := f.count(`SELECT count(*) FROM inbox WHERE state = 'pending'`); n != 5 {
		t.Fatalf("%d pending", n)
	}
	id := f.inboxID("r-0")
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			for {
				err := f.svc.deliver(f.ctx, id)
				if err == nil || !transient(err) {
					return
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
	wg.Wait()
	f.runWorker()
	waitFor(t, 10*time.Second, "all delivered", func() bool {
		return f.count(`SELECT count(*) FROM inbox WHERE state = 'delivered'`) == 5
	})
	st, err := eng.State(f.ctx, f.streamer, auctionID)
	if err != nil || len(st.Pending) != 5 {
		t.Fatalf("pending bids = %d, %v", len(st.Pending), err)
	}
	ids := make([]string, len(st.Pending))
	for i, b := range st.Pending {
		ids[i] = b.ID
	}
	slices.Sort(ids)
	if len(slices.Compact(ids)) != 5 {
		t.Fatalf("duplicate bids: %v", ids)
	}
	// Running a finished job again changes nothing.
	if err := f.svc.deliver(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	if st, _ := eng.State(f.ctx, f.streamer, auctionID); len(st.Pending) != 5 {
		t.Fatalf("pending after a repeated job = %d", len(st.Pending))
	}
}

// Two app instances on one database, both receiving the same redemptions (resends land on
// either): exactly one bid each.
func TestLiveTwoInstancesExactlyOnce(t *testing.T) {
	f1 := newFixture(t)
	eng1 := liveSetup(t, f1, "inst-1")
	f2 := f1.secondInstance(t)
	liveSetup(t, f2, "inst-2")
	f1.runWorker()
	f2.runWorker()
	auctionID := createAuction(t, f1, eng1)

	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		ext := fmt.Sprintf("r-%02d", i)
		b := body(t, eventsub.TypeRedemptionAdd, redemption(ext, "V", "", 100, ourReward))
		for j, h := range []*fixture{f1, f2, f1, f2} {
			wg.Go(func() {
				if rec := sendTo(h.server, b, req{msgID: fmt.Sprintf("%s-%d", ext, j%3)}, time.Now()); rec.Code != 204 {
					t.Errorf("%s via instance %d: %d", ext, j%2+1, rec.Code)
				}
			})
		}
	}
	wg.Wait()
	waitFor(t, 20*time.Second, "all delivered", func() bool {
		return f1.count(`SELECT count(*) FROM inbox WHERE state = 'delivered'`) == n
	})
	if c := f1.count(`SELECT count(*) FROM inbox`); c != n {
		t.Fatalf("%d inbox rows, want %d", c, n)
	}
	st, err := eng1.State(f1.ctx, f1.streamer, auctionID)
	if err != nil {
		// The other instance may own the lease now.
		t.Logf("state via instance 1: %v", err)
	}
	if err == nil && len(st.Pending) != n {
		t.Fatalf("pending bids = %d, want %d", len(st.Pending), n)
	}
	var events int
	if err := f1.pool.QueryRow(f1.ctx, `SELECT count(*) FROM auction_events WHERE auction_id = $1 AND type = 'BidQueued'`, auctionID).Scan(&events); err != nil {
		t.Fatal(err)
	}
	if events != n {
		t.Fatalf("%d BidQueued events, want %d", events, n)
	}
}

// secondInstance is another Service and webhook on the same database and connection.
func (f *fixture) secondInstance(t *testing.T) *fixture {
	t.Helper()
	g := &fixture{t: t, ctx: f.ctx, pool: f.pool, streamer: f.streamer, connID: f.connID, dir: f.dir,
		events: f.events, eng: f.eng, twitch: f.twitch}
	g.now.Store(f.now.Load())
	svc, err := New(Options{Pool: f.pool, Logger: slog.New(slog.DiscardHandler), Directory: f.dir, Twitch: f.twitch,
		OnRedemptions: func(string) {}})
	if err != nil {
		t.Fatal(err)
	}
	svc.SetJobs(f.svc.jobs)
	g.svc = svc
	g.hook = NewWebhook(WebhookOptions{Logger: slog.New(slog.DiscardHandler), Secrets: []string{testSecret}, Ingest: svc, Events: f.events})
	g.server = wrapServer(g.hook)
	return g
}

// §11: no live auction → dropped and one CANCELED call; over the bid cap → the same.
func TestLiveNoAuctionAndCapAreRefunded(t *testing.T) {
	f := newFixture(t)
	eng := liveSetup(t, f, "inst-1", func(o *engine.Options) { o.Entitlements = auction.Entitlements{MaxBids: 2, MaxLots: 10} })
	f.runWorker()
	send := func(ext string) {
		f.twitch.add(ext, ourReward, "unfulfilled")
		if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption(ext, "V", "", 100, ourReward)), req{}); rec.Code != 204 {
			t.Fatal(rec.Code)
		}
	}
	send("early")
	waitFor(t, 10*time.Second, "refund without an auction", func() bool {
		_, reason, status, _, _ := f.inbox(f.inboxID("early"))
		return reason == "no_auction" && status == "canceled"
	})
	// The row is settled before its job is: a refund asked for in between is skipped as a
	// duplicate of the finishing job and waits for the next sweep (SweepArgs), up to a minute.
	waitFor(t, 10*time.Second, "the first refund's job to finish", func() bool {
		return f.count(`SELECT count(*) FROM river_job WHERE kind = 'redemptions.apply' AND finalized_at IS NULL`) == 0
	})
	auctionID := createAuction(t, f, eng)
	for _, ext := range []string{"a", "b", "c"} {
		send(ext)
	}
	// The three deliveries run concurrently, so any one of them may be the one over the cap.
	over := ""
	waitFor(t, 10*time.Second, "refund over the cap", func() bool {
		over = ""
		delivered := 0
		for _, ext := range []string{"a", "b", "c"} {
			state, reason, status, _, _ := f.inbox(f.inboxID(ext))
			switch {
			case state == "delivered":
				delivered++
			case reason == "cap" && status == "canceled":
				over = ext
			}
		}
		return delivered == 2 && over != ""
	})
	if st, _ := eng.State(f.ctx, f.streamer, auctionID); len(st.Pending) != 2 {
		t.Fatalf("pending = %d, want 2", len(st.Pending))
	}
	f.twitch.mu.Lock()
	defer f.twitch.mu.Unlock()
	cancels := 0
	for _, c := range f.twitch.calls {
		if strings.HasPrefix(c, "update") && strings.HasSuffix(c, " canceled") {
			cancels++
		}
	}
	if cancels != 2 || f.twitch.status["early"] != "canceled" || f.twitch.status[over] != "canceled" {
		t.Fatalf("Twitch calls %v, statuses %v", f.twitch.calls, f.twitch.status)
	}
}

// §6.5 with the real engine: a redemption canceled on Twitch leaves the live auction.
func TestLiveCanceledOnTwitchLeavesTheAuction(t *testing.T) {
	f := newFixture(t)
	eng := liveSetup(t, f, "inst-1")
	f.runWorker()
	auctionID := createAuction(t, f, eng)
	for _, ext := range []string{"keep", "cancel"} {
		if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption(ext, "V", "", 100, ourReward)), req{}); rec.Code != 204 {
			t.Fatal(rec.Code)
		}
	}
	waitFor(t, 10*time.Second, "both delivered", func() bool {
		return f.count(`SELECT count(*) FROM inbox WHERE state = 'delivered'`) == 2
	})
	ev := redemption("cancel", "V", "", 100, ourReward)
	ev.Status = eventsub.RedemptionCanceled
	if rec := f.send(body(t, eventsub.TypeRedemptionUpdate, ev), req{}); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	gone := f.inboxID("cancel")
	waitFor(t, 10*time.Second, "the canceled bid removed", func() bool {
		st, err := eng.State(f.ctx, f.streamer, auctionID)
		if err != nil || len(st.Pending) != 1 {
			return false
		}
		return st.Pending[0].ID != gone
	})
	if _, _, status, _, se := f.inbox(gone); status != "canceled" || se != "" {
		t.Fatalf("row: %s %q", status, se)
	}
	if v, err := eng.Verify(f.ctx, f.streamer, auctionID); err != nil || !v.OK {
		t.Fatalf("verify: %+v %v", v, err)
	}
}

// With the real engine: a refund from the redemptions page racing an earlier "remove
// without refund" from another tab skips the redemption as in progress; it is not refunded
// (its Twitch status stays the one asked first).
func TestLiveRefundAfterRemoveWithoutRefundIsInProgress(t *testing.T) {
	f := newFixture(t)
	eng := liveSetup(t, f, "inst-1")
	f.runWorker()
	auctionID := createAuction(t, f, eng)
	if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption("r-1", "V", "", 100, ourReward)), req{}); rec.Code != 204 {
		t.Fatal(rec.Code)
	}
	waitFor(t, 10*time.Second, "delivered", func() bool {
		return f.count(`SELECT count(*) FROM inbox WHERE state = 'delivered'`) == 1
	})
	id := f.inboxID("r-1")
	f.twitch.mu.Lock()
	f.twitch.down = true // the accept stays wanted (in progress) for the rest of the test
	f.twitch.mu.Unlock()
	// Another tab: delete the queued paid bid with "Remove without refund".
	payload, _ := json.Marshal(auction.DeletePendingBid{BidID: id, PaidBids: auction.PaidAccept})
	if _, err := eng.Submit(f.ctx, f.streamer, auctionID, dto.CommandRequest{ClientCmdID: "tab-2", Type: auction.CmdQueueDelete, Payload: payload}); err != nil {
		t.Fatal(err)
	}
	var res dto.RedemptionActionResult
	if code := f.do("POST", "/api/v1/redemptions/actions", f.svc.Handlers().Actions, dto.RedemptionAction{Action: "refund", IDs: []string{id}}, &res); code != 200 {
		t.Fatalf("refund: %d", code)
	}
	if res.Refunded != 0 || len(res.Skipped) != 1 || res.Skipped[0].Reason != dto.SkipInProgress {
		t.Fatalf("result = %+v", res)
	}
	if _, _, status, wanted, _ := f.inbox(id); status != "unfulfilled" || wanted != "fulfilled" {
		t.Fatalf("after the refund attempt: %s %q, want the accept still wanted", status, wanted)
	}
}

// QA-1: a process killed while its inbox.deliver jobs were running leaves them "running"
// (they keep their uniqueness slot until River rescues them much later). inbox.recover
// delivers those rows itself, each exactly once.
func TestLiveRecoverDeliversRowsOfAKilledWorker(t *testing.T) {
	f := newFixture(t)
	eng := liveSetup(t, f, "inst-1")
	auctionID := createAuction(t, f, eng)
	for i := range 3 {
		if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption(fmt.Sprintf("k-%d", i), "V", "", 100, ourReward)), req{}); rec.Code != 204 {
			t.Fatal(rec.Code)
		}
	}
	// The dead process had fetched the jobs; the rows were stored over 30 s ago.
	f.exec(`UPDATE river_job SET state = 'running', attempt = 1, attempted_at = now() - interval '40 seconds',
		attempted_by = ARRAY['killed-worker'] WHERE kind = 'inbox.deliver'`)
	f.exec(`UPDATE inbox SET created_at = now() - interval '40 seconds'`)
	start := time.Now()
	f.runWorker() // inbox.recover runs on start
	waitFor(t, 15*time.Second, "rows of the killed worker delivered", func() bool {
		return f.count(`SELECT count(*) FROM inbox WHERE state = 'delivered'`) == 3
	})
	t.Logf("recovered in %v", time.Since(start))
	if n := f.count(`SELECT count(*) FROM auction_events WHERE auction_id = $1 AND type = 'BidQueued'`, auctionID); n != 3 {
		t.Fatalf("%d BidQueued events, want 3", n)
	}
	// A second run changes nothing.
	if err := f.svc.recoverPending(f.ctx); err != nil {
		t.Fatal(err)
	}
	if st, _ := eng.State(f.ctx, f.streamer, auctionID); len(st.Pending) != 3 {
		t.Fatalf("pending = %d", len(st.Pending))
	}
}

// QA (Medium): a steady trickle of redemptions, each sent after the previous one arrived,
// must not wait for River's poll. With River's default fetch timing about 40 % took ~1 s
// (an insert inside the notify cooldown after the woken fetch ran waited for the 1 s poll).
func TestLiveSequentialDeliveriesDoNotWaitForThePoll(t *testing.T) {
	f := newFixture(t)
	eng := liveSetup(t, f, "inst-1")
	c := f.runWorker()
	f.svc.SetJobs(c) // as in the app: one client inserts and works
	auctionID := createAuction(t, f, eng)
	sub := &frames{seen: map[string]time.Time{}, adds: map[string]int{}}
	cancel, err := eng.Subscribe(f.ctx, realtime.Principal{UserID: f.streamer}, auctionID, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	var lat []time.Duration
	for i := range 60 {
		ext := fmt.Sprintf("s-%03d", i)
		start := time.Now()
		if rec := f.send(body(t, eventsub.TypeRedemptionAdd, redemption(ext, "V", "", 100, ourReward)), req{}); rec.Code != 204 {
			t.Fatal(rec.Code)
		}
		id := f.inboxID(ext)
		waitFor(t, 5*time.Second, "delivered", func() bool { _, ok := sub.at(id); return ok })
		seen, _ := sub.at(id)
		lat = append(lat, seen.Sub(start))
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	t.Logf("sequential: p50 %v, p90 %v, max %v", lat[30], lat[54], lat[59])
	if lat[54] > 600*time.Millisecond {
		t.Fatalf("p90 %v: deliveries wait for the fetch poll", lat[54])
	}
}
