package app

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// asNewBrowser returns a client of the same app with an empty cookie jar.
func (e *e2e) asNewBrowser() *e2e {
	jar, _ := cookiejar.New(nil)
	c := *e.client
	c.Jar = jar
	other := *e
	other.client = &c
	return &other
}

// TestCrossUserAccessIsRefused: another logged-in streamer can neither read nor change a
// streamer's auctions and saves over HTTP (IDOR).
func TestCrossUserAccessIsRefused(t *testing.T) {
	alice := startApp(t)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "alice_streams"}, true), http.StatusCreated)
	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Alice's", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	auc := decode[dto.AuctionSummary](t, resp)
	wantStatus(t, alice.do("POST", "/api/v1/auctions/"+auc.ID+"/commands", command(auction.CmdLotAdd, 1, auction.AddLot{Name: "secret lot", Amount: 5}), true), http.StatusOK)
	resp = alice.do("POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "Alice save", FromAuctionID: auc.ID}, true)
	wantStatus(t, resp, http.StatusCreated)
	save := decode[dto.Save](t, resp)

	bob := alice.asNewBrowser()
	alice.oidc.SetUser("bob-subject", "Bob")
	bob.login("/")
	wantStatus(t, bob.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "bob_streams"}, true), http.StatusCreated)

	for _, c := range []struct {
		method, path string
		body         any
		status       int
	}{
		{"GET", "/api/v1/auctions/" + auc.ID, nil, http.StatusForbidden},
		{"GET", "/api/v1/auctions/" + auc.ID + "/verify", nil, http.StatusForbidden},
		{"POST", "/api/v1/auctions/" + auc.ID + "/commands", command(auction.CmdLotAdd, 2, auction.AddLot{Name: "bob was here"}), http.StatusForbidden},
		{"POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "stolen", FromAuctionID: auc.ID}, http.StatusForbidden},
		{"GET", "/api/v1/saves/" + save.ID, nil, http.StatusNotFound},
		{"PUT", "/api/v1/saves/" + save.ID, dto.SaveWriteRequest{Name: "x", Lots: []auction.SavedLot{{Name: "x"}}}, http.StatusNotFound},
		{"DELETE", "/api/v1/saves/" + save.ID, nil, http.StatusNotFound},
	} {
		resp := bob.do(c.method, c.path, c.body, true)
		if resp.StatusCode != c.status {
			t.Errorf("bob %s %s: %d, want %d", c.method, c.path, resp.StatusCode, c.status)
		}
	}
	if cur := decode[dto.CurrentAuction](t, bob.do("GET", "/api/v1/auctions/current", nil, false)); cur.Auction != nil {
		t.Errorf("bob sees a current auction: %+v", cur)
	}
	if list := decode[dto.SaveList](t, bob.do("GET", "/api/v1/saves", nil, false)); len(list.Items) != 0 {
		t.Errorf("bob sees saves: %+v", list)
	}
	// Over the socket: subscribing to Alice's auction is forbidden, and Alice's later
	// commands send Bob nothing.
	ws, err := bob.dialWS()
	if err != nil {
		t.Fatal(err)
	}
	if m := readWS(t, ws); m.Type != realtime.MsgHello {
		t.Fatalf("first frame %+v", m)
	}
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: auc.ID})
	if m := readWS(t, ws); m.Type != realtime.MsgError || m.Code != realtime.ErrCodeForbidden {
		t.Fatalf("bob's subscribe = %+v, want forbidden", m)
	}
	wantStatus(t, alice.do("POST", "/api/v1/auctions/"+auc.ID+"/commands", command(auction.CmdLotAdd, 3, auction.AddLot{Name: "second secret"}), true), http.StatusOK)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	if _, data, err := ws.Read(ctx); err == nil {
		t.Fatalf("bob received a frame after alice's command: %s", data)
	}

	// Alice's data is unchanged.
	st := decode[dto.AuctionState](t, alice.do("GET", "/api/v1/auctions/"+auc.ID, nil, false))
	if len(st.Lots) != 2 || st.Lots[0].Name != "secret lot" {
		t.Fatalf("alice's auction changed: %+v", st.Lots)
	}
	if s := decode[dto.Save](t, alice.do("GET", "/api/v1/saves/"+save.ID, nil, false)); s.Name != "Alice save" {
		t.Fatalf("alice's save changed: %+v", s)
	}
}
