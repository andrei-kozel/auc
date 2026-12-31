package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/coder/websocket"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// helloWS opens a socket and reads its hello.
func (e *e2e) helloWS(t *testing.T) *websocket.Conn {
	t.Helper()
	ws, err := e.dialWS()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.CloseNow() })
	if m := readWS(t, ws); m.Type != realtime.MsgHello {
		t.Fatalf("first frame %+v", m)
	}
	return ws
}

// readUntil reads frames until one satisfies ok.
func readUntil(t *testing.T, ws *websocket.Conn, what string, ok func(realtime.ServerMessage) bool) realtime.ServerMessage {
	t.Helper()
	for range 20 {
		if m := readWS(t, ws); ok(m) {
			return m
		}
	}
	t.Fatalf("no %s frame", what)
	return realtime.ServerMessage{}
}

// silent asserts that nothing arrives on ws for a moment.
func silent(t *testing.T, ws *websocket.Conn, what string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if _, data, err := ws.Read(ctx); err == nil {
		t.Fatalf("%s received a frame: %s", what, data)
	}
}

func (e *e2e) streamer(t *testing.T, handle string) {
	t.Helper()
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: handle}, true), http.StatusCreated)
}

// TestEndToEndAuctionWheelSpin: an HTTP wheel.spin reaches the socket as a spin op, the
// client copy equals GET, and the refusals carry their codes.
func TestEndToEndAuctionWheelSpin(t *testing.T) {
	e := startApp(t)
	e.streamer(t, "wheel_streamer")
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Spin night", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	id := decode[dto.AuctionSummary](t, resp).ID
	n := 0
	cmd := func(typ string, payload any) *http.Response {
		n++
		return e.do("POST", "/api/v1/auctions/"+id+"/commands", command(typ, n, payload), true)
	}
	for _, l := range []auction.AddLot{{Name: "Silksong", Amount: 100}, {Name: "Hades II", Amount: 200}, {Name: "Celeste", Amount: 700}} {
		wantStatus(t, cmd(auction.CmdLotAdd, l), http.StatusOK)
	}

	ws := e.helloWS(t)
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: id})
	var client dto.AuctionState
	fold(t, &client, readWS(t, ws))
	if client.Spin != nil {
		t.Fatalf("snapshot before any spin has spin %+v", client.Spin)
	}

	resp = cmd(auction.CmdWheelSpin, auction.WheelSpin{})
	wantStatus(t, resp, http.StatusOK)
	res := decode[dto.CommandResult](t, resp)
	for client.Seq < res.Seq {
		fold(t, &client, readWS(t, ws))
	}
	if client.Spin == nil || client.Spin.Seq != res.Seq || client.Spin.Total != 1000 {
		t.Fatalf("spin from the socket = %+v", client.Spin)
	}
	server := decode[dto.AuctionState](t, e.do("GET", "/api/v1/auctions/"+id, nil, false))
	g, _ := json.Marshal(client)
	w, _ := json.Marshal(server)
	if string(g) != string(w) {
		t.Fatalf("client state after the spin differs\n got: %s\nwant: %s", g, w)
	}

	// A second spin before the first stopped is refused; so is spinning with a running timer.
	resp = cmd(auction.CmdWheelSpin, auction.WheelSpin{})
	wantStatus(t, resp, http.StatusConflict)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeSpinInProgress {
		t.Fatalf("spin during a spin = %+v", body)
	}
	wantStatus(t, cmd(auction.CmdTimerStart, auction.StartTimer{}), http.StatusOK)
	resp = cmd(auction.CmdWheelSpin, auction.WheelSpin{})
	if body := decode[dto.ErrorBody](t, resp); resp.StatusCode != http.StatusConflict || body.Code != dto.CodeTimerRunning {
		t.Fatalf("spin with a running timer = %d %+v", resp.StatusCode, body)
	}
	// The burst (3) is spent: the next spin is 429 with Retry-After.
	resp = cmd(auction.CmdWheelSpin, auction.WheelSpin{})
	wantStatus(t, resp, http.StatusTooManyRequests)
	if ra, _ := strconv.Atoi(resp.Header.Get("Retry-After")); ra < 1 {
		t.Fatalf("Retry-After = %q", resp.Header.Get("Retry-After"))
	}
	if v := decode[dto.VerifyResult](t, e.do("GET", "/api/v1/auctions/"+id+"/verify", nil, false)); !v.OK {
		t.Fatalf("verify = %+v", v)
	}

	// Confirm (not rate limited, allowed before the spin stops): the auction ends with the
	// spin's winner, method wheel, and both chances in the history row.
	sp := client.Spin
	resp = cmd(auction.CmdWheelConfirm, auction.WheelConfirm{SpinSeq: sp.Seq})
	wantStatus(t, resp, http.StatusOK)
	readUntil(t, ws, "end", func(m realtime.ServerMessage) bool {
		if m.Type == realtime.MsgEvents {
			fold(t, &client, m)
		}
		return client.Auction.Status == "ended"
	})
	winner := client.Auction.Winner
	if winner == nil || winner.Method != "wheel" || winner.LotID != sp.Slots[sp.WinnerIndex].Key || winner.PoolTotal != 1000 || winner.SpinSeq != sp.Seq {
		t.Fatalf("winner = %+v, spin %+v", winner, sp)
	}
	list := decode[dto.AuctionList](t, e.do("GET", "/api/v1/auctions?status=ended", nil, false))
	if len(list.Items) != 1 || list.Items[0].Winner == nil || *list.Items[0].Winner != *winner {
		t.Fatalf("history = %+v, want winner %+v", list.Items, winner)
	}
}

