package engine

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// rollbackAuction is a live auction with a Co-host moderator (Roll back and Undo others),
// whose login name is "Mod_Name".
func rollbackAuction(t *testing.T, mod ...func(*Options)) (h *harness, e *Engine, fg *fakeGrants, id, modID string) {
	t.Helper()
	h = newHarness(t)
	fg = &fakeGrants{}
	e = h.engine("inst-1", append([]func(*Options){func(o *Options) { o.Grants = fg }}, mod...)...)
	id = h.create(e, "Rollback", "games")
	modID = h.newStreamer("")
	if _, err := h.pool.Exec(context.Background(), `UPDATE user_logins SET display_name = 'Mod_Name' WHERE user_id = $1`, modID); err != nil {
		t.Fatal(err)
	}
	fg.set(h.user, modID, auction.Presets[auction.PresetCohost])
	return h, e, fg, id, modID
}

func (h *harness) submitAs(e *Engine, userID, id string, req dto.CommandRequest) dto.CommandResult {
	h.t.Helper()
	res, err := e.Submit(context.Background(), userID, id, req)
	if err != nil {
		h.t.Fatalf("submit %s as %s: %v", req.Type, userID, err)
	}
	return res
}

// board is the part of a state a rollback restores: lots and queue, as JSON.
func board(t *testing.T, st dto.AuctionState) string {
	t.Helper()
	b, err := json.Marshal(struct {
		Name    string
		Lots    []dto.Lot
		Pending []dto.Bid
	}{st.Auction.Name, st.Lots, st.Pending})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestRollbackPreviewThenConfirm(t *testing.T) {
	h, e, _, id, mod := rollbackAuction(t)
	ctx := context.Background()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A", Amount: 100}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B", Amount: 50}))
	n := h.submit(e, id, cmdReq(auction.CmdQueueAdd, auction.AddPendingBid{Nickname: "viewer", Amount: 70})).Seq
	st := h.state(e, id)
	a, b := lotByName(st, "A").ID, lotByName(st, "B").ID

	h.submit(e, id, cmdReq(auction.CmdLotRename, auction.RenameLot{LotID: a, Name: "A2"}))
	h.submitAs(e, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "C"}))
	h.submit(e, id, cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: b}))
	h.submitAs(e, mod, id, cmdReq(auction.CmdQueueAdd, auction.AddPendingBid{Nickname: "late", Amount: 5}))
	beforeRollback := h.state(e, id)

	asOf, err := e.StateAt(ctx, mod, id, n)
	if err != nil {
		t.Fatalf("state at %d: %v", n, err)
	}
	if asOf.Seq != n || lotByName(asOf, "B").ID != b || lotByName(asOf, "A").ID != a {
		t.Fatalf("state at %d: seq %d, lots %+v", n, asOf.Seq, asOf.Lots)
	}

	p, err := e.RollbackPreview(ctx, mod, id, n)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	want := dto.RollbackPreview{
		ToSeq: n, SeenSeq: beforeRollback.Seq, LotsRestored: 1, LotsRemoved: 1, LotsChanged: 1,
		ManualBidsRestored: 1, ManualBidsRemoved: 1, QueueChanged: true, People: []string{"Cool_Streamer", "Mod_Name"},
	}
	if !jsonEqual(t, p, want) {
		t.Fatalf("preview = %+v, want %+v", p, want)
	}

	res := h.submitAs(e, mod, id, cmdReq(auction.CmdRollback, auction.Rollback{ToSeq: n, SeenSeq: p.SeenSeq}))
	after := h.state(e, id)
	if board(t, after) != board(t, asOf) {
		t.Fatalf("after the rollback\n%s\nwant state at %d\n%s", board(t, after), n, board(t, asOf))
	}
	if !jsonEqual(t, after.Timer, beforeRollback.Timer) {
		t.Errorf("timer changed: %+v → %+v", beforeRollback.Timer, after.Timer)
	}
	// StateAt read the log; the preview and the confirm reused it (m4-design §6.4).
	if miss, hit := counterValue(t, e.m.rollbackCache.WithLabelValues("miss")), counterValue(t, e.m.rollbackCache.WithLabelValues("hit")); miss != 1 || hit != 2 {
		t.Errorf("cache miss %v hit %v, want 1 and 2", miss, hit)
	}
	if ok := counterValue(t, e.m.rollbacks.WithLabelValues("ok")); ok != 1 {
		t.Errorf("auc_rollbacks_total{ok} = %v", ok)
	}
	h.verify(e, id)

	// The log marks what the rollback reverted.
	log, err := e.Log(ctx, h.user, id, LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range log.Items {
		inRange := it.Seq > n && it.Seq < res.Seq
		if (it.RolledBackBy == res.Seq) != inRange {
			t.Errorf("entry %d %s: rolledBackBy %d", it.Seq, it.Type, it.RolledBackBy)
		}
		if it.Seq == res.Seq && (it.Category != string(auction.CategoryRollback) || !it.Undoable) {
			t.Errorf("rollback entry %+v", it)
		}
	}

	// Undo of the rollback gives the board back; the log no longer marks the range.
	undo := h.submit(e, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{res.Seq}}))
	if got := h.state(e, id); board(t, got) != board(t, beforeRollback) {
		t.Fatalf("after undo\n%s\nwant\n%s", board(t, got), board(t, beforeRollback))
	}
	h.verify(e, id)
	log, err = e.Log(ctx, h.user, id, LogQuery{})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range log.Items {
		if it.RolledBackBy != 0 {
			t.Errorf("entry %d still rolled back by %d", it.Seq, it.RolledBackBy)
		}
		if it.Seq == res.Seq && it.UndoneBy != undo.Seq {
			t.Errorf("rollback undone by %d, want %d", it.UndoneBy, undo.Seq)
		}
	}

	// A restart replays the rollback and its undo; roll back again, and once more after.
	h.submit(e, id, cmdReq(auction.CmdRollback, auction.Rollback{ToSeq: n, SeenSeq: h.state(e, id).Seq}))
	want2 := board(t, h.state(e, id))
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := e.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	e2 := h.engine("inst-2", func(o *Options) { o.Grants = e.opts.Grants })
	if got := board(t, h.state(e2, id)); got != want2 {
		t.Fatalf("after restart\n%s\nwant\n%s", got, want2)
	}
	h.verify(e2, id)
}

