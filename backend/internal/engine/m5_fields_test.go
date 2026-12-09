package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// TestBidStaff: a bid of the streamer's own participant (`user:<id>`, m5-design §2.2) says
// staff: true in the privileged view, in snapshots, in ops, after a reload from the database
// and once ended; a viewer's bid (typed or from the queue) never does, and the JSON omits
// the field when false.
func TestBidStaff(t *testing.T) {
	h := newHarness(t)
	e1 := h.engine("inst-1")
	id := h.create(e1, "Staff", "games")

	sub := newSink()
	cancel, err := e1.Subscribe(context.Background(), realtime.Principal{UserID: h.user}, id, 0, sub)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	sub.waitFor(t, "snapshot", func(f []realtime.ServerMessage) bool { return len(f) == 1 && f[0].Type == realtime.MsgSnapshot })

	h.submit(e1, id, cmdReq(auction.CmdLotAdd, auction.AddLot{Name: "Silksong", Amount: 100}))
	h.submit(e1, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "viewer_one", "amount": 300}))
	// A typed nickname that looks like a user key is still a typed name ("name:…").
	h.submit(e1, id, cmdReq(auction.CmdQueueAdd, map[string]any{"nickname": "user:" + h.user[:8], "amount": 50}))
	st := h.state(e1, id)
	if len(st.Pending) != 2 || st.Pending[0].Staff || st.Pending[1].Staff {
		t.Fatalf("pending = %+v", st.Pending)
	}
	silksong := lotByName(st, "Silksong")
	h.submit(e1, id, cmdReq(auction.CmdQueuePlace, auction.PlacePendingBid{BidID: h.pendingID(e1, id, "viewer_one"), LotID: silksong.ID}))
	h.submit(e1, id, cmdReq(auction.CmdLotAddCost, auction.AddCost{LotID: silksong.ID, Amount: 25}))

	check := func(when string, st dto.AuctionState) {
		t.Helper()
		lot := lotByName(st, "Silksong")
		var staff, viewers int
		for _, b := range lot.Bids {
			switch {
			case b.Nickname == "Cool_Streamer" && b.Staff:
				staff++
			case b.Nickname == "viewer_one" && !b.Staff:
				viewers++
			default:
				t.Fatalf("%s: bid %+v", when, b)
			}
		}
		if staff != 2 || viewers != 1 {
			t.Fatalf("%s: bids = %+v", when, lot.Bids)
		}
	}

	st = h.state(e1, id)
	check("live", st)
	// Ops carry it too: the client's state built from the snapshot and the events matches.
	frames := sub.waitFor(t, "events up to the last seq", func(f []realtime.ServerMessage) bool { return lastSeq(f) == st.Seq })
	check("ops", clientState(t, frames))
	raw, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), `"staff":true`); n != 2 || strings.Contains(string(raw), `"staff":false`) {
		t.Fatalf("staff in JSON %d times: %s", n, raw)
	}

	// A new engine loads the names (and staff) from participants.
	dctx, dcancel := context.WithTimeout(context.Background(), 5*time.Second)
	if err := e1.Drain(dctx); err != nil {
		t.Fatal(err)
	}
	dcancel()
	e2 := h.engine("inst-2")
	check("reloaded", h.state(e2, id))

	h.submit(e2, id, cmdReq(auction.CmdQueueDelete, auction.DeletePendingBid{BidID: h.pendingID(e2, id, "user:"+h.user[:8])}))
	h.submit(e2, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
	check("ended", h.state(e2, id))
}

// TestListCarriesHidden: GET /api/v1/auctions?status=ended items say hidden: true for an
// auction hidden from the public page (auctions.public_hidden, m5-design §3.2) and omit it
// otherwise.
func TestListCarriesHidden(t *testing.T) {
	h := newHarness(t)
	e := h.engine("inst-1")
	ctx := context.Background()
	var ids []string
	for _, name := range []string{"Shown", "Hidden"} {
		id := h.create(e, name, "games")
		h.submit(e, id, cmdReq(auction.CmdAuctionEnd, auction.EndAuction{}))
		ids = append(ids, id)
	}
	h.exec(`UPDATE auctions SET public_hidden = true WHERE id = $1`, ids[1])

	page, err := e.List(ctx, h.user, "", 10)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("list = %+v, %v", page, err)
	}
	if hidden, shown := page.Items[0], page.Items[1]; hidden.ID != ids[1] || !hidden.Hidden || shown.ID != ids[0] || shown.Hidden {
		t.Fatalf("items = %+v", page.Items)
	}
	raw, err := json.Marshal(page)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(raw), `"hidden":true`) != 1 || strings.Contains(string(raw), `"hidden":false`) {
		t.Fatalf("list JSON: %s", raw)
	}
}
