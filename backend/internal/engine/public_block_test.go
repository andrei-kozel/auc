package engine

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// M5 PR 15: blocking (m5-design §7.5) and erasure in running actors (§8.2 step 3).

func (h *harness) running(e *Engine, id string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.actors[id] != nil
}

func TestBlockStopsAndRefuses(t *testing.T) {
	h := newHarness(t)
	e := h.engine("i1")
	id := h.create(e, "Blocked", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100}))
	seq := h.state(e, id).Seq
	ctx := context.Background()
	sub := newSink()
	cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()

	if _, err := h.pool.Exec(ctx, `UPDATE users SET blocked_at = now() WHERE id = $1`, h.user); err != nil {
		t.Fatal(err)
	}
	bctx, bcancel := context.WithTimeout(ctx, 5*time.Second)
	defer bcancel()
	if err := e.Block(bctx, h.user); err != nil {
		t.Fatal(err)
	}
	if h.running(e, id) {
		t.Fatal("the actor still runs after Block")
	}
	// Stopped like a drain: the snapshot is at the last seq and the lease is released.
	var snapSeq int64
	var released bool
	if err := h.pool.QueryRow(ctx, `SELECT (SELECT max(seq) FROM auction_snapshots WHERE auction_id = $1),
		(SELECT expires_at <= now() FROM auction_leases WHERE auction_id = $1)`, id).Scan(&snapSeq, &released); err != nil {
		t.Fatal(err)
	}
	if snapSeq != seq || !released {
		t.Fatalf("snapshot seq %d (want %d), lease released %v", snapSeq, seq, released)
	}
	// The subscriber is told to subscribe again, which is refused.
	sub.waitFor(t, "an error frame", func(f []realtime.ServerMessage) bool {
		return len(f) > 0 && f[len(f)-1].Type == realtime.MsgError
	})
	if _, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, newSink()); !errors.Is(err, realtime.ErrForbidden) {
		t.Fatalf("subscribe: %v", err)
	}

	// Reads, commands and deliveries: ErrBlocked, 403 blocked; no activation.
	if _, err := e.State(ctx, h.user, id); !errors.Is(err, ErrBlocked) {
		t.Fatalf("state: %v", err)
	}
	if _, err := e.Submit(ctx, h.user, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "x"})); !errors.Is(err, ErrBlocked) {
		t.Fatalf("submit: %v", err)
	} else if status, body := ErrorResponse(err); status != http.StatusForbidden || body.Code != dto.CodeBlocked {
		t.Fatalf("response %d %+v", status, body)
	}
	if _, err := e.Deliver(ctx, h.user, conn, h.inboxRow(100, "v", "")); !errors.Is(err, ErrBlocked) {
		t.Fatalf("deliver: %v", err)
	}
	if h.running(e, id) {
		t.Fatal("a refused request activated the actor")
	}

	// The admin area still reads the frozen auction (reports, access export), on any instance,
	// also past the last snapshot, without activating it.
	if _, err := h.pool.Exec(ctx, `DELETE FROM auction_snapshots WHERE auction_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	e2 := h.engine("i2")
	for _, x := range []*Engine{e, e2} {
		st, err := x.AdminState(ctx, h.user, id)
		if err != nil || st.Seq != seq || len(st.Lots) != 1 || st.Lots[0].Total != 100 || len(st.Lots[0].Bids) != 1 {
			t.Fatalf("admin state: %+v, %v", st, err)
		}
		if h.running(x, id) {
			t.Fatal("an admin read activated the actor")
		}
	}
	if _, err := e.AdminState(ctx, "0193b000-0000-7000-8000-0000000000ff", id); err == nil || errors.Is(err, ErrBlocked) {
		t.Fatalf("admin state as another streamer: %v", err)
	}

	// Another instance (or a restart) refuses from users.blocked_at alone.
	if _, err := e2.State(ctx, h.user, id); !errors.Is(err, ErrBlocked) {
		t.Fatalf("other instance: %v", err)
	}

	// Unblock on this instance while the row is still blocked: still refused.
	e.Unblock(h.user)
	if _, err := e.State(ctx, h.user, id); !errors.Is(err, ErrBlocked) {
		t.Fatalf("unblocked engine, blocked row: %v", err)
	}
	// The admin unblocks: the auction activates again, unchanged and still live.
	if _, err := h.pool.Exec(ctx, `UPDATE users SET blocked_at = NULL WHERE id = $1`, h.user); err != nil {
		t.Fatal(err)
	}
	st := h.state(e, id)
	if st.Seq != seq || st.Auction.Status != "live" || len(st.Lots) != 1 || st.Lots[0].Total != 100 {
		t.Fatalf("after unblock: %+v", st)
	}
	h.verify(e, id)
}

func TestBlockInMemoryWithoutRow(t *testing.T) {
	// Block refuses on this instance even before another reader sees users.blocked_at (the
	// cached path for running actors), and other streamers are untouched.
	h := newHarness(t)
	e := h.engine("i1")
	id := h.create(e, "A", "games")
	other := h.newStreamer("other_streamer")
	otherSum, err := e.Create(context.Background(), other, dto.CreateAuctionRequest{Name: "B", Type: "games"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Block(context.Background(), h.user); err != nil {
		t.Fatal(err)
	}
	if _, err := e.State(context.Background(), h.user, id); !errors.Is(err, ErrBlocked) {
		t.Fatalf("state: %v", err)
	}
	if _, err := e.State(context.Background(), other, otherSum.ID); err != nil {
		t.Fatalf("other streamer: %v", err)
	}
	e.Unblock(h.user)
	h.state(e, id)
}

func TestParticipantsErased(t *testing.T) {
	h := newHarness(t)
	e := h.engine("i1")
	id := h.create(e, "Erase", "games")
	in := h.inboxRow(500, "Secret_Name", "silksong pls")
	keep := h.inboxRow(300, "Kept_Name", "hades")
	h.deliver(e, in)
	h.deliver(e, keep)
	ctx := context.Background()
	st := h.state(e, id)
	if len(st.Pending) != 2 || st.Pending[0].Nickname != "Secret_Name" || st.Pending[0].Message != "silksong pls" {
		t.Fatalf("before: %+v", st.Pending)
	}
	sub := newSink()
	cancel, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	sub.waitFor(t, "the first snapshot", func(f []realtime.ServerMessage) bool { return len(f) == 1 })

	// The erasure transaction (privacy.erase, D), then the engine call.
	if _, err := h.pool.Exec(ctx, `UPDATE participants SET nickname = 'Anonymous', erased_at = now() WHERE id = $1`, in.ParticipantID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx, `DELETE FROM bid_texts WHERE participant_id = $1`, in.ParticipantID); err != nil {
		t.Fatal(err)
	}
	e.ParticipantsErased(ctx, h.user, []string{in.ParticipantID})

	frames := sub.waitFor(t, "a new snapshot", func(f []realtime.ServerMessage) bool { return len(f) == 2 })
	last := frames[1]
	if last.Type != realtime.MsgSnapshot || last.State == nil {
		t.Fatalf("frame %+v", last)
	}
	for _, got := range []dto.AuctionState{*last.State, h.state(e, id)} {
		p := got.Pending
		if p[0].Nickname != dto.Anonymous || p[0].Message != "" {
			t.Errorf("erased bid: %+v", p[0])
		}
		if p[1].Nickname != "Kept_Name" || p[1].Message != "hades" {
			t.Errorf("other bid: %+v", p[1])
		}
	}

	// Nothing changed: no frame. Another streamer's id list: nothing either.
	e.ParticipantsErased(ctx, h.user, []string{in.ParticipantID})
	e.ParticipantsErased(ctx, h.newStreamer("someone"), []string{keep.ParticipantID})
	time.Sleep(100 * time.Millisecond)
	if n := len(sub.all()); n != 2 {
		t.Fatalf("%d frames after no-op erasures", n)
	}

	// Reconnecting with afterSeq at or before the erasure seq must receive a sanitized snapshot
	// instead of replaying or retaining pre-erasure data.
	seqAfterErase := h.state(e, id).Seq
	subAtSeq := newSink()
	cancel2, err := e.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, seqAfterErase, subAtSeq)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel2()
	resumed := subAtSeq.waitFor(t, "snapshot after erasure resume", func(f []realtime.ServerMessage) bool { return len(f) == 1 })
	if resumed[0].Type != realtime.MsgSnapshot || resumed[0].State == nil || resumed[0].State.Pending[0].Nickname != dto.Anonymous {
		t.Fatalf("resume at erasure seq got %+v, want sanitized snapshot", resumed[0])
	}
	h.verify(e, id)
}

func TestCrossInstanceBlockAndErasure(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("i1")
	e2 := h.engine("i2")
	id := h.create(e1, "Cross", "games")
	in := h.inboxRow(500, "Cross_Secret", "hello cross")
	h.deliver(e1, in)
	ctx := context.Background()

	// Both engines listen on their own connections; a notification sent before is lost.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		var n int
		if err := h.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND query = $1`,
			"LISTEN "+engineNotifyChannel).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n >= 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of 2 engines listen", n)
		}
	}
	sub := newSink()
	cancel, err := e1.Subscribe(ctx, realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	sub.waitFor(t, "initial snapshot", func(f []realtime.ServerMessage) bool { return len(f) == 1 })

	// Erasure triggered on peer instance e2 reaches e1 (which owns the actor).
	if _, err := h.pool.Exec(ctx, `UPDATE participants SET nickname = 'Anonymous', erased_at = now() WHERE id = $1`, in.ParticipantID); err != nil {
		t.Fatal(err)
	}
	if _, err := h.pool.Exec(ctx, `DELETE FROM bid_texts WHERE participant_id = $1`, in.ParticipantID); err != nil {
		t.Fatal(err)
	}
	e2.ParticipantsErased(ctx, h.user, []string{in.ParticipantID})
	frames := sub.waitFor(t, "cross-instance erasure snapshot", func(f []realtime.ServerMessage) bool { return len(f) >= 2 })
	last := frames[len(frames)-1]
	if last.Type != realtime.MsgSnapshot || last.State == nil || last.State.Pending[0].Nickname != dto.Anonymous || last.State.Pending[0].Message != "" {
		t.Fatalf("cross-instance erasure frame = %+v", last)
	}

	// Block triggered on peer instance e2 refuses warm reads on e1 immediately and stops e1's actor.
	if _, err := h.pool.Exec(ctx, `UPDATE users SET blocked_at = now() WHERE id = $1`, h.user); err != nil {
		t.Fatal(err)
	}
	if err := e2.Block(ctx, h.user); err != nil {
		t.Fatal(err)
	}
	if _, err := e1.State(ctx, h.user, id); !errors.Is(err, ErrBlocked) {
		t.Fatalf("warm State on owning instance after remote block = %v, want ErrBlocked", err)
	}
}