func jsonEqual(t *testing.T, a, b any) bool {
	t.Helper()
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	return string(ja) == string(jb)
}

func TestRollbackRefusedWhenSomeoneActedAfterThePreview(t *testing.T) {
	h, e, _, id, mod := rollbackAuction(t)
	ctx := context.Background()
	n := h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"})).Seq
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
	p, err := e.RollbackPreview(ctx, mod, id, n)
	if err != nil {
		t.Fatal(err)
	}
	acted := h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "C"})).Seq
	_, err = e.Submit(ctx, mod, id, cmdReq(auction.CmdRollback, auction.Rollback{ToSeq: n, SeenSeq: p.SeenSeq}))
	var de *auction.Error
	if ErrorCode(err) != dto.CodeConflict || !errors.As(err, &de) || de.Seq != acted {
		t.Fatalf("rollback after someone acted: %v, want conflict at %d", err, acted)
	}
	if counterValue(t, e.m.rollbacks.WithLabelValues(dto.CodeConflict)) != 1 {
		t.Error("the conflict is not counted")
	}
	// The client previews again and confirms.
	p, err = e.RollbackPreview(ctx, mod, id, n)
	if err != nil || p.LotsRemoved != 2 {
		t.Fatalf("second preview: %+v, %v", p, err)
	}
	h.submitAs(e, mod, id, cmdReq(auction.CmdRollback, auction.Rollback{ToSeq: n, SeenSeq: p.SeenSeq}))
	if st := h.state(e, id); len(st.Lots) != 1 || st.Lots[0].Name != "A" {
		t.Fatalf("lots %+v", st.Lots)
	}
	h.verify(e, id)
}

