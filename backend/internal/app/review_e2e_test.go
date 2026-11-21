package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/realtime"
)

// doRaw sends body as is (application/json, allowed Origin).
func (e *e2e) doRaw(method, path, body string) *http.Response {
	e.t.Helper()
	req, _ := http.NewRequest(method, "http://"+publicHost+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://"+publicHost)
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	e.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

// M1 review M11: every write endpoint answers an over-limit body with 413, a malformed one
// with 400 (M0 M14).
func TestWriteEndpointsAnswerOversizedBodiesWith413(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "big_bodies"}, true), http.StatusCreated)
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Bodies", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	id := decode[dto.AuctionSummary](t, resp).ID

	huge := `{"name":"` + strings.Repeat("a", 2<<20) + `"}` // above the 1 MiB limit of the big routes
	for _, c := range []struct{ method, path string }{
		{"POST", "/api/v1/auctions"},
		{"POST", "/api/v1/auctions/" + id + "/commands"},
		{"POST", "/api/v1/saves"},
		{"PUT", "/api/v1/saves/" + id},
		{"PUT", "/api/v1/settings"},
		{"PUT", "/api/v1/wheel"},
		{"POST", "/api/v1/wheel/spin"},
	} {
		resp := e.doRaw(c.method, c.path, huge)
		wantStatus(t, resp, http.StatusRequestEntityTooLarge)
		if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeBadRequest {
			t.Errorf("%s %s: code %q", c.method, c.path, body.Code)
		}
		wantStatus(t, e.doRaw(c.method, c.path, `{"name":`), http.StatusBadRequest)
	}
}

