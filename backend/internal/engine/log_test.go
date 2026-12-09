package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// logAuction builds an auction with events by the streamer and a moderator, a queued bid, a
// deleted lot and the undo of that deletion. The moderator is a Helper without View amounts.
func logAuction(t *testing.T) (h *harness, e *Engine, id, mod string, lotA string, deleteSeq, undoSeq int64) {
	t.Helper()
	h = newHarness(t)
	fg := &fakeGrants{}
	e = h.engine("inst-1", func(o *Options) { o.Grants = fg })
	id = h.create(e, "Log", "games")
	mod = h.newStreamer("")
	fg.set(h.user, mod, auction.Presets[auction.PresetHelper]&^auction.PermViewAmounts)
	ctx := context.Background()

	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "A", Amount: 100}))
	lotA = lotByName(h.state(e, id), "A").ID
	if _, err := e.Submit(ctx, mod, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "B"})); err != nil {
		t.Fatalf("moderator lot.add: %v", err)
	}
	h.submit(e, id, cmdReq(auction.CmdQueueAdd, auction.AddPendingBid{Nickname: "viewer_one", Amount: 70}))
	deleteSeq = h.submit(e, id, cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: lotA})).FirstSeq
	undoSeq = h.submit(e, id, cmdReq(auction.CmdUndo, auction.Undo{Seqs: []int64{deleteSeq}})).Seq
	return h, e, id, mod, lotA, deleteSeq, undoSeq
}

func entryBySeq(t *testing.T, log dto.EventLog, seq int64) dto.LogEntry {
	t.Helper()
	for _, it := range log.Items {
		if it.Seq == seq {
			return it
		}
	}
	t.Fatalf("no entry %d in %+v", seq, log.Items)
	return dto.LogEntry{}
}

func TestLogNewestFirstWithNamesFlagsAndGroups(t *testing.T) {
	h, e, id, mod, lotA, deleteSeq, undoSeq := logAuction(t)
	log, err := e.Log(context.Background(), h.user, id, LogQuery{})
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if len(log.Items) == 0 || log.Items[0].Seq != undoSeq || log.Items[len(log.Items)-1].Seq != 1 {
		t.Fatalf("items %d, first %d, last %d", len(log.Items), log.Items[0].Seq, log.Items[len(log.Items)-1].Seq)
	}
	if log.NextBefore != 0 {
		t.Errorf("one page only, nextBefore %d", log.NextBefore)
	}
	for i := 1; i < len(log.Items); i++ {
		if log.Items[i].Seq >= log.Items[i-1].Seq {
			t.Fatalf("not newest first at %d", i)
		}
	}
	created := entryBySeq(t, log, 1)
	if created.Type != string(auction.EventAuctionCreated) || created.Category != "system" || created.CmdSeq != 1 {
		t.Errorf("created: %+v", created)
	}

	del := entryBySeq(t, log, deleteSeq)
	if del.UndoneBy != undoSeq || !del.Undoable || del.Category != "lots" {
		t.Errorf("deleted: undoneBy %d undoable %v category %s", del.UndoneBy, del.Undoable, del.Category)
	}
	// The undo wrote LotRestored and UndoApplied as one command: one cmd_seq, the first.
	undo := entryBySeq(t, log, undoSeq)
	restored := entryBySeq(t, log, undoSeq-1)
	if undo.CmdSeq != undoSeq-1 || restored.CmdSeq != undoSeq-1 || restored.Causation != deleteSeq || restored.Undoable {
		t.Errorf("undo entries: %+v / %+v", undo, restored)
	}

	if log.People[h.user] != "Cool_Streamer" || log.People[mod] != "Cool_Streamer" {
		t.Errorf("people: %v", log.People)
	}
	found := false
	for pid, name := range log.People {
		if name == "viewer_one" && pid != h.user && pid != mod {
			found = true
		}
	}
	if !found {
		t.Errorf("the queued bid's nickname is missing: %v", log.People)
	}
	if l := log.Lots[lotA]; l.Name != "A" || l.Number != 1 {
		t.Errorf("lots: %v", log.Lots)
	}

	var modEntries int
	for _, it := range log.Items {
		if it.Actor.ID == mod {
			modEntries++
			if it.Actor.Kind != string(auction.ActorModerator) {
				t.Errorf("moderator entry kind %s", it.Actor.Kind)
			}
		}
	}
	if modEntries != 1 {
		t.Errorf("moderator entries: %d", modEntries)
	}
	if raw := string(mustJSON(t, log)); !strings.Contains(raw, `"field":"amount"`) {
		t.Errorf("the streamer's log lost its amounts")
	}
}

