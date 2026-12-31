package app

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/moderators"
	"auc/backend/internal/realtime"
	"auc/backend/internal/twitch/twitchtest"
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
	wantStatus(t, bob.do("GET", "/api/v1/moderating", nil, false), http.StatusOK)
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

	// Helper without View amounts (every preset has it, PD-25).
	resp = alice.do("POST", "/api/v1/moderators/invites", dto.InviteCreate{Preset: "custom", Permissions: []string{"placeBids", "editLots", "groupLots"}}, true)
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
	// A moderator without View amounts reads the auction with every bid amount masked; lot
	// totals stay (m4-design §6.3).
	resp = bob.do("GET", path, nil, false)
	wantStatus(t, resp, http.StatusOK)
	masked := decode[dto.AuctionState](t, resp)
	if len(masked.Lots) != 2 || masked.Lots[0].Total != 100 || len(masked.Lots[0].Bids) != 1 {
		t.Fatalf("helper state = %+v", masked)
	}
	if b := masked.Lots[0].Bids[0]; b.Amount != nil || b.OriginalAmount != nil || b.Currency != "" {
		t.Fatalf("helper sees a bid amount: %+v", b)
	}
	wantStatus(t, alice.do("POST", cmds, command(auction.CmdLotAdd, 2, auction.AddLot{Name: "Celeste", Amount: 10}), true), http.StatusOK)

	list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
	if len(list.Items) != 1 {
		t.Fatalf("moderators = %+v", list.Items)
	}
	wantStatus(t, alice.do("DELETE", "/api/v1/moderators/"+list.Items[0].ID, nil, true), http.StatusNoContent)
	wantForbidden(t, bob.do("POST", cmds, command(auction.CmdLotAdd, 3, auction.AddLot{Name: "Nope"}), true))
	wantStatus(t, alice.do("POST", cmds, command(auction.CmdLotAdd, 3, auction.AddLot{Name: "Still works", Amount: 1}), true), http.StatusOK)
}

// inviteModerator has the logged-in streamer alice invite with preset and a new user Bob
// accept; it returns Bob's client and his moderator row as alice lists it.
func inviteModerator(t *testing.T, alice *e2e, preset string) (*e2e, dto.Moderator) {
	t.Helper()
	resp := alice.do("POST", "/api/v1/moderators/invites", dto.InviteCreate{Preset: preset}, true)
	wantStatus(t, resp, http.StatusCreated)
	_, token, ok := strings.Cut(decode[dto.InviteCreated](t, resp).URL, "#t=")
	if !ok {
		t.Fatal("invite url has no token")
	}
	bob := alice.asNewBrowser()
	alice.oidc.SetUser("bob-subject", "Bob")
	bob.login("/")
	wantStatus(t, bob.do("POST", "/api/v1/invites/accept", dto.InviteToken{Token: token}, true), http.StatusOK)
	list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
	if len(list.Items) != 1 || list.Items[0].Status != dto.ModeratorActive {
		t.Fatalf("moderators = %+v", list.Items)
	}
	return bob, list.Items[0]
}