// newTestApp builds (but does not serve) an app with the given roles on a fresh database.
func newTestApp(t *testing.T, roles string) *App {
	t.Helper()
	for k, v := range map[string]string{
		"ENV": "dev", "ROLES": roles, "HTTP_ADDR": "127.0.0.1:0", "METRICS_ADDR": "127.0.0.1:0",
		"DATABASE_URL": dbtest.NewURL(t), "PUBLIC_BASE_URL": "http://" + publicHost,
	} {
		t.Setenv(k, v)
	}
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(context.Background(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// M1 review L15: the worker starts before any listener serves, so a failed start never
// closes the pool under requests already in flight.
func TestServeStartsTheWorkerBeforeServing(t *testing.T) {
	a := newTestApp(t, "api")
	served := make(chan error, 1)
	a.startWorker = func(context.Context) error {
		c := &http.Client{Timeout: 300 * time.Millisecond}
		resp, err := c.Get("http://" + a.Addr("http") + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
		}
		served <- err
		return errors.New("boom")
	}
	if err := a.Serve(context.Background()); err == nil || !strings.Contains(err.Error(), "start worker: boom") {
		t.Fatalf("Serve = %v", err)
	}
	if err := <-served; err == nil {
		t.Fatal("a request was served before the worker had started")
	}
}

// M1 review M13: a drain whose context already expired still waits (briefly) for the
// cancelled workers before the pool closes.
func TestDrainWithExpiredContextStopsWorkers(t *testing.T) {
	a := newTestApp(t, "worker")
	if err := a.worker.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.Drain(ctx); err == nil {
		t.Fatal("drain with an expired context reported no error")
	}
	select {
	case <-a.worker.Stopped():
	default:
		t.Fatal("Drain returned before the worker had stopped")
	}
}

// M1 review H7 over HTTP: unsafe links and NUL are 400 invalid (not stored, not a 503), a
// table above the lot limit is the limit error lots.replace gives, and a lot above
// MaxBidAmount is a valid save.
func TestSavesValidateLikeLoad(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "saves_rules"}, true), http.StatusCreated)
	save := func(lots []auction.SavedLot) *http.Response {
		return e.do("POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "Rules", Lots: lots}, true)
	}
	for name, lots := range map[string][]auction.SavedLot{
		"javascript link": {{Name: "a", Links: []auction.Link{{Kind: "xss", URL: "javascript:alert(1)"}}}},
		"NUL in name":     {{Name: "a\x00b"}},
		"NUL in type":     {{Name: "a", Type: "\x00"}},
		"bidi in name":    {{Name: "‮ab"}},
	} {
		resp := save(lots)
		wantStatus(t, resp, http.StatusBadRequest)
		if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeInvalid {
			t.Errorf("%s: %+v", name, body)
		}
	}
	resp := e.do("POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "a\x00", Lots: []auction.SavedLot{{Name: "a"}}}, true)
	wantStatus(t, resp, http.StatusBadRequest)

	tooMany := make([]auction.SavedLot, config.DefaultMaxLotsPerAuction+1)
	for i := range tooMany {
		tooMany[i].Name = "lot"
	}
	resp = save(tooMany)
	wantStatus(t, resp, http.StatusConflict)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeLimit || body.Limit != dto.LimitLots {
		t.Errorf("too many lots: %+v", body)
	}

	resp = save([]auction.SavedLot{{Name: "Big", Amount: 3*auction.MaxBidAmount + 1}})
	wantStatus(t, resp, http.StatusCreated)
	if s := decode[dto.Save](t, resp); s.Total != 3*auction.MaxBidAmount+1 || s.Lots[0].Name != "Big" {
		t.Errorf("big save: %+v", s)
	}
}

// Missing test of the M1 review: ended auctions page by cursor, newest first, and stay
// the owner's alone (IDOR on ended auctions: HTTP and socket).
func TestEndedAuctionsPageAndStayPrivate(t *testing.T) {
	alice := startApp(t)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "alice_history"}, true), http.StatusCreated)
	var ids []string
	for i := range 3 {
		resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Ended " + string(rune('A'+i)), Type: "games"}, true)
		wantStatus(t, resp, http.StatusCreated)
		id := decode[dto.AuctionSummary](t, resp).ID
		wantStatus(t, alice.do("POST", "/api/v1/auctions/"+id+"/commands", command(auction.CmdAuctionEnd, 100+i, auction.EndAuction{}), true), http.StatusOK)
		ids = append(ids, id)
	}
	page1 := decode[dto.AuctionList](t, alice.do("GET", "/api/v1/auctions?status=ended&limit=2", nil, false))
	if len(page1.Items) != 2 || page1.Items[0].ID != ids[2] || page1.Items[1].ID != ids[1] || page1.NextCursor == "" {
		t.Fatalf("first page = %+v", page1)
	}
	page2 := decode[dto.AuctionList](t, alice.do("GET", "/api/v1/auctions?status=ended&limit=2&cursor="+page1.NextCursor, nil, false))
	if len(page2.Items) != 1 || page2.Items[0].ID != ids[0] || page2.NextCursor != "" {
		t.Fatalf("second page = %+v", page2)
	}
	wantStatus(t, alice.do("GET", "/api/v1/auctions?status=ended&cursor=not-a-cursor", nil, false), http.StatusBadRequest)

	bob := alice.asNewBrowser()
	alice.oidc.SetUser("bob-history", "Bob")
	bob.login("/")
	wantStatus(t, bob.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "bob_history"}, true), http.StatusCreated)
	wantStatus(t, bob.do("GET", "/api/v1/auctions/"+ids[0], nil, false), http.StatusForbidden)
	wantStatus(t, bob.do("POST", "/api/v1/saves", dto.SaveWriteRequest{Name: "x", FromAuctionID: ids[0]}, true), http.StatusForbidden)
	if list := decode[dto.AuctionList](t, bob.do("GET", "/api/v1/auctions?status=ended", nil, false)); len(list.Items) != 0 {
		t.Fatalf("bob lists alice's auctions: %+v", list)
	}
	// Alice's cursor shows Bob nothing either: it only positions within his own list.
	if list := decode[dto.AuctionList](t, bob.do("GET", "/api/v1/auctions?status=ended&cursor="+page1.NextCursor, nil, false)); len(list.Items) != 0 {
		t.Fatalf("bob pages alice's auctions: %+v", list)
	}
	ws, err := bob.dialWS()
	if err != nil {
		t.Fatal(err)
	}
	if m := readWS(t, ws); m.Type != realtime.MsgHello {
		t.Fatalf("first frame %+v", m)
	}
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: ids[0]})
	if m := readWS(t, ws); m.Type != realtime.MsgError || m.Code != realtime.ErrCodeForbidden {
		t.Fatalf("bob's subscribe to an ended auction = %+v, want forbidden", m)
	}
}