func TestRollbackPermissions(t *testing.T) {
	h, e, fg, id, mod := rollbackAuction(t)
	ctx := context.Background()
	n := h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"})).Seq
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
	stranger := h.newStreamer("")

	check := func(who string, preview, stateAt, command bool) {
		t.Helper()
		_, err := e.RollbackPreview(ctx, who, id, n)
		if (err == nil) != preview || (err != nil && ErrorCode(err) != dto.CodeForbidden) {
			t.Errorf("preview: %v, want allowed=%v", err, preview)
		}
		_, err = e.StateAt(ctx, who, id, n)
		if (err == nil) != stateAt || (err != nil && ErrorCode(err) != dto.CodeForbidden) {
			t.Errorf("state at: %v, want allowed=%v", err, stateAt)
		}
		_, err = e.Submit(ctx, who, id, cmdReq(auction.CmdRollback, auction.Rollback{ToSeq: n, SeenSeq: n}))
		if command && err != nil && ErrorCode(err) == dto.CodeForbidden || !command && ErrorCode(err) != dto.CodeForbidden {
			t.Errorf("rollback: %v, want allowed=%v", err, command)
		}
	}
	check(stranger, false, false, false)
	fg.set(h.user, mod, auction.Presets[auction.PresetModerator])
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	check(mod, false, false, false)
	fg.set(h.user, mod, (auction.Presets[auction.PresetModerator]|auction.PermRollback)&^auction.PermUndoOthers)
	e.GrantsChanged(h.user)
	grantsApplied(t, e, id, h.user)
	check(mod, false, true, false)
}

func TestRollbackPreviewErrors(t *testing.T) {
	h, e, _, id, _ := rollbackAuction(t)
	ctx := context.Background()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	seq := h.state(e, id).Seq
	if _, err := e.RollbackPreview(ctx, h.user, id, 0); !errors.Is(err, ErrBadRequest) {
		t.Errorf("toSeq 0: %v", err)
	}
	if _, err := e.RollbackPreview(ctx, h.user, id, seq); auction.CodeOf(err) != auction.CodeInvalid {
		t.Errorf("toSeq = seq: %v", err)
	}
	if _, err := e.StateAt(ctx, h.user, id, seq+1); !errors.Is(err, ErrBadRequest) {
		t.Errorf("atSeq after the end: %v", err)
	}
	h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	if _, err := e.RollbackPreview(ctx, h.user, id, 1); ErrorCode(err) != dto.CodeEnded {
		t.Errorf("ended: %v", err)
	}
	// The streamer still reads an ended auction as it was.
	if st, err := e.StateAt(ctx, h.user, id, seq); err != nil || len(st.Lots) != 1 {
		t.Errorf("state at on an ended auction: %+v, %v", st, err)
	}
}

func TestRollbackRateLimits(t *testing.T) {
	h, e, _, id, _ := rollbackAuction(t)
	ctx := context.Background()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
	for i := range readBurst + 1 {
		_, err := e.RollbackPreview(ctx, h.user, id, 1)
		if limited := errors.Is(err, ErrRateLimited); limited != (i == readBurst) {
			t.Fatalf("preview %d: %v", i, err)
		}
	}
	// Burst 2, then one per 10 s: the second rollback is a no-op but takes its token.
	var secondReq dto.CommandRequest
	var secondRes dto.CommandResult
	for i := range 3 {
		req := cmdReq(auction.CmdRollback, auction.Rollback{ToSeq: 1, SeenSeq: h.state(e, id).Seq})
		res, err := e.Submit(ctx, h.user, id, req)
		if limited := errors.Is(err, ErrRateLimited); limited != (i == 2) {
			t.Fatalf("rollback %d: %v", i, err)
		}
		if i == 1 {
			secondReq, secondRes = req, res
		}
		if secs, ok := RetryAfterSeconds(err); i == 2 && (!ok || secs < 5) {
			t.Fatalf("retry after %d", secs)
		}
	}
	// Retrying a committed rollback with its same ClientCmdID hits the idempotency cache even
	// while the rollback bucket is empty.
	if dup, err := e.Submit(ctx, h.user, id, secondReq); err != nil || dup != secondRes {
		t.Fatalf("idempotent retry while limited: %+v, %v; want %+v", dup, err, secondRes)
	}
}