// TestTeamManagementEndToEnd: a cohost reads the auction over the socket; turned into a
// helper without View amounts he is told his new access and gets a masked snapshot; removed, he
// loses the subscription, is told he has none and moderates nobody.
func TestTeamManagementEndToEnd(t *testing.T) {
	alice := startApp(t)
	alice.streamer(t, "alice_streams")
	aliceID := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false)).User.ID
	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Team night", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	auctionID := decode[dto.AuctionSummary](t, resp).ID
	bob, grant := inviteModerator(t, alice, "cohost")

	ws := bob.helloWS(t)
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: auctionID})
	snap := readWS(t, ws)
	if snap.Type != realtime.MsgSnapshot || snap.State == nil || snap.State.Viewer.Role != dto.RoleModerator {
		t.Fatalf("snapshot = %+v", snap)
	}

	// To a helper without View amounts: the access message and the masked snapshot come from different goroutines
	// (the handler, the auction's actor), so either may arrive first.
	resp = alice.do("PUT", "/api/v1/moderators/"+grant.ID, dto.ModeratorUpdate{Version: grant.Version, Preset: "custom", Permissions: []string{"placeBids", "editLots", "groupLots"}}, true)
	wantStatus(t, resp, http.StatusOK)
	var access, resnap *realtime.ServerMessage
	for access == nil || resnap == nil {
		m := readUntil(t, ws, "access or snapshot", func(m realtime.ServerMessage) bool {
			return m.Type == realtime.MsgAccess || m.Type == realtime.MsgSnapshot || m.Type == realtime.MsgError
		})
		switch m.Type {
		case realtime.MsgAccess:
			access = &m
		case realtime.MsgSnapshot:
			resnap = &m
		default:
			t.Fatalf("unexpected %+v: losing View amounts keeps the subscription", m)
		}
	}
	if access.StreamerID != aliceID || access.Role != realtime.AccessRoleModerator || access.Preset != "custom" || len(access.Permissions) == 0 {
		t.Fatalf("access = %+v", access)
	}
	if resnap.AuctionID != auctionID || resnap.State == nil || slices.Contains(resnap.State.Viewer.Permissions, string(auction.PermissionNameViewAmounts)) {
		t.Fatalf("snapshot after losing View amounts = %+v", resnap)
	}

	wantStatus(t, alice.do("DELETE", "/api/v1/moderators/"+grant.ID, nil, true), http.StatusNoContent)
	// Again from two goroutines: the access message and the subscription's end, either first.
	var m, ended *realtime.ServerMessage
	for m == nil || ended == nil {
		got := readUntil(t, ws, "access or forbidden", func(m realtime.ServerMessage) bool {
			return m.Type == realtime.MsgAccess || m.Type == realtime.MsgError
		})
		if got.Type == realtime.MsgAccess {
			m = &got
		} else {
			ended = &got
		}
	}
	if ended.AuctionID != auctionID || ended.Code != realtime.ErrCodeForbidden {
		t.Fatalf("error = %+v, want forbidden for %s", ended, auctionID)
	}
	if m.StreamerID != aliceID || m.Role != realtime.AccessRoleNone || m.Preset != "" || len(m.Permissions) != 0 {
		t.Fatalf("access after removal = %+v", m)
	}
	resp = bob.do("GET", "/api/v1/moderating", nil, false)
	wantStatus(t, resp, http.StatusOK)
	if list := decode[dto.ModeratingList](t, resp); len(list.Items) != 0 {
		t.Fatalf("moderating = %+v", list.Items)
	}
}

// TestAuctionAndSettingsReachModerators: an active moderator's sockets get the streamer's
// auction and settings messages, with streamerId; so do the streamer's own.
func TestAuctionAndSettingsReachModerators(t *testing.T) {
	alice := startApp(t)
	alice.streamer(t, "alice_streams")
	aliceID := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false)).User.ID
	bob, _ := inviteModerator(t, alice, "moderator")
	aliceWS, bobWS := alice.helloWS(t), bob.helloWS(t)

	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Team night", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	auctionID := decode[dto.AuctionSummary](t, resp).ID
	for who, ws := range map[string]*websocket.Conn{"alice": aliceWS, "bob": bobWS} {
		m := readUntil(t, ws, "auction", func(m realtime.ServerMessage) bool { return m.Type == realtime.MsgAuction })
		if m.AuctionID != auctionID || m.Status != "live" || m.StreamerID != aliceID {
			t.Fatalf("%s: auction message = %+v", who, m)
		}
	}

	st := decode[dto.Settings](t, alice.do("GET", "/api/v1/settings", nil, false))
	st.Display.HideAmounts = !st.Display.HideAmounts
	wantStatus(t, alice.do("PUT", "/api/v1/settings", st, true), http.StatusOK)
	for who, ws := range map[string]*websocket.Conn{"alice": aliceWS, "bob": bobWS} {
		m := readUntil(t, ws, "settings", func(m realtime.ServerMessage) bool { return m.Type == realtime.MsgSettings })
		if m.Version != st.Version+1 || m.StreamerID != aliceID {
			t.Fatalf("%s: settings message = %+v", who, m)
		}
	}
}

// TestModeratorsListReachesTheStreamer: the streamer's socket (an open Settings page, which
// follows no auction) is told when a moderator accepts an invite or leaves (browser QA: the
// list stayed "No moderators yet" until a reload).
func TestModeratorsListReachesTheStreamer(t *testing.T) {
	alice := startApp(t)
	alice.streamer(t, "alice_streams")
	aliceID := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false)).User.ID
	aliceWS := alice.helloWS(t)
	wantModerators := func(what string) {
		t.Helper()
		m := readUntil(t, aliceWS, "moderators after "+what, func(m realtime.ServerMessage) bool { return m.Type == realtime.MsgModerators })
		if m.StreamerID != aliceID {
			t.Fatalf("%s: moderators message = %+v", what, m)
		}
	}

	bob, _ := inviteModerator(t, alice, "helper")
	wantModerators("create invite")
	wantModerators("accept")
	wantStatus(t, bob.do("DELETE", "/api/v1/moderating/"+aliceID, nil, true), http.StatusNoContent)
	wantModerators("leave")
}

