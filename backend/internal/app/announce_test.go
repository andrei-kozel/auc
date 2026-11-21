package app

import (
	"net/http"
	"testing"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// TestOtherTabsLearnAboutNewAndEndedAuctions (QA BUG-07): every socket of the streamer gets
// an `auction` message when an auction is created and when it ends; others get nothing.
func TestOtherTabsLearnAboutNewAndEndedAuctions(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)
	open := func() func() realtime.ServerMessage {
		ws, err := e.dialWS()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ws.CloseNow() }) // runs before the app stops: no close handshake to wait for
		if m := readWS(t, ws); m.Type != realtime.MsgHello {
			t.Fatalf("first frame %+v", m)
		}
		return func() realtime.ServerMessage { return readWS(t, ws) }
	}
	tabA, tabB := open(), open()

	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Friday", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	sum := decode[dto.AuctionSummary](t, resp)
	for name, tab := range map[string]func() realtime.ServerMessage{"A": tabA, "B": tabB} {
		if m := tab(); m.Type != realtime.MsgAuction || m.AuctionID != sum.ID || m.Status != "live" {
			t.Fatalf("tab %s after create: %+v", name, m)
		}
	}
	wantStatus(t, e.do("POST", "/api/v1/auctions/"+sum.ID+"/commands", command(auction.CmdAuctionEnd, 1, auction.EndAuction{}), true), http.StatusOK)
	for name, tab := range map[string]func() realtime.ServerMessage{"A": tabA, "B": tabB} {
		if m := tab(); m.Type != realtime.MsgAuction || m.AuctionID != sum.ID || m.Status != "ended" {
			t.Fatalf("tab %s after end: %+v", name, m)
		}
	}
}

// TestRateLimitedCommandHasRetryAfter: a 429 from the per-auction command limit tells the
// client when to try again.
func TestRateLimitedCommandHasRetryAfter(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Limits", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	id := decode[dto.AuctionSummary](t, resp).ID
	for i := range 20 { // the default burst of table-wide commands is 10
		resp = e.do("POST", "/api/v1/auctions/"+id+"/commands", command(auction.CmdLotsClear, 100+i, auction.ClearLots{}), true)
		if resp.StatusCode == http.StatusTooManyRequests {
			break
		}
	}
	wantStatus(t, resp, http.StatusTooManyRequests)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeRateLimited {
		t.Fatalf("code = %q", body.Code)
	}
	if ra := resp.Header.Get("Retry-After"); ra == "" || ra == "0" {
		t.Fatalf("Retry-After = %q", ra)
	}
}