func TestRollbackPreparationIsLimited(t *testing.T) {
	h, e, _, id, _ := rollbackAuction(t)
	ctx := context.Background()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A"}))
	for range prepareSlots {
		e.prep.slots <- struct{}{}
	}
	if _, err := e.RollbackPreview(ctx, h.user, id, 1); !errors.Is(err, ErrBusy) {
		t.Fatalf("every slot taken: %v", err)
	}
	for range prepareSlots {
		<-e.prep.slots
	}
	// Another preparation of the same auction is running: busy; of the same seq: waits for it.
	run := &preparation{key: prepKey{id, 2}, done: make(chan struct{})}
	e.prep.mu.Lock()
	e.prep.running[id] = run
	e.prep.mu.Unlock()
	if _, err := e.rollbackInput(ctx, id, 1, 0); !errors.Is(err, ErrBusy) {
		t.Fatalf("another seq running: %v", err)
	}
	go func() {
		e.prep.mu.Lock()
		delete(e.prep.running, id)
		e.prep.mu.Unlock()
		run.res = prepared{in: auction.RollbackInput{ToSeq: 2, UpToSeq: 2}}
		close(run.done)
	}()
	if got, err := e.rollbackInput(ctx, id, 2, 0); err != nil || got.in.ToSeq != 2 {
		t.Fatalf("same seq running: %+v, %v", got, err)
	}
	if _, err := e.RollbackPreview(ctx, h.user, id, 1); err != nil {
		t.Fatalf("free again: %v", err)
	}
}

// verifyRollback reports a RolledBack whose recorded result differs from deciding it again.
func TestVerifyFindsARollbackThatDoesNotReproduce(t *testing.T) {
	h, e, _, id, _ := rollbackAuction(t)
	ctx := context.Background()
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A", Amount: 10}))
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"}))
	rb := h.submit(e, id, cmdReq(auction.CmdRollback, auction.Rollback{ToSeq: 1, SeenSeq: h.state(e, id).Seq})).Seq
	h.verify(e, id)

	evs, err := e.st.events(ctx, id, 0, rb)
	if err != nil {
		t.Fatal(err)
	}
	var before auction.Auction
	for _, se := range evs[:len(evs)-1] {
		if err := before.ApplyInPlace(se.Event); err != nil {
			t.Fatal(err)
		}
	}
	after := before.Clone()
	if err := after.ApplyInPlace(evs[len(evs)-1].Event); err != nil {
		t.Fatal(err)
	}
	if p, err := e.verifyRollback(ctx, id, evs[len(evs)-1].Event, &before, &after); err != nil || p != "" {
		t.Fatalf("the real rollback: %q, %v", p, err)
	}
	after.Name = "tampered"
	if p, err := e.verifyRollback(ctx, id, evs[len(evs)-1].Event, &before, &after); err != nil || p == "" {
		t.Fatalf("a tampered result: %q, %v", p, err)
	}
}

func TestMergePeople(t *testing.T) {
	s := auction.Actor{Kind: auction.ActorStreamer, ID: "s"}
	m := auction.Actor{Kind: auction.ActorModerator, ID: "m", Permissions: auction.PermDelete}
	got := mergePeople([]auction.Actor{s}, []auction.Actor{{Kind: auction.ActorModerator, ID: "m"}, s, m})
	if !slices.Equal(got, []auction.Actor{s, {Kind: auction.ActorModerator, ID: "m"}}) {
		t.Fatalf("merge = %+v", got)
	}
}