// wantForbidden asserts a 403 whose body carries the code forbidden.
func wantForbidden(t *testing.T, resp *http.Response) {
	t.Helper()
	wantStatus(t, resp, http.StatusForbidden)
	if body := decode[dto.ErrorBody](t, resp); body.Code != dto.CodeForbidden {
		t.Fatalf("%s %s: body %+v, want code %q", resp.Request.Method, resp.Request.URL.Path, body, dto.CodeForbidden)
	}
}

// importPending stores a pending import of Twitch user twitchID for the streamer, as the
// import callback does (the e2e harness has no Twitch Get Moderators).
func importPending(t *testing.T, e *e2e, streamerID, twitchID, name string, limit int) {
	t.Helper()
	res, err := e.app.moderators.Import(context.Background(), streamerID,
		[]moderators.TwitchModerator{{UserID: twitchID, Login: strings.ToLower(name), Name: name}}, limit)
	if err != nil || res.Pending != 1 {
		t.Fatalf("import = %+v, %v", res, err)
	}
}

func (e *e2e) moderating(t *testing.T) []dto.Moderating {
	t.Helper()
	resp := e.do("GET", "/api/v1/moderating", nil, false)
	wantStatus(t, resp, http.StatusOK)
	return decode[dto.ModeratingList](t, resp).Items
}

// TestImportedModeratorActivatesOnLogin: a Twitch moderator alice imported before he used auc
// becomes her active Helper the first time he logs in with that Twitch account; at the
// moderator limit the row stays pending, the login still succeeds, and a later login after
// a slot frees up activates it and tells his open sockets.
func TestImportedModeratorActivatesOnLogin(t *testing.T) {
	t.Run("first login", func(t *testing.T) {
		alice := startApp(t)
		alice.streamer(t, "alice_streams")
		aliceID := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false)).User.ID
		importPending(t, alice, aliceID, "67890", "Twitch_Bob", 0)
		if list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false)); len(list.Items) != 1 ||
			list.Items[0].Status != dto.ModeratorPending {
			t.Fatalf("before login: moderators = %+v", list.Items)
		}

		bob := alice.asNewBrowser()
		alice.oidc.SetUser("67890", "Bob")
		if loc := bob.login("/"); loc != "/" {
			t.Fatalf("login → %q", loc)
		}
		bobID := decode[dto.Me](t, bob.do("GET", "/api/v1/me", nil, false)).User.ID
		if m := bob.moderating(t); len(m) != 1 || m[0].StreamerID != aliceID || m[0].Preset != "helper" || len(m[0].Permissions) == 0 {
			t.Fatalf("moderating = %+v", m)
		}
		list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
		if len(list.Items) != 1 || list.Items[0].Status != dto.ModeratorActive || list.Items[0].UserID != bobID ||
			list.Items[0].Name != "Bob" || list.Items[0].Source != "twitch" || list.Items[0].Blocked != "" {
			t.Fatalf("after login: moderators = %+v", list.Items)
		}
	})

	t.Run("at the limit", func(t *testing.T) {
		t.Setenv("MAX_MODERATORS", "1")
		alice := startApp(t)
		alice.streamer(t, "alice_streams")
		aliceID := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false)).User.ID
		_, carol := inviteModerator(t, alice, "cohost") // the one slot
		importPending(t, alice, aliceID, "67890", "Twitch_Bob", 1)

		bob := alice.asNewBrowser()
		alice.oidc.SetUser("67890", "Robert")
		if loc := bob.login("/"); loc != "/" {
			t.Fatalf("login at the limit → %q", loc)
		}
		if m := bob.moderating(t); len(m) != 0 {
			t.Fatalf("moderating at the limit = %+v", m)
		}
		list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
		if len(list.Items) != 2 || list.Items[1].Status != dto.ModeratorPending || list.Items[1].Blocked != dto.ModeratorBlockedLimit {
			t.Fatalf("at the limit: moderators = %+v", list.Items)
		}

		// A slot frees up; Bob's next login (another device) activates the row and his open
		// socket is told.
		ws := bob.helloWS(t)
		wantStatus(t, alice.do("DELETE", "/api/v1/moderators/"+carol.ID, nil, true), http.StatusNoContent)
		if loc := bob.asNewBrowser().login("/"); loc != "/" {
			t.Fatalf("second login → %q", loc)
		}
		m := readUntil(t, ws, "access", func(m realtime.ServerMessage) bool { return m.Type == realtime.MsgAccess })
		if m.StreamerID != aliceID || m.Role != realtime.AccessRoleModerator || m.Preset != "helper" || len(m.Permissions) == 0 {
			t.Fatalf("access = %+v", m)
		}
		if mods := bob.moderating(t); len(mods) != 1 || mods[0].StreamerID != aliceID {
			t.Fatalf("moderating after the second login = %+v", mods)
		}
	})
}