func TestLogMaskedWithoutViewAmounts(t *testing.T) {
	_, e, id, mod, _, _, _ := logAuction(t)
	log, err := e.Log(context.Background(), mod, id, LogQuery{})
	if err != nil {
		t.Fatalf("moderator log: %v", err)
	}
	if raw := string(mustJSON(t, log)); strings.Contains(raw, `"field":"amount"`) {
		t.Errorf("the masked log has amounts: %s", raw)
	}
	if len(log.Items) == 0 {
		t.Fatal("no items")
	}
}

func TestLogFiltersAndPages(t *testing.T) {
	h, e, id, mod, _, _, undoSeq := logAuction(t)
	ctx := context.Background()

	log, err := e.Log(ctx, h.user, id, LogQuery{Actor: "moderator:" + mod})
	if err != nil || len(log.Items) != 1 || log.Items[0].Actor.ID != mod {
		t.Fatalf("by moderator: %+v, %v", log.Items, err)
	}
	log, err = e.Log(ctx, h.user, id, LogQuery{Categories: []string{"queue"}})
	if err != nil || len(log.Items) != 1 || log.Items[0].Type != string(auction.EventBidQueued) {
		t.Fatalf("queue: %+v, %v", log.Items, err)
	}
	log, err = e.Log(ctx, h.user, id, LogQuery{Categories: []string{"undo", "system"}})
	if err != nil || len(log.Items) != 2 {
		t.Fatalf("undo+system: %+v, %v", log.Items, err)
	}
	log, err = e.Log(ctx, h.user, id, LogQuery{Categories: []string{"rollback"}})
	if err != nil || len(log.Items) != 0 {
		t.Fatalf("rollback: %+v, %v", log.Items, err)
	}
	log, err = e.Log(ctx, h.user, id, LogQuery{Actor: "integration"})
	if err != nil || len(log.Items) != 0 {
		t.Fatalf("integration: %+v, %v", log.Items, err)
	}

	// Pages of 2 walk the whole log once.
	var seen []int64
	before := int64(0)
	for range 20 {
		page, err := e.Log(ctx, h.user, id, LogQuery{Before: before, Limit: 2})
		if err != nil {
			t.Fatalf("page: %v", err)
		}
		for _, it := range page.Items {
			seen = append(seen, it.Seq)
		}
		if page.NextBefore == 0 {
			break
		}
		before = page.NextBefore
	}
	if int64(len(seen)) != undoSeq || seen[0] != undoSeq || seen[len(seen)-1] != 1 {
		t.Fatalf("paged seqs: %v", seen)
	}

	for _, q := range []LogQuery{
		{Categories: []string{"nope"}}, {Actor: "moderator:not-a-uuid"}, {Actor: "system:x"},
		{Actor: "someone"}, {Limit: 51}, {Before: -1},
	} {
		if _, err := e.Log(ctx, h.user, id, q); !errors.Is(err, ErrBadRequest) {
			t.Errorf("%+v: %v, want bad request", q, err)
		}
	}
}

func TestLogForbiddenForStrangers(t *testing.T) {
	h, e, id, _, _, _, _ := logAuction(t)
	stranger := h.newStreamer("")
	if _, err := e.Log(context.Background(), stranger, id, LogQuery{}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("stranger: %v", err)
	}
}

// A filtered log page (e.g. bids only) still resolves labels of deleted lots whose
// LotAdded/LotDeleted events are outside the page.
func TestLogResolvesDeletedLotLabelsWhenFiltered(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	id := h.create(e, "deleted lot labels", "games")
	h.submit(e, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Temp Lot", Amount: 50}))
	lotID := lotByName(h.state(e, id), "Temp Lot").ID
	h.submit(e, id, cmdReq(auction.CmdLotDelete, auction.DeleteLot{LotID: lotID}))

	log, err := e.Log(context.Background(), h.user, id, LogQuery{Categories: []string{"bids"}})
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	if len(log.Items) != 1 || log.Items[0].Type != string(auction.EventBidPlaced) {
		t.Fatalf("items = %+v, want 1 BidPlaced", log.Items)
	}
	got, ok := log.Lots[lotID]
	if !ok || got.Name != "Temp Lot" || got.Number != 1 {
		t.Fatalf("deleted lot label = %+v (ok=%v), want #1 Temp Lot", got, ok)
	}
}

// Events written before cmd_seq group by submitter and clientCmdId on the page.
func TestLogLegacyCmdSeq(t *testing.T) {
	rows := []logRow{
		{event: auction.Event{Seq: 9}, userID: "u", clientCmdID: "c2"},
		{event: auction.Event{Seq: 8}, userID: "u", clientCmdID: "c2"},
		{event: auction.Event{Seq: 7}, userID: "u", clientCmdID: "c1"},
		{event: auction.Event{Seq: 6}},
		{event: auction.Event{Seq: 5}, cmdSeq: 4},
	}
	want := []int64{8, 8, 7, 6, 4}
	for i, w := range want {
		if got := legacyCmdSeq(rows, i); got != w {
			t.Errorf("row %d: %d, want %d", i, got, w)
		}
	}
}
