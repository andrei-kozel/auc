package engine

import (
	"context"
	"errors"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
	"auc/backend/internal/settings"
)

// Tests for the M1 code review's engine findings (docs/reviews/m1-code-review.md).

// queueDeleted queues a bid by nick with msg, deletes it from the queue and returns the
// delete's seq: the bid is then only in the log (and the tail).
func (h *harness) queueDeleted(e *Engine, id, nick, msg string) int64 {
	h.t.Helper()
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": nick, "message": msg, "amount": 300}))
	st := h.state(e, id)
	bid := st.Pending[len(st.Pending)-1]
	return h.submit(e, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: bid.ID})).FirstSeq
}

// H3: a bid deleted before a restart comes back by undo with its nickname and message, on
// the state and in the events subscribers get.
func TestUndoAfterRestartKeepsNamesAndMessages(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Names", "games")
	del := h.queueDeleted(e1, id, "viewer_one", "keep me")

	dctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	e2 := h.engine("inst-2")
	sub := newSink()
	stop, err := e2.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	sub.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) == 1 })

	h.submit(e2, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{del}}))
	st := h.state(e2, id)
	if len(st.Pending) != 1 || st.Pending[0].Nickname != "viewer_one" || st.Pending[0].Message != "keep me" {
		t.Fatalf("restored bid after a restart = %+v", st.Pending)
	}
	frames := sub.waitFor(t, "the undo", func(f []realtime.ServerMessage) bool { return lastSeq(f) == st.Seq })
	assertSameState(t, clientState(t, frames), st)
	h.verify(e2, id)
}

// M10: the view forgets names and messages of bids that left both the state and the tail,
// and keeps those undo may still restore.
func TestPruneViewKeepsTailBids(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.TailSize = 3; o.TailMinKeep = 3 })
	id := h.create(e, "Prune", "games")
	h.queueDeleted(e, id, "gone_soon", "bye")

	a, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	names := func() int {
		n := -1
		if err := a.query(context.Background(), func(a *actor) { a.pruneView(); n = len(a.view.names) }); err != nil {
			t.Fatal(err)
		}
		return n
	}
	// The delete is in the tail: the viewer's name stays (plus nothing else is referenced).
	if n := names(); n != 1 {
		t.Fatalf("%d names while the delete is in the tail, want 1 (the viewer)", n)
	}
	for _, name := range []string{"a", "b", "c"} { // push the delete out of the 3-event tail
		h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: name}))
	}
	if n := names(); n != 0 {
		t.Fatalf("%d names after the delete left the tail, want 0", n)
	}
}

// M10: the per-streamer caches drop entries after cacheTTL.
func TestEngineCachesAreBounded(t *testing.T) {
	e := New(nil, testLogger(), nil, Options{})
	old := time.Now().Add(-cacheTTL - time.Second)
	e.selfParticipants.Store("s/u-old", selfParticipant{id: "p1", at: old})
	e.selfParticipants.Store("s/u-new", selfParticipant{id: "p2", at: time.Now()})
	e.rules["old"] = versionedRules{version: 1, at: old}
	e.rules["new"] = versionedRules{version: 1, at: time.Now()}
	e.sweepCaches(time.Now())
	if _, ok := e.selfParticipants.Load("s/u-old"); ok {
		t.Error("an old self participant was kept")
	}
	if _, ok := e.selfParticipants.Load("s/u-new"); !ok {
		t.Error("a fresh self participant was dropped")
	}
	if _, ok := e.rules["old"]; ok || len(e.rules) != 1 {
		t.Errorf("rules after the sweep: %v", e.rules)
	}
}

// tailBids finds bids at every depth of a payload.
func TestTailBids(t *testing.T) {
	bid := func(id string) auction.Bid { return auction.Bid{ID: id, ParticipantID: "p-" + id} }
	events := []auction.Event{
		{Payload: auction.LotDeleted{Lot: auction.Lot{ID: "l", Bids: []auction.Bid{bid("1"), bid("2")}}}},
		{Payload: auction.LotsReplaced{Removed: []auction.Lot{{Bids: []auction.Bid{bid("3")}}}}},
		{Payload: auction.LotRenamed{LotID: "l", From: "a", To: "b"}},
	}
	got := map[string]bool{}
	for _, b := range tailBids(events) {
		got[b.ID] = true
	}
	if len(got) != 3 || !got["1"] || !got["2"] || !got["3"] {
		t.Fatalf("bids found: %v", got)
	}
}

