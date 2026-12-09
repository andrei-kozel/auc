package app

import (
	"context"
	"net/http"
	"testing"
	"time"

	"auc/backend/internal/auction"
	"auc/backend/internal/history"
	"auc/backend/internal/httpapi/dto"
)

// TestEndedAuctionIsProjected (m5-design §2.2): the end hook queues history.project, the
// worker projects the final snapshot and queues the page's purge tag.
func TestEndedAuctionIsProjected(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Projected", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	id := decode[dto.AuctionSummary](t, resp).ID
	wantStatus(t, e.do("POST", "/api/v1/auctions/"+id+"/commands",
		command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Silksong"}), true), http.StatusOK)
	wantStatus(t, e.do("POST", "/api/v1/auctions/"+id+"/commands", command(auction.CmdAuctionEnd, 2, auction.EndAuction{}), true), http.StatusOK)

	deadline := time.Now().Add(15 * time.Second)
	for {
		var version *int
		var lots int
		err := e.app.pool.QueryRow(context.Background(), `
			SELECT history_version, (SELECT count(*) FROM history_lots WHERE auction_id = $1) FROM auctions WHERE id = $1`, id).
			Scan(&version, &lots)
		if err != nil {
			t.Fatal(err)
		}
		if version != nil && *version == history.Version && lots == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("not projected: version %v, lots %d", version, lots)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// GET /api/v1/auctions/{id} says whether the auction is hidden from the public page.
func TestAuctionStateCarriesHidden(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Hide me", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	id := decode[dto.AuctionSummary](t, resp).ID

	resp = e.do("GET", "/api/v1/auctions/"+id, nil, false)
	wantStatus(t, resp, http.StatusOK)
	if decode[dto.AuctionState](t, resp).Hidden {
		t.Fatal("a new auction is hidden")
	}
	wantStatus(t, e.do("PUT", "/api/v1/auctions/"+id+"/visibility", dto.AuctionVisibility{Hidden: true}, true), http.StatusNoContent)
	resp = e.do("GET", "/api/v1/auctions/"+id, nil, false)
	wantStatus(t, resp, http.StatusOK)
	if !decode[dto.AuctionState](t, resp).Hidden {
		t.Fatal("hidden auction reported as visible")
	}
}
