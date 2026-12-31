package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/privacy"
	"auc/backend/internal/twitch/eventsub"
)

const adminHost = "admin." + publicHost

// erasedName is the nickname the test erases; the scan looks for its lower-case form.
const erasedName = "Zyx_Quokka42"

// adminClient is a browser for the admin host of e's app.
func (e *e2e) adminClient() *http.Client {
	addr := e.app.Addr("http")
	jar, _ := cookiejar.New(nil)
	transport := &http.Transport{DialContext: func(ctx context.Context, network, target string) (net.Conn, error) {
		if strings.HasPrefix(target, publicHost+":") || strings.HasPrefix(target, adminHost+":") {
			target = addr
		}
		return (&net.Dialer{}).DialContext(ctx, network, target)
	}}
	return &http.Client{Jar: jar, Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func adminDo(t *testing.T, c *http.Client, method, target string, body any) *http.Response {
	t.Helper()
	if strings.HasPrefix(target, "/") {
		target = "http://" + adminHost + target
	}
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, target, rd)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Origin", "http://"+adminHost)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func redemptionFrom(t *testing.T, broadcaster, login, rewardID, id, userID, userName, input string) []byte {
	t.Helper()
	ev, _ := json.Marshal(eventsub.RedemptionEvent{
		ID: id, BroadcasterUserID: broadcaster, BroadcasterUserLogin: login, BroadcasterUserName: login,
		UserID: userID, UserLogin: strings.ToLower(userName), UserName: userName, UserInput: input,
		Status: eventsub.RedemptionUnfulfilled, Reward: eventsub.RewardRef{ID: rewardID, Title: "Auction 100", Cost: 100},
		RedeemedAt: time.Now().UTC(),
	})
	b, _ := json.Marshal(map[string]any{
		"subscription": eventsub.Subscription{ID: "sub-add", Status: "enabled", Type: eventsub.TypeRedemptionAdd, Version: "1",
			Condition: eventsub.Condition{BroadcasterUserID: broadcaster}, Transport: eventsub.Transport{Method: "webhook"}},
		"event": json.RawMessage(ev),
	})
	return b
}

// nicknameScan returns "table.column" for every text, text[], varchar, json and jsonb column
// of every table in the public schema (from information_schema) that holds needle, case
// ignored. skip lists "table.column" to leave out.
func nicknameScan(t *testing.T, pool *pgxpool.Pool, needle string, skip ...string) []string {
	t.Helper()
	ctx := context.Background()
	rows, err := pool.Query(ctx, `SELECT c.table_name, c.column_name FROM information_schema.columns c
		JOIN information_schema.tables t ON t.table_schema = c.table_schema AND t.table_name = c.table_name
		WHERE c.table_schema = 'public' AND t.table_type = 'BASE TABLE'
		  AND (c.data_type IN ('text', 'character varying', 'json', 'jsonb') OR c.udt_name IN ('_text', '_varchar'))
		ORDER BY 1, 2`)
	if err != nil {
		t.Fatal(err)
	}
	type col struct{ table, column string }
	cols, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (col, error) {
		var c col
		return c, r.Scan(&c.table, &c.column)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(cols) < 20 {
		t.Fatalf("scan found only %d columns", len(cols))
	}
	var hits []string
	for _, c := range cols {
		name := c.table + "." + c.column
		if contains(skip, name) {
			continue
		}
		var n int
		q := fmt.Sprintf(`SELECT count(*) FROM %s WHERE lower(%s::text) LIKE '%%' || $1 || '%%'`,
			pgx.Identifier{c.table}.Sanitize(), pgx.Identifier{c.column}.Sanitize())
		if err := pool.QueryRow(ctx, q, strings.ToLower(needle)).Scan(&n); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if n > 0 {
			hits = append(hits, fmt.Sprintf("%s (%d)", name, n))
		}
	}
	return hits
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Erasure e2e (m5-design §12.2, ADR-0013): one viewer with a Twitch identity and typed names
// at two streamers, in an ended and a live auction, with messages and inbox raw. An admin
// executes the request through the admin API; the River job erases them; then every text,
// text[] and jsonb column of every table is scanned for the old nickname.
func TestErasureEndToEnd(t *testing.T) {
	t.Setenv("ADMIN_BASE_URL", "http://"+adminHost)
	alice := startApp(t)
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, alice.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, q, args...).Scan(&n); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return n
	}

	// Alice: an ended auction with the viewer's typed name and message on the winning lot.
	alice.oidc.SetUser("tw-alice", "Alice")
	alice.login("/")
	wantStatus(t, alice.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "erase_alice"}, true), http.StatusCreated)
	resp := alice.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Ended one", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	ended := decode[dto.AuctionSummary](t, resp)
	cmds := alice.do("POST", "/api/v1/auctions/"+ended.ID+"/commands",
		command(auction.CmdQueueAdd, 1, auction.AddPendingBid{Nickname: erasedName, Message: "secret words one", Amount: 300}), true)
	wantStatus(t, cmds, http.StatusOK)
	st := decode[dto.AuctionState](t, alice.do("GET", "/api/v1/auctions/"+ended.ID, nil, false))
	if len(st.Pending) != 1 || st.Pending[0].Nickname != erasedName {
		t.Fatalf("pending %+v", st.Pending)
	}
	wantStatus(t, alice.do("POST", "/api/v1/auctions/"+ended.ID+"/commands",
		command(auction.CmdQueueCreateLot, 2, auction.CreateLotFromBid{BidID: st.Pending[0].ID, Name: "Hollow"}), true), http.StatusOK)
	wantStatus(t, alice.do("POST", "/api/v1/auctions/"+ended.ID+"/commands",
		command(auction.CmdAuctionEnd, 3, auction.EndAuction{}), true), http.StatusOK)
	before := decode[dto.AuctionState](t, alice.do("GET", "/api/v1/auctions/"+ended.ID, nil, false))

	// Bob: a live auction with the viewer's typed name and a channel points redemption.
	bob := alice.asNewBrowser()
	alice.oidc.SetUser("tw-bob", "Bob")
	bob.login("/")
	wantStatus(t, bob.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "erase_bob"}, true), http.StatusCreated)
	bobMe := decode[dto.Me](t, bob.do("GET", "/api/v1/me", nil, false))
	resp = bob.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Live one", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	live := decode[dto.AuctionSummary](t, resp)
	wantStatus(t, bob.do("POST", "/api/v1/auctions/"+live.ID+"/commands",
		command(auction.CmdQueueAdd, 1, auction.AddPendingBid{Nickname: strings.ToLower(erasedName), Message: "secret words two", Amount: 50}), true), http.StatusOK)
	const broadcaster, rewardID = "b-erase", "reward-erase"
	connID := uuid.Must(uuid.NewV7())
	exec(`INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config)
		VALUES ($1, $2, 'twitch', $3, 'erase_bob', 'active', '{}')`, connID, bobMe.User.ID, broadcaster)
	exec(`INSERT INTO twitch_rewards (id, connection_id, cost, color, title, position, twitch_reward_id, state)
		VALUES ($1, $2, 100, '#9147FF', 'Auction 100', 0, $3, 'ok')`, uuid.Must(uuid.NewV7()), connID, rewardID)
	wantStatus(t, bob.postWebhook("m-erase", eventsub.MessageNotification, config.DevEventSubSecret,
		redemptionFrom(t, broadcaster, "erase_bob", rewardID, "red-erase", "tw-zq", erasedName, "secret words three")), http.StatusNoContent)
	deadline := time.Now().Add(5 * time.Second)
	for {
		st = decode[dto.AuctionState](t, bob.do("GET", "/api/v1/auctions/"+live.ID, nil, false))
		if len(st.Pending) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("redemption not delivered: %+v", st.Pending)
		}
		time.Sleep(50 * time.Millisecond)
	}
	liveTotal := 0
	for _, b := range st.Pending {
		liveTotal += int(*b.Amount)
	}
	if n := count(`SELECT count(*) FROM inbox WHERE raw::text ILIKE '%' || $1 || '%'`, erasedName); n != 1 {
		t.Fatalf("inbox raw with the name = %d", n)
	}
	// A nickname report about the viewer at Bob's page.
	exec(`INSERT INTO reports (id, streamer_id, target_kind, target_text, category) VALUES ($1, $2, 'nickname', $3, 'other')`,
		uuid.Must(uuid.NewV7()), bobMe.User.ID, erasedName)

	// The request (filed with a Twitch login; Turnstile is off in this app) and an admin.
	reqID := uuid.Must(uuid.NewV7()).String()
	hash := sha256.Sum256([]byte("token"))
	exec(`INSERT INTO privacy_requests (id, kind, status, status_token_hash, handles, nicknames, twitch_user_id)
		VALUES ($1, 'erasure', 'open', $2, '{erase_alice,erase_bob}', $3, 'tw-zq')`, reqID, hash[:], []string{erasedName})
	adminID := uuid.Must(uuid.NewV7()).String()
	exec(`INSERT INTO users (id, role) VALUES ($1, 'admin')`, adminID)
	exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', 'tw-admin', $1, 'Admin')`, adminID)
	adm := alice.adminClient()
	alice.oidc.SetUser("tw-admin", "Admin")
	resp = adminDo(t, adm, "GET", "/admin/api/auth/login?returnTo="+url.QueryEscape("/privacy"), nil)
	wantStatus(t, resp, http.StatusFound)
	resp = adminDo(t, adm, "GET", resp.Header.Get("Location"), nil)
	resp = adminDo(t, adm, "GET", resp.Header.Get("Location"), nil)
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/privacy" {
		t.Fatalf("admin login: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	// The scan sees the name before the erasure (it would catch a miss).
	hits := nicknameScan(t, pool, erasedName)
	t.Logf("the name before the erasure: %v", hits)
	for _, want := range []string{"participants.nickname", "participants.source_user_key", "inbox.raw", "reports.target_text", "privacy_requests.nicknames"} {
		if !strings.Contains(strings.Join(hits, " "), want+" ") {
			t.Errorf("scan before the erasure misses %s: %v", want, hits)
		}
	}

	resp = adminDo(t, adm, "GET", "/admin/api/privacy-requests/"+reqID, nil)
	wantStatus(t, resp, http.StatusOK)
	detail := decode[dto.AdminPrivacyRequest](t, resp)
	var scope []string
	for _, c := range detail.Candidates {
		scope = append(scope, c.ParticipantID)
	}
	if len(scope) != 3 { // Twitch at Bob; typed at Alice and at Bob
		t.Fatalf("candidates %+v", detail.Candidates)
	}
	// cdn.purge empties the queue every 15 s, so note the tags as they are queued.
	exec(`CREATE TABLE test_purges (tag text)`)
	exec(`CREATE FUNCTION test_note_purge() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN INSERT INTO test_purges VALUES (NEW.tag); RETURN NEW; END $$`)
	exec(`CREATE TRIGGER test_note_purge BEFORE INSERT ON cdn_purges FOR EACH ROW EXECUTE FUNCTION test_note_purge()`)
	wantStatus(t, adminDo(t, adm, "POST", "/admin/api/privacy-requests/"+reqID+"/execute",
		dto.PrivacyExecute{ParticipantIDs: scope, Reason: "verified by Twitch login"}), http.StatusAccepted)
	deadline = time.Now().Add(10 * time.Second)
	for count(`SELECT count(*) FROM privacy_requests WHERE id = $1 AND status = 'done'`, reqID) != 1 {
		if time.Now().After(deadline) {
			t.Fatal("erasure job did not finish")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// The database: names, keys, texts, raw, log, purge tags.
	if n := count(`SELECT count(*) FROM participants WHERE id = ANY($1::uuid[]) AND nickname = 'Anonymous' AND erased_at IS NOT NULL
		AND source_user_key NOT LIKE 'name:%'`, scope); n != 3 {
		t.Errorf("erased participants = %d", n)
	}
	if n := count(`SELECT count(*) FROM bid_texts WHERE participant_id = ANY($1::uuid[])`, scope); n != 0 {
		t.Errorf("texts left = %d", n)
	}
	if n := count(`SELECT count(*) FROM inbox WHERE participant_id = ANY($1::uuid[]) AND raw IS NOT NULL`, scope); n != 0 {
		t.Errorf("raw left = %d", n)
	}
	if n := count(`SELECT count(*) FROM erasure_log WHERE request_id = $1 AND executed_by = $2`, reqID, adminID); n != 3 {
		t.Errorf("erasure_log = %d", n)
	}
	if n := count(`SELECT count(DISTINCT tag) FROM test_purges WHERE tag IN ('s:erase_alice', 's:erase_bob')`); n != 2 {
		t.Errorf("purge tags = %d", n)
	}
	if n := count(`SELECT count(*) FROM admin_audit WHERE action = 'privacy.execute' AND target_id = $1 AND admin_id = $2`, reqID, adminID); n != 1 {
		t.Errorf("audit rows = %d", n)
	}

	// The ended auction: same totals, the bid now Anonymous without its message; /verify ok.
	after := decode[dto.AuctionState](t, alice.do("GET", "/api/v1/auctions/"+ended.ID, nil, false))
	if len(after.Lots) != 1 || after.Lots[0].Total != before.Lots[0].Total || len(after.Lots[0].Bids) != 1 {
		t.Fatalf("ended state after erasure %+v", after.Lots)
	}
	if b := after.Lots[0].Bids[0]; b.Nickname != auction.AnonymousNickname || b.Message != "" {
		t.Errorf("ended bid after erasure %+v", b)
	}
	if v := decode[dto.VerifyResult](t, alice.do("GET", "/api/v1/auctions/"+ended.ID+"/verify", nil, false)); !v.OK {
		t.Errorf("verify after erasure: %+v", v)
	}
	// The live auction keeps its totals; its running actor forgot the names and messages at
	// once (engine.ParticipantsErased).
	resp = bob.do("GET", "/api/v1/auctions/"+live.ID, nil, false)
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if containsFold(string(raw), erasedName) || strings.Contains(string(raw), "secret words") {
		t.Errorf("the running auction still shows the erased viewer: %s", raw)
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, b := range st.Pending {
		total += int(*b.Amount)
	}
	if total != liveTotal {
		t.Errorf("live total %d, was %d", total, liveTotal)
	}

	// ADR-0013: no table keeps the name, except the request itself until its redaction.
	if hits := nicknameScan(t, pool, erasedName, "privacy_requests.nicknames"); len(hits) != 0 {
		t.Errorf("the erased nickname is still in %v", hits)
	}
	exec(`UPDATE privacy_requests SET closed_at = now() - interval '31 days' WHERE id = $1`, reqID)
	if _, err := privacy.RunRetention(ctx, pool, privacy.NewRetentionMetrics()); err != nil {
		t.Fatal(err)
	}
	if hits := nicknameScan(t, pool, erasedName); len(hits) != 0 {
		t.Errorf("after the request's redaction the nickname is still in %v", hits)
	}

	// PD5-16: a later bid of the erased Twitch account reaches the live auction as Anonymous,
	// and neither its message nor the name in the payload is stored.
	wantStatus(t, bob.postWebhook("m-later", eventsub.MessageNotification, config.DevEventSubSecret,
		redemptionFrom(t, broadcaster, "erase_bob", rewardID, "red-later", "tw-zq", erasedName, "back again")), http.StatusNoContent)
	deadline = time.Now().Add(10 * time.Second)
	for {
		resp := bob.do("GET", "/api/v1/auctions/"+live.ID, nil, false)
		raw, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		if containsFold(string(raw), erasedName) || strings.Contains(string(raw), "back again") {
			t.Fatalf("a later bid brought the name or a message back: %s", raw)
		}
		var now dto.AuctionState
		if err := json.Unmarshal(raw, &now); err != nil {
			t.Fatal(err)
		}
		if len(now.Pending) == len(st.Pending)+1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the later bid did not arrive: %s", raw)
		}
		time.Sleep(50 * time.Millisecond)
	}
	for _, text := range []string{erasedName, "back again"} {
		if hits := nicknameScan(t, pool, text); len(hits) != 0 {
			t.Errorf("after a later bid %q is in %v", text, hits)
		}
	}
}
