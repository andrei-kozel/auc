package app

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
)

// Tests of the M5 seams: what one package decides (admin area, erasure job, board settings)
// must reach the other packages of the same process at once (m5-design §5.4, §7.5, §8.2, §3.2).

// adminLogin makes twitchID an admin and logs them in on the admin host.
func (e *e2e) adminLogin(t *testing.T, pool *pgxpool.Pool, twitchID string) *http.Client {
	t.Helper()
	ctx := context.Background()
	id := uuid.Must(uuid.NewV7()).String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id, role) VALUES ($1, 'admin')`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO user_logins (provider, provider_user_id, user_id, display_name)
		VALUES ('twitch', $1, $2, 'Admin')`, twitchID, id); err != nil {
		t.Fatal(err)
	}
	adm := e.adminClient()
	e.oidc.SetUser(twitchID, "Admin")
	resp := adminDo(t, adm, "GET", "/admin/api/auth/login?returnTo="+url.QueryEscape("/"), nil)
	wantStatus(t, resp, http.StatusFound)
	resp = adminDo(t, adm, "GET", resp.Header.Get("Location"), nil)
	resp = adminDo(t, adm, "GET", resp.Header.Get("Location"), nil)
	wantStatus(t, resp, http.StatusSeeOther)
	return adm
}

func openPool(t *testing.T, e *e2e) *pgxpool.Pool {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), e.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func wantCode(t *testing.T, resp *http.Response, status int, code string) {
	t.Helper()
	wantStatus(t, resp, status)
	if got := decode[dto.ErrorBody](t, resp).Code; got != code {
		t.Fatalf("%s %s: code %q, want %q", resp.Request.Method, resp.Request.URL.Path, got, code)
	}
}

// M5-05: with PLAN_DEFAULT=free the dashboard follows the admin's plan overrides.
func TestAdminGrantOpensTheDashboard(t *testing.T) {
	t.Setenv("ADMIN_BASE_URL", "http://"+adminHost)
	t.Setenv("PLAN_DEFAULT", "free")
	alice := startApp(t)
	pool := openPool(t, alice)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "grant_alice"}, true), http.StatusCreated)
	me := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false))
	adm := alice.adminLogin(t, pool, "tw-admin")

	wantCode(t, alice.do("GET", "/api/v1/dashboard/summary", nil, false), http.StatusForbidden, dto.CodePlanRequired)
	resp := adminDo(t, adm, "POST", "/admin/api/users/"+me.User.ID+"/plan",
		dto.PlanOverrideCreate{Kind: "grant", Plan: "pro", Reason: "QA"})
	wantStatus(t, resp, http.StatusCreated)
	override := decode[dto.PlanOverride](t, resp)
	wantStatus(t, alice.do("GET", "/api/v1/dashboard/summary", nil, false), http.StatusOK)
	wantStatus(t, adminDo(t, adm, "POST", "/admin/api/plan-overrides/"+override.ID+"/revoke", dto.AdminReason{Reason: "done"}), http.StatusNoContent)
	wantCode(t, alice.do("GET", "/api/v1/dashboard/summary", nil, false), http.StatusForbidden, dto.CodePlanRequired)
}

