package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

func sendWS(t *testing.T, c *websocket.Conn, m realtime.ClientMessage) {
	t.Helper()
	data, _ := json.Marshal(m)
	if err := c.Write(context.Background(), websocket.MessageText, data); err != nil {
		t.Fatalf("ws write: %v", err)
	}
}

func command(typ string, n int, payload any) dto.CommandRequest {
	raw, _ := json.Marshal(payload)
	return dto.CommandRequest{ClientCmdID: fmt.Sprintf("e2e-%d", n), Type: typ, Payload: raw}
}

// fold applies a WS frame to the client copy (snapshot replaces; events apply their ops).
func fold(t *testing.T, st *dto.AuctionState, m realtime.ServerMessage) {
	t.Helper()
	switch m.Type {
	case realtime.MsgSnapshot:
		*st = *m.State
	case realtime.MsgEvents:
		for _, e := range m.Events {
			if e.Seq != st.Seq+1 {
				t.Fatalf("gap: event %d after %d", e.Seq, st.Seq)
			}
			for _, op := range e.Ops {
				switch op.Op {
				case dto.OpLotAdd:
					st.Lots = append(st.Lots[:*op.Index], append([]dto.Lot{*op.Lot}, st.Lots[*op.Index:]...)...)
				case dto.OpLotUpdate:
					for i := range st.Lots {
						if st.Lots[i].ID == op.Header.ID {
							st.Lots[i].LotHeader = *op.Header
						}
					}
				case dto.OpBidAdd:
					for i := range st.Lots {
						if st.Lots[i].ID == op.Where {
							b := st.Lots[i].Bids
							st.Lots[i].Bids = append(b[:*op.Index], append([]dto.Bid{*op.Bid}, b[*op.Index:]...)...)
						}
					}
				case dto.OpTimer:
					st.Timer = *op.Timer
				case dto.OpAuction:
					st.Auction = *op.Auction
				case dto.OpSpin:
					st.Spin = op.Spin
				case dto.OpSpinCurrent:
					sp := *st.Spin
					sp.Current = *op.Current
					st.Spin = &sp
				default:
					t.Fatalf("op %s not expected in this test", op.Op)
				}
			}
			st.Seq = e.Seq
		}
	default:
		t.Fatalf("unexpected frame %+v", m)
	}
}

