package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
)

// TestInviteEndToEnd: a streamer invites, a user without a handle previews and accepts, and
// the token never reaches the logs.
func TestInviteEndToEnd(t *testing.T) {
	alice := startApp(t)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "alice_streams"}, true), http.StatusCreated)
	resp := alice.do("POST", "/api/v1/moderators/invites", dto.InviteCreate{Preset: "moderator"}, true)
	wantStatus(t, resp, http.StatusCreated)
	created := decode[dto.InviteCreated](t, resp)
	_, token, ok := strings.Cut(created.URL, "#t=")
	if !ok || token == "" {
		t.Fatalf("invite url %q has no token", created.URL)
	}

	bob := alice.asNewBrowser()
	alice.oidc.SetUser("bob-subject", "Bob")
	bob.login("/")
	prev := bob.do("POST", "/api/v1/invites/preview", dto.InviteToken{Token: token}, true)
	wantStatus(t, prev, http.StatusOK)
	if p := decode[dto.InvitePreview](t, prev); p.StreamerHandle != "alice_streams" {
		t.Fatalf("preview = %+v", p)
	}
	wantStatus(t, bob.do("POST", "/api/v1/invites/accept", dto.InviteToken{Token: token}, true), http.StatusOK)

	list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
	if len(list.Items) != 1 || list.Items[0].Name != "Bob" || list.Items[0].Status != dto.ModeratorActive {
		t.Fatalf("moderators = %+v", list.Items)
	}
	wantStatus(t, bob.do("GET", "/api/v1/moderating", nil, false), http.StatusNotImplemented)
	// Positive control: the requests that carried the token were logged, so the check below
	// looks at real request logs rather than an empty buffer.
	logs := alice.logs.String()
	if !strings.Contains(logs, "/api/v1/invites/accept") || !strings.Contains(logs, "/api/v1/invites/preview") {
		t.Fatalf("the invite requests are not in the captured logs:\n%s", logs)
	}
	if strings.Contains(logs, token) {
		t.Fatal("the invite token is in the logs")
	}
}

// TestModeratorPermissionsEndToEnd: a Helper moderator adds lots but cannot delete them or read
// the state, and loses everything the moment the grant is removed; the streamer is unaffected.
func TestModeratorPermissionsEndToEnd(t *testing.T) {
	alice := startApp(t)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "alice_streams"}, true), http.StatusCreated)
	aliceID := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false)).User.ID
	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Friday games", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	path := "/api/v1/auctions/" + decode[dto.AuctionSummary](t, resp).ID
	cmds := path + "/commands"
	wantStatus(t, alice.do("POST", cmds, command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Silksong", Amount: 100}), true), http.StatusOK)
	st := decode[dto.AuctionState](t, alice.do("GET", path, nil, false))
	if len(st.Lots) != 1 {
		t.Fatalf("state = %+v", st)
	}
	lotID := st.Lots[0].ID

	resp = alice.do("POST", "/api/v1/moderators/invites", dto.InviteCreate{Preset: "helper"}, true)
	wantStatus(t, resp, http.StatusCreated)
	_, token, ok := strings.Cut(decode[dto.InviteCreated](t, resp).URL, "#t=")
	if !ok {
		t.Fatal("invite url has no token")
	}
	bob := alice.asNewBrowser()
	alice.oidc.SetUser("bob-subject", "Bob")
	bob.login("/")
	wantStatus(t, bob.do("POST", "/api/v1/invites/accept", dto.InviteToken{Token: token}, true), http.StatusOK)

	wantStatus(t, bob.do("POST", cmds, command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Hades"}), true), http.StatusOK)
	wantForbidden(t, bob.do("POST", cmds, command(auction.CmdLotDelete, 2, auction.DeleteLot{LotID: lotID}), true))
	// Until step 7 a moderator without view-amounts is refused reads.
	wantForbidden(t, bob.do("GET", path, nil, false))
	wantStatus(t, alice.do("POST", cmds, command(auction.CmdLotAdd, 2, auction.AddLot{Name: "Celeste", Amount: 10}), true), http.StatusOK)

	list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
	if len(list.Items) != 1 {
		t.Fatalf("moderators = %+v", list.Items)
	}
	if _, err := alice.app.moderators.Remove(context.Background(), aliceID, list.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	alice.app.engine.GrantsChanged(aliceID)
	wantForbidden(t, bob.do("POST", cmds, command(auction.CmdLotAdd, 3, auction.AddLot{Name: "Nope"}), true))
	wantStatus(t, alice.do("POST", cmds, command(auction.CmdLotAdd, 3, auction.AddLot{Name: "Still works", Amount: 1}), true), http.StatusOK)
}

// wantForbidden asserts a 403 whose body carries the code forbidden.
func wantForbidden(t *testing.T, resp *http.Response) {
	t.Helper()
	wantStatus(t, resp, http.StatusForbidden)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeForbidden {
		t.Fatalf("%s %s: body %+v, want code %q", resp.Request.Method, resp.Request.URL.Path, body, dto.CodeForbidden)
	}
}