// TestTwitchImportEndToEnd: the import is wired to the Twitch client and to the channel-points
// connections. A streamer with a handle is sent to Twitch's consent for moderation:read (not
// import_error=twitch_unavailable), the callback imports and revokes; with a connection that
// holds a grant for the channel the import keeps its own (m3-design §5.2).
func TestTwitchImportEndToEnd(t *testing.T) {
	fake := twitchtest.New(t, twitchtest.Options{})
	fake.SetModerators(twitchtest.DefaultUserID, []twitchtest.User{{ID: "201", Login: "mod_a", DisplayName: "Mod_A"}})
	e := startAppWith(t, fake)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)

	importFlow := func() string {
		t.Helper()
		resp := e.do("GET", "/api/v1/moderators/twitch/import", nil, false)
		wantStatus(t, resp, http.StatusFound)
		authz, err := url.Parse(resp.Header.Get("Location"))
		if err != nil || authz.Scheme+"://"+authz.Host != fake.Issuer() || authz.Path != "/authorize" ||
			authz.Query().Get("scope") != "moderation:read" {
			t.Fatalf("start → %s", resp.Header.Get("Location"))
		}
		resp = e.do("GET", authz.String(), nil, false) // the fake's consent
		wantStatus(t, resp, http.StatusFound)
		resp = e.do("GET", resp.Header.Get("Location"), nil, false) // our callback
		wantStatus(t, resp, http.StatusSeeOther)
		return resp.Header.Get("Location")
	}

	if loc := importFlow(); loc != "/settings?imported=0&pending=1&skipped=0#moderators" {
		t.Fatalf("import → %s", loc)
	}
	revokes := fake.CountCalls(http.MethodPost, "/revoke")
	if revokes == 0 {
		t.Fatal("the import grant was not revoked")
	}

	// A channel-points connection holding a grant for the channel (what connect stores).
	conn, err := pgx.Connect(context.Background(), e.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	if _, err := conn.Exec(context.Background(), `
		INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config, access_token, refresh_token)
		SELECT $1, user_id, 'twitch', $2, 'cool_streamer', 'active', '{}', '\x01', '\x01' FROM streamers WHERE handle = 'cool_streamer'`,
		uuid.Must(uuid.NewV7()), twitchtest.DefaultUserID); err != nil {
		t.Fatal(err)
	}
	if loc := importFlow(); loc != "/settings?imported=0&pending=0&skipped=1#moderators" {
		t.Fatalf("re-import → %s", loc)
	}
	if n := fake.CountCalls(http.MethodPost, "/revoke"); n != revokes {
		t.Fatalf("revoked %d more despite the connection", n-revokes)
	}
}