func TestEndToEndAuctionCommandsReachTheSocket(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)

	// Nothing live yet.
	if cur := decode[dto.CurrentAuction](t, e.do("GET", "/api/v1/auctions/current", nil, false)); cur.Auction != nil {
		t.Fatalf("current before create = %+v", cur)
	}
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Friday games", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	sum := decode[dto.AuctionSummary](t, resp)
	if sum.Status != "live" || sum.Name != "Friday games" {
		t.Fatalf("created = %+v", sum)
	}
	resp = e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Second", Type: "games"}, true)
	wantStatus(t, resp, http.StatusConflict)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeLiveAuctionExists || body.AuctionID != sum.ID {
		t.Fatalf("second create = %+v", body)
	}
	if cur := decode[dto.CurrentAuction](t, e.do("GET", "/api/v1/auctions/current", nil, false)); cur.Auction == nil || cur.Auction.ID != sum.ID {
		t.Fatalf("current = %+v", cur)
	}

	// Subscribe: the first frame is a snapshot.
	ws, err := e.dialWS()
	if err != nil {
		t.Fatal(err)
	}
	if m := readWS(t, ws); m.Type != realtime.MsgHello {
		t.Fatalf("first frame %+v", m)
	}
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: sum.ID})
	var client dto.AuctionState
	fold(t, &client, readWS(t, ws))

	// HTTP command → one WS events frame per commit → the same state as GET.
	resp = e.do("POST", "/api/v1/auctions/"+sum.ID+"/commands", command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Silksong", Amount: 100}), true)
	wantStatus(t, resp, http.StatusOK)
	res := decode[dto.CommandResult](t, resp)
	if res.FirstSeq != 2 || res.Seq != 3 {
		t.Fatalf("lot.add result = %+v, want seqs 2..3", res)
	}
	for client.Seq < res.Seq {
		fold(t, &client, readWS(t, ws))
	}
	server := decode[dto.AuctionState](t, e.do("GET", "/api/v1/auctions/"+sum.ID, nil, false))
	g, _ := json.Marshal(client)
	w, _ := json.Marshal(server)
	if string(g) != string(w) {
		t.Fatalf("client state after the events frame differs\n got: %s\nwant: %s", g, w)
	}
	if len(server.Lots) != 1 || server.Lots[0].Total != 100 || server.Lots[0].Bids[0].Nickname != "Cool_Streamer" {
		t.Fatalf("state = %s", w)
	}

	// The same clientCmdId again returns the original result and changes nothing.
	resp = e.do("POST", "/api/v1/auctions/"+sum.ID+"/commands", command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Silksong", Amount: 100}), true)
	if again := decode[dto.CommandResult](t, resp); again != res {
		t.Fatalf("retry = %+v, want %+v", again, res)
	}

	// Error mapping (§4.9).
	for _, c := range []struct {
		req    dto.CommandRequest
		status int
		code   string
	}{
		{command("lot.explode", 2, map[string]any{}), 400, dto.CodeUnknownCommand},
		{command(auction.CmdLotRename, 3, auction.RenameLot{LotID: "00000000-0000-7000-8000-000000000000", Name: "x"}), 409, dto.CodeNotFound},
		{dto.CommandRequest{ClientCmdID: "e2e-4", Type: auction.CmdLotAdd, Payload: json.RawMessage(`{"name":"x"}`), ExpectSeq: 1}, 409, dto.CodeConflict},
		// A body over the 64 KiB group limit is read in full on this route (1 MiB); the
		// domain then rejects the name.
		{command(auction.CmdLotAdd, 5, auction.AddLot{Name: strings.Repeat("x", 100<<10)}), 400, dto.CodeInvalid},
	} {
		resp := e.do("POST", "/api/v1/auctions/"+sum.ID+"/commands", c.req, true)
		body := decode[dto.ErrorBody](t, resp)
		if resp.StatusCode != c.status || body.Code != c.code {
			t.Errorf("%s: %d %+v, want %d %s", c.req.Type, resp.StatusCode, body, c.status, c.code)
		}
		if c.code == dto.CodeConflict && (body.Seq == nil || *body.Seq != 3) {
			t.Errorf("conflict body lacks the current seq: %+v", body)
		}
	}
	wantStatus(t, e.do("POST", "/api/v1/auctions/"+sum.ID+"/commands", command(auction.CmdLotAdd, 6, auction.AddLot{Name: "x"}), false), http.StatusForbidden) // no Origin: CSRF
	wantStatus(t, e.do("GET", "/api/v1/auctions/00000000-0000-7000-8000-000000000000", nil, false), http.StatusNotFound)

	// Verify proves the totals; a second call within 10 s is rate-limited.
	v := decode[dto.VerifyResult](t, e.do("GET", "/api/v1/auctions/"+sum.ID+"/verify", nil, false))
	if !v.OK || v.Seq != 3 {
		t.Fatalf("verify = %+v", v)
	}
	resp = e.do("GET", "/api/v1/auctions/"+sum.ID+"/verify", nil, false)
	wantStatus(t, resp, http.StatusTooManyRequests)
	if ra := resp.Header.Get("Retry-After"); ra == "" || ra == "0" {
		t.Fatalf("verify 429 Retry-After = %q", ra)
	}

	// Settings: PUT bumps the version and tells the user's sockets to refetch.
	st := decode[dto.Settings](t, e.do("GET", "/api/v1/settings", nil, false))
	if st.Version != 0 || st.Timer.InitialMs != 600_000 {
		t.Fatalf("default settings = %+v", st)
	}
	st.Timer.InitialMs = 90_000
	resp = e.do("PUT", "/api/v1/settings", st, true)
	wantStatus(t, resp, http.StatusOK)
	if got := decode[dto.Settings](t, resp); got.Version != 1 {
		t.Fatalf("put settings = %+v", got)
	}
	if m := readWS(t, ws); m.Type != realtime.MsgSettings || m.Version != 1 {
		t.Fatalf("settings frame = %+v", m)
	}
	resp = e.do("PUT", "/api/v1/settings", st, true) // still version 0: stale
	wantStatus(t, resp, http.StatusConflict)
	if body := decode[dto.ErrorBody](t, resp); body.Seq == nil || *body.Seq != 1 {
		t.Fatalf("stale settings body = %+v", body)
	}
	// The actor applies the new initial time on reset.
	wantStatus(t, e.do("POST", "/api/v1/auctions/"+sum.ID+"/commands", command(auction.CmdTimerReset, 7, auction.ResetTimer{}), true), http.StatusOK)
	for client.Seq < 4 {
		fold(t, &client, readWS(t, ws))
	}
	if client.Timer.RemainingMs != 90_000 {
		t.Fatalf("timer after reset = %+v", client.Timer)
	}

	// Saves: from the auction, a duplicate name, overwrite (old content → safety), delete.
	resp = e.do("POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "Friday", FromAuctionID: sum.ID}, true)
	wantStatus(t, resp, http.StatusCreated)
	save := decode[dto.Save](t, resp)
	if save.Kind != dto.SaveKindNamed || save.AuctionType != "games" || len(save.Lots) != 1 || save.Lots[0].Amount != 100 {
		t.Fatalf("save = %+v", save)
	}
	resp = e.do("POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "friday", Lots: []auction.SavedLot{{Name: "a"}}}, true)
	wantStatus(t, resp, http.StatusConflict)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeSaveNameTaken {
		t.Fatalf("duplicate name = %+v", body)
	}
	wantStatus(t, e.do("POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "Both", Lots: []auction.SavedLot{{Name: "a"}}, FromAuctionID: sum.ID}, true), http.StatusBadRequest)
	resp = e.do("PUT", "/api/v1/saves/"+save.ID, dto.SaveWriteRequest{Name: "Friday", Lots: []auction.SavedLot{{Name: "Elden Ring", Amount: 500}}}, true)
	wantStatus(t, resp, http.StatusOK)
	wantStatus(t, e.do("DELETE", "/api/v1/saves/"+save.ID, nil, true), http.StatusNoContent)
	list := decode[dto.SaveList](t, e.do("GET", "/api/v1/saves", nil, false))
	if len(list.Items) != 1 || list.Items[0].Kind != dto.SaveKindSafety || list.Items[0].Total != 500 {
		t.Fatalf("saves after delete = %+v", list)
	}
	resp = e.do("DELETE", "/api/v1/saves/"+list.Items[0].ID, nil, true)
	wantStatus(t, resp, http.StatusForbidden)
	wantStatus(t, e.do("GET", "/api/v1/saves/00000000-0000-7000-8000-000000000000", nil, false), http.StatusNotFound)

	// Shutdown drains the auctions before the sockets and releases the lease.
	codes := make(chan websocket.StatusCode, 1)
	go func() { codes <- closeCode(t, ws) }()
	e.stop()
	if code := <-codes; code != realtime.CloseServiceRestart {
		t.Fatalf("close code = %d", code)
	}
	logs := e.logs.String()
	ia, iw := strings.Index(logs, `"step":"auctions"`), strings.Index(logs, `"step":"websockets"`)
	if ia < 0 || iw < 0 || ia > iw {
		t.Fatalf("drain order: auctions at %d, websockets at %d", ia, iw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, e.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var released bool
	var snapSeq int64
	if err := conn.QueryRow(ctx, `SELECT l.expires_at <= now(), (SELECT max(seq) FROM auction_snapshots s WHERE s.auction_id = l.auction_id)
		FROM auction_leases l WHERE auction_id = $1`, sum.ID).Scan(&released, &snapSeq); err != nil {
		t.Fatal(err)
	}
	if !released || snapSeq != 4 {
		t.Fatalf("after drain: lease released %v, snapshot at %d (want 4)", released, snapSeq)
	}
}