// H4.2: an idempotency hit is not stored again, so it neither extends its own TTL nor holds
// back the expiry of the entries behind it.
func TestIdemHitDoesNotExtendTheTTL(t *testing.T) {
	h := newHarness(t)
	clock := &testClock{}
	e := h.engine("inst-1", func(o *Options) { o.Now = clock.now })
	id := h.create(e, "Idem TTL", "games")
	first := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "first"})
	res := h.submit(e, id, first)
	clock.add(time.Minute)
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "second"}))
	clock.add(4 * time.Minute)
	if again := h.submit(e, id, first); again != res { // a hit at +5 min
		t.Fatalf("retry within the TTL = %+v, want %+v", again, res)
	}
	clock.add(6*time.Minute + time.Second) // +11 min: both entries are past the TTL
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "third"}))
	a, _, err := e.get(context.Background(), id, "")
	if err != nil {
		t.Fatal(err)
	}
	n := -1
	if err := a.query(context.Background(), func(a *actor) { n = len(a.idem.entries) }); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("%d idempotency entries after the TTL, want 1 (the hit kept older ones alive)", n)
	}
}

// H4.1 (by design, m1-design §4.4): an error is the answer to that clientCmdId for the TTL,
// a rate limit included; the client retries with a new id.
func TestIdemRemembersErrors(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.HeavyBurst, o.HeavyEvery = 1, time.Hour })
	id := h.create(e, "Idem errors", "games")
	h.submit(e, id, cmdReq(auction.CmdLotsClear, auction.ClearLots{}))
	limited := cmdReq(auction.CmdLotsClear, auction.ClearLots{})
	for range 2 {
		if _, err := e.Submit(context.Background(), h.user, id, limited); !errors.Is(err, ErrRateLimited) {
			t.Fatalf("clear past the budget: %v", err)
		}
	}
}

// H4.3: after a restart, retrying a command that also emitted system events (auto-extend)
// returns its whole result, not a part keyed under the system actor.
func TestRetryAfterRestartIncludesSystemEvents(t *testing.T) {
	h := newHarness(t)
	sett := settings.Defaults()
	sett.Timer.InitialMs = 10_000 // below the extension, so a new lot extends
	sett.Timer.ExtendOnNewLot = dto.ExtendRule{Enabled: true, Ms: 30_000}
	if _, err := settings.NewStore(h.pool).Put(context.Background(), h.user, sett); err != nil {
		t.Fatal(err)
	}
	e1 := h.engine("inst-1")
	id := h.create(e1, "Extend", "games")
	h.submit(e1, id, cmdReq(auction.CmdTimerStart, auction.StartTimer{}))
	req := cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "extends"})
	first := h.submit(e1, id, req)
	if first.Seq == first.FirstSeq {
		t.Fatalf("lot.add did not auto-extend: %+v", first)
	}
	var systemActor int
	if err := h.pool.QueryRow(context.Background(), `SELECT count(*) FROM auction_events
		WHERE auction_id = $1 AND seq = $2 AND actor_id IS NULL AND client_user_id = $3`, id, first.Seq, h.user).Scan(&systemActor); err != nil || systemActor != 1 {
		t.Fatalf("the auto-extend event is not stored with its submitter (%d, %v)", systemActor, err)
	}
	e2 := New(h.pool, testLogger(), nil, Options{InstanceID: "inst-1", CheckInvariants: true}) // crash restart
	if again := h.submit(e2, id, req); again != first {
		t.Fatalf("retry after restart = %+v, want %+v", again, first)
	}
	if n := len(h.state(e2, id).Lots); n != 1 {
		t.Fatalf("%d lots after the retry, want 1", n)
	}
}

// M5: a queue.add retried after it reached MaxBids returns its result, not limit (the
// precheck no longer runs before the idempotency map).
func TestQueueAddRetryAtMaxBids(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1", func(o *Options) { o.Entitlements.MaxBids = 2 })
	id := h.create(e, "Max bids", "games")
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "a", "message": "", "amount": 1}))
	last := cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "b", "message": "", "amount": 1})
	res := h.submit(e, id, last)
	if again := h.submit(e, id, last); again != res {
		t.Fatalf("retry at MaxBids = %+v, want %+v", again, res)
	}
	if _, err := e.Submit(context.Background(), h.user, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "c", "message": "", "amount": 1})); auction.CodeOf(err) != auction.CodeLimit {
		t.Fatalf("a new queue.add past MaxBids: %v", err)
	}
}