// TestCohostSettlesTheAuctionTheyEnded: Refunds covers the end-of-auction settle dialog (PD-6,
// m4-design §3.4), although a moderator no longer reads an ended auction. Without Refunds the
// settle routes are forbidden; for someone without a grant the auction does not exist.
func TestCohostSettlesTheAuctionTheyEnded(t *testing.T) {
	alice := startApp(t)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "alice_streams"}, true), http.StatusCreated)
	me := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false))
	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Friday games", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	id := decode[dto.AuctionSummary](t, resp).ID
	path := "/api/v1/auctions/" + id
	wantStatus(t, alice.do("POST", path+"/commands", command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Silksong", Amount: 100}), true), http.StatusOK)

	bob, grant := inviteModerator(t, alice, "cohost")
	carol := alice.asNewBrowser()
	alice.oidc.SetUser("carol-subject", "Carol")
	carol.login("/")

	wantStatus(t, bob.do("GET", path+"/redemptions", nil, false), http.StatusConflict) // still live
	wantStatus(t, bob.do("POST", path+"/commands", command(auction.CmdAuctionEnd, 1, auction.EndAuction{}), true), http.StatusOK)

	// One open redemption of the ended auction (what the webhook and the engine would leave).
	conn, err := pgx.Connect(context.Background(), alice.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	connID, participant, inbox := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config)
			VALUES ($1, $2, 'twitch', 'b-777', 'alice', 'active', '{}')`, []any{connID, me.User.ID}},
		{`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
			VALUES ($1, $2, 'twitch', 'v-1', 'Viewer')`, []any{participant, me.User.ID}},
		{`INSERT INTO inbox (id, streamer_id, connection_id, source, external_id, participant_id, amount, reward_id,
			received_at, state, auction_id, consumed_seq, redemption_status)
			VALUES ($1, $2, $3, 'twitch', 'red-1', $4, 100, 'reward-777', now(), 'delivered', $5, 1, 'unfulfilled')`,
			[]any{inbox, me.User.ID, connID, participant, id}},
	} {
		if _, err := conn.Exec(context.Background(), q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	settle := dto.SettleRequest{Mode: dto.SettleAcceptAll}
	wantStatus(t, carol.do("GET", path+"/redemptions", nil, false), http.StatusNotFound)
	wantStatus(t, carol.do("POST", path+"/redemptions/settle", settle, true), http.StatusNotFound)

	resp = alice.do("PUT", "/api/v1/moderators/"+grant.ID, dto.ModeratorUpdate{Version: grant.Version, Preset: "moderator", Permissions: auction.Presets["moderator"].Names()}, true)
	wantStatus(t, resp, http.StatusOK)
	grant = decode[dto.Moderator](t, resp)
	wantForbidden(t, bob.do("GET", path+"/redemptions", nil, false))
	wantForbidden(t, bob.do("POST", path+"/redemptions/settle", settle, true))

	wantStatus(t, alice.do("PUT", "/api/v1/moderators/"+grant.ID, dto.ModeratorUpdate{Version: grant.Version, Preset: "cohost", Permissions: auction.Presets["cohost"].Names()}, true), http.StatusOK)
	resp = bob.do("GET", path+"/redemptions", nil, false)
	wantStatus(t, resp, http.StatusOK)
	if p := decode[dto.SettlePreview](t, resp); p.Count != 1 || p.Groups[2].TopNickname != "Viewer" {
		t.Fatalf("preview = %+v, want Viewer's open redemption", p)
	}
	// Without View amounts the preview does not say what one person bid (§6.3).
	list := decode[dto.ModeratorList](t, alice.do("GET", "/api/v1/moderators", nil, false))
	masked := auction.Presets["cohost"] &^ auction.PermViewAmounts
	wantStatus(t, alice.do("PUT", "/api/v1/moderators/"+grant.ID, dto.ModeratorUpdate{Version: list.Items[0].Version, Preset: "cohost", Permissions: masked.Names()}, true), http.StatusOK)
	resp = bob.do("GET", path+"/redemptions", nil, false)
	wantStatus(t, resp, http.StatusOK)
	if p := decode[dto.SettlePreview](t, resp); p.Count != 1 || p.Groups[2].TopNickname != "" || p.Groups[2].TopAmount != 0 {
		t.Fatalf("preview without View amounts = %+v", p)
	}
	// The refused attempt above took the settle budget of this user and auction.
	for resp = bob.do("POST", path+"/redemptions/settle", settle, true); resp.StatusCode == http.StatusTooManyRequests; {
		time.Sleep(200 * time.Millisecond)
		resp = bob.do("POST", path+"/redemptions/settle", settle, true)
	}
	wantStatus(t, resp, http.StatusOK)
	if r := decode[dto.SettleResult](t, resp); r.Accepted != 1 || r.Remaining != 0 {
		t.Fatalf("settle = %+v", r)
	}
	// Bob asked for it, on Alice's row.
	bobID := decode[dto.Me](t, bob.do("GET", "/api/v1/me", nil, false)).User.ID
	var by string
	if err := conn.QueryRow(context.Background(), `SELECT status_requested_by::text FROM inbox WHERE id = $1`, inbox).Scan(&by); err != nil || by != bobID {
		t.Fatalf("requested by %q, %v; want %q", by, err, bobID)
	}
	// The ended auction itself stays closed to moderators (PD-16).
	wantForbidden(t, bob.do("GET", path, nil, false))
}
