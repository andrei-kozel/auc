package engine

import (
	"context"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/realtime"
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