// §7.5: blocking a streamer stops the running auction for moderators and the public at once;
// unblocking brings both back with the auction unchanged.
func TestBlockingAStreamerStopsTheRunningAuction(t *testing.T) {
	t.Setenv("ADMIN_BASE_URL", "http://"+adminHost)
	alice := startApp(t)
	pool := openPool(t, alice)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "block_alice"}, true), http.StatusCreated)
	me := decode[dto.Me](t, alice.do("GET", "/api/v1/me", nil, false))
	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Live", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	path := "/api/v1/auctions/" + decode[dto.AuctionSummary](t, resp).ID
	wantStatus(t, alice.do("POST", path+"/commands", command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Silksong", Amount: 10}), true), http.StatusOK)
	bob, _ := inviteModerator(t, alice, "moderator")
	wantStatus(t, bob.do("POST", path+"/commands", command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Hades"}), true), http.StatusOK)
	live := func() *http.Response { return bob.do("GET", "/api/public/s/block_alice/live", nil, false) }
	if st := decode[dto.PublicLive](t, live()); st.State != dto.PublicLiveRunning {
		t.Fatalf("public board before the block = %+v", st)
	}
	// Bob is subscribed: the block must end his view of the auction, not only refuse commands.
	ws := bob.helloWS(t)
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: path[len("/api/v1/auctions/"):]})
	readUntil(t, ws, "snapshot", func(m realtime.ServerMessage) bool { return m.Type == realtime.MsgSnapshot })

	aliceWS := alice.helloWS(t)

	adm := alice.adminLogin(t, pool, "tw-admin")
	wantStatus(t, adminDo(t, adm, "POST", "/admin/api/users/"+me.User.ID+"/block", dto.AdminReason{Reason: "abuse"}), http.StatusNoContent)
	readUntil(t, ws, "error", func(m realtime.ServerMessage) bool { return m.Type == realtime.MsgError })
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: path[len("/api/v1/auctions/"):]})
	if m := readUntil(t, ws, "refusal", func(m realtime.ServerMessage) bool { return m.Type == realtime.MsgError }); m.Code != realtime.ErrCodeForbidden {
		t.Fatalf("subscribe while blocked = %+v", m)
	}
	// Alice's socket ends with 4401 and a new one gets no session.
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, _, err := aliceWS.Read(ctx)
		cancel()
		if err != nil {
			if code := websocket.CloseStatus(err); code != 4401 {
				t.Fatalf("the streamer's socket: %v (code %d), want close 4401", err, code)
			}
			break
		}
	}
	wantStatus(t, alice.do("GET", "/api/v1/me", nil, false), http.StatusUnauthorized)
	wantCode(t, bob.do("POST", path+"/commands", command(auction.CmdLotAdd, 2, auction.AddLot{Name: "Nope"}), true), http.StatusForbidden, dto.CodeBlocked)
	wantCode(t, bob.do("GET", path, nil, false), http.StatusForbidden, dto.CodeBlocked)
	wantCode(t, live(), http.StatusNotFound, dto.CodeStreamerUnavailable)
	wantCode(t, bob.do("GET", "/api/public/s/block_alice", nil, false), http.StatusNotFound, dto.CodeStreamerUnavailable)
	var status string
	if err := pool.QueryRow(context.Background(), `SELECT status FROM auctions WHERE id = $1`, path[len("/api/v1/auctions/"):]).Scan(&status); err != nil || status != "live" {
		t.Fatalf("auction status %q, %v; want live (frozen)", status, err)
	}

	// A viewer's access request is still answered in full: the frozen auction is readable for
	// the admin area.
	ctx, req, viewer := context.Background(), uuid.Must(uuid.NewV7()).String(), uuid.Must(uuid.NewV7()).String()
	if _, err := pool.Exec(ctx, `INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', '9', 'Vera')`, viewer, me.User.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO privacy_requests (id, kind, handles, nicknames, details, status_token_hash) VALUES ($1, 'access', '{block_alice}', '{Vera}', '', decode(repeat('ab', 32), 'hex'))`, req); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, adminDo(t, adm, "GET", "/admin/api/privacy-requests/"+req+"/export?participantIds="+viewer, nil), http.StatusOK)

	wantStatus(t, adminDo(t, adm, "POST", "/admin/api/users/"+me.User.ID+"/unblock", dto.AdminReason{Reason: "appeal"}), http.StatusNoContent)
	resp = bob.do("GET", path, nil, false)
	wantStatus(t, resp, http.StatusOK)
	if st := decode[dto.AuctionState](t, resp); len(st.Lots) != 2 {
		t.Fatalf("lots after unblock = %+v", st.Lots)
	}
	if st := decode[dto.PublicLive](t, live()); st.State != dto.PublicLiveRunning || len(st.Lots) != 2 {
		t.Fatalf("public board after unblock = %+v", st)
	}
}

// §3.2, PD5-2: the board's Hide amounts and Show chances reach the public live board with the
// next poll, not after the handle resolution's 5 s.
func TestHideAmountsReachesThePublicBoardAtOnce(t *testing.T) {
	alice := startApp(t)
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "hide_alice"}, true), http.StatusCreated)
	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Live", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	path := "/api/v1/auctions/" + decode[dto.AuctionSummary](t, resp).ID
	wantStatus(t, alice.do("POST", path+"/commands", command(auction.CmdLotAdd, 1, auction.AddLot{Name: "Silksong", Amount: 10}), true), http.StatusOK)
	live := func() dto.PublicLive {
		return decode[dto.PublicLive](t, alice.do("GET", "/api/public/s/hide_alice/live", nil, false))
	}
	if st := live(); st.TotalsHidden || len(st.Lots) != 1 || st.Lots[0].Total == nil {
		t.Fatalf("board = %+v", st)
	}
	s := decode[dto.Settings](t, alice.do("GET", "/api/v1/settings", nil, false))
	s.Display.HideAmounts = true
	wantStatus(t, alice.do("PUT", "/api/v1/settings", s, true), http.StatusOK)
	deadline := time.Now().Add(1500 * time.Millisecond)
	for {
		st := live()
		if st.TotalsHidden && st.ChancesHidden && st.Lots[0].Total == nil && st.Lots[0].ChanceBp == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("totals still public after Hide amounts: %+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// containsFold reports whether s has sub, letter case ignored.
func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