// TestEndToEndOwnWheel: the own list over HTTP, its version conflict, the spin reaching
// every socket of the streamer, the spin rate limit, and another streamer locked out.
func TestEndToEndOwnWheel(t *testing.T) {
	alice := startApp(t)
	alice.streamer(t, "alice_wheel")
	tabA, tabB := alice.helloWS(t), alice.helloWS(t)

	if got := decode[dto.OwnWheel](t, alice.do("GET", "/api/v1/wheel", nil, false)); got.Version != 0 || got.Items == nil || got.Spin != nil {
		t.Fatalf("empty own wheel = %+v", got)
	}
	resp := alice.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Items: []auction.WheelItem{{Name: "Alice", Amount: 5}, {Name: "Bob", Amount: 1}, {Name: "Carol", Amount: 10}}}, true)
	wantStatus(t, resp, http.StatusOK)
	list := decode[dto.OwnWheel](t, resp)
	if list.Version != 1 || len(list.Items) != 3 || list.ExpiresAt == nil {
		t.Fatalf("put = %+v", list)
	}
	for _, ws := range []*websocket.Conn{tabA, tabB} {
		if m := readWS(t, ws); m.Type != realtime.MsgWheel || m.Version != 1 || m.Spin != nil {
			t.Fatalf("wheel frame after put = %+v", m)
		}
	}
	resp = alice.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Version: 0, Items: []auction.WheelItem{{Name: "x", Amount: 1}}}, true)
	wantStatus(t, resp, http.StatusConflict)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeConflict || body.Seq == nil || *body.Seq != 1 {
		t.Fatalf("stale put = %+v", body)
	}
	resp = alice.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Version: 1, Items: []auction.WheelItem{{Name: "zero", Amount: 0}}}, true)
	wantStatus(t, resp, http.StatusBadRequest)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeInvalid {
		t.Fatalf("invalid put = %+v", body)
	}
	wantStatus(t, alice.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Version: 1}, false), http.StatusForbidden) // no Origin: CSRF
	resp = alice.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Version: 1 << 31}, true)
	if body := decode[dto.ErrorBody](t, resp); resp.StatusCode != http.StatusBadRequest || body.Code != dto.CodeBadRequest {
		t.Fatalf("version 2^31 = %d %+v", resp.StatusCode, body)
	}

	resp = alice.do("POST", "/api/v1/wheel/spin", dto.OwnSpinRequest{Version: 1, ClientSpinID: "spin-1"}, true)
	wantStatus(t, resp, http.StatusOK)
	sp := decode[dto.OwnSpinResult](t, resp).Spin
	if sp.Total != 16 || !sp.Current || len(sp.Slots) != 3 {
		t.Fatalf("own spin = %+v", sp)
	}
	for _, ws := range []*websocket.Conn{tabA, tabB} {
		m := readWS(t, ws)
		if m.Type != realtime.MsgWheel || m.Version != 1 || m.Spin == nil || m.Spin.ID != sp.ID || m.Spin.StartAtMs != sp.StartAtMs {
			t.Fatalf("wheel frame after spin = %+v", m)
		}
	}
	// A tab that loads later gets the spin from GET (and joins it mid-spin).
	if got := decode[dto.OwnWheel](t, alice.do("GET", "/api/v1/wheel", nil, false)); got.Spin == nil || got.Spin.ID != sp.ID {
		t.Fatalf("get after spin = %+v", got)
	}
	// Retry with the same id: the same spin. A new id during the spin: spin_in_progress.
	resp = alice.do("POST", "/api/v1/wheel/spin", dto.OwnSpinRequest{Version: 1, ClientSpinID: "spin-1"}, true)
	if again := decode[dto.OwnSpinResult](t, resp).Spin; resp.StatusCode != http.StatusOK || again.ID != sp.ID {
		t.Fatalf("retry = %d %+v", resp.StatusCode, again)
	}
	for _, ws := range []*websocket.Conn{tabA, tabB} { // published again: clients skip a known id
		if m := readWS(t, ws); m.Type != realtime.MsgWheel || m.Spin == nil || m.Spin.ID != sp.ID {
			t.Fatalf("wheel frame after the retry = %+v", m)
		}
	}
	resp = alice.do("POST", "/api/v1/wheel/spin", dto.OwnSpinRequest{Version: 1, ClientSpinID: "spin-2"}, true)
	if body := decode[dto.ErrorBody](t, resp); resp.StatusCode != http.StatusConflict || body.Code != dto.CodeSpinInProgress {
		t.Fatalf("spin during a spin = %d %+v", resp.StatusCode, body)
	}
	resp = alice.do("POST", "/api/v1/wheel/spin", dto.OwnSpinRequest{Version: 1, ClientSpinID: "spin-3"}, true)
	wantStatus(t, resp, http.StatusTooManyRequests)
	if ra, _ := strconv.Atoi(resp.Header.Get("Retry-After")); ra < 1 {
		t.Fatalf("Retry-After = %q", resp.Header.Get("Retry-After"))
	}

	// Bob, another streamer: his own (empty) list, no access to Alice's, nothing on his socket.
	bob := alice.asNewBrowser()
	alice.oidc.SetUser("bob-subject", "Bob")
	bob.streamer(t, "bob_wheel")
	bobWS := bob.helloWS(t)
	if got := decode[dto.OwnWheel](t, bob.do("GET", "/api/v1/wheel", nil, false)); got.Version != 0 || len(got.Items) != 0 || got.Spin != nil {
		t.Fatalf("bob reads %+v", got)
	}
	resp = bob.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Version: 1, Items: []auction.WheelItem{{Name: "bob was here", Amount: 1}}}, true)
	if body := decode[dto.ErrorBody](t, resp); resp.StatusCode != http.StatusConflict || body.Seq == nil || *body.Seq != 0 {
		t.Fatalf("bob writes version 1 = %d %+v", resp.StatusCode, body)
	}
	resp = bob.do("POST", "/api/v1/wheel/spin", dto.OwnSpinRequest{Version: 1, ClientSpinID: "spin-1"}, true)
	if body := decode[dto.ErrorBody](t, resp); resp.StatusCode != http.StatusConflict || body.Code != dto.CodeConflict {
		t.Fatalf("bob spins version 1 with alice's spin id = %d %+v", resp.StatusCode, body)
	}
	wantStatus(t, bob.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Items: []auction.WheelItem{{Name: "bob's own", Amount: 2}}}, true), http.StatusOK)
	if m := readWS(t, bobWS); m.Type != realtime.MsgWheel || m.Version != 1 {
		t.Fatalf("bob's own wheel frame = %+v", m)
	}
	silent(t, tabA, "alice's socket after bob's put")
	got := decode[dto.OwnWheel](t, alice.do("GET", "/api/v1/wheel", nil, false))
	if got.Version != 1 || got.Items[0].Name != "Alice" || got.Spin == nil || got.Spin.ID != sp.ID {
		t.Fatalf("alice's list changed: %+v", got)
	}
}

// TestOwnWheelNeedsAHandle: lists belong to streamers.
func TestOwnWheelNeedsAHandle(t *testing.T) {
	e := startApp(t)
	e.login("/")
	resp := e.do("PUT", "/api/v1/wheel", dto.OwnWheelWrite{Items: []auction.WheelItem{{Name: "x", Amount: 1}}}, true)
	wantStatus(t, resp, http.StatusForbidden)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeHandleRequired {
		t.Fatalf("put without a handle = %+v", body)
	}
	wantStatus(t, e.do("GET", "/api/v1/wheel", nil, false), http.StatusOK)
	anon := e.asNewBrowser()
	wantStatus(t, anon.do("GET", "/api/v1/wheel", nil, false), http.StatusUnauthorized)
	wantStatus(t, anon.do("POST", "/api/v1/wheel/spin", dto.OwnSpinRequest{Version: 1, ClientSpinID: "x"}, true), http.StatusUnauthorized)
}
