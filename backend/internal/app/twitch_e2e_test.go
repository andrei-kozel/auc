package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/realtime"
	"auc/backend/internal/twitch/eventsub"
)

// postWebhook sends a signed EventSub message through the real router.
func (e *e2e) postWebhook(msgID, msgType, secret string, body []byte) *http.Response {
	e.t.Helper()
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	req, _ := http.NewRequest("POST", "http://"+publicHost+"/webhooks/twitch", bytes.NewReader(body))
	req.Header.Set(eventsub.HeaderMessageID, msgID)
	req.Header.Set(eventsub.HeaderMessageTimestamp, ts)
	req.Header.Set(eventsub.HeaderMessageType, msgType)
	req.Header.Set(eventsub.HeaderMessageSignature, eventsub.Sign(secret, msgID, ts, body))
	resp, err := e.client.Do(req)
	if err != nil {
		e.t.Fatalf("webhook: %v", err)
	}
	e.t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func redemptionBody(t *testing.T, broadcaster, rewardID, id string, cost int64) []byte {
	t.Helper()
	ev, _ := json.Marshal(eventsub.RedemptionEvent{
		ID: id, BroadcasterUserID: broadcaster, BroadcasterUserLogin: "cool_streamer", BroadcasterUserName: "Cool_Streamer",
		UserID: "viewer-" + id, UserLogin: "viewer", UserName: "Viewer", UserInput: "Silksong",
		Status: eventsub.RedemptionUnfulfilled, Reward: eventsub.RewardRef{ID: rewardID, Title: "Auction 100", Cost: cost},
		RedeemedAt: time.Now().UTC(),
	})
	b, _ := json.Marshal(map[string]any{
		"subscription": eventsub.Subscription{ID: "sub-add", Status: "enabled", Type: eventsub.TypeRedemptionAdd, Version: "1",
			Condition: eventsub.Condition{BroadcasterUserID: broadcaster}, Transport: eventsub.Transport{Method: "webhook"}},
		"event": json.RawMessage(ev),
	})
	return b
}

// M3 "done when" 1 and 2 through the whole app (m3-design §10.2, B): a signed webhook goes
// through the real router (own chain), the inbox, River and the engine to the streamer's
// WebSocket as an `events` frame within 2 s; resends add nothing.
func TestEndToEndTwitchRedemptionReachesTheSocket(t *testing.T) {
	e := startApp(t)
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)
	me := decode[dto.Me](t, e.do("GET", "/api/v1/me", nil, false))
	resp := e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Channel points", Type: "games"}, true)
	wantStatus(t, resp, http.StatusCreated)
	sum := decode[dto.AuctionSummary](t, resp)

	// A connected channel with one of our rewards (what connect + setup would store).
	const broadcaster, rewardID = "b-777", "reward-777"
	conn, err := pgx.Connect(context.Background(), e.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	connID := uuid.Must(uuid.NewV7())
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config)
			VALUES ($1, $2, 'twitch', $3, 'cool_streamer', 'active', '{}')`, []any{connID, me.User.ID, broadcaster}},
		{`INSERT INTO twitch_rewards (id, connection_id, cost, color, title, position, twitch_reward_id, state)
			VALUES ($1, $2, 100, '#9147FF', 'Auction 100', 0, $3, 'ok')`, []any{uuid.Must(uuid.NewV7()), connID, rewardID}},
	} {
		if _, err := conn.Exec(context.Background(), q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}

	ws, err := e.dialWS()
	if err != nil {
		t.Fatal(err)
	}
	if m := readWS(t, ws); m.Type != realtime.MsgHello {
		t.Fatalf("first frame %+v", m)
	}
	sendWS(t, ws, realtime.ClientMessage{Type: realtime.MsgSubscribe, AuctionID: sum.ID})
	if m := readWS(t, ws); m.Type != realtime.MsgSnapshot {
		t.Fatalf("subscribe answer %+v", m)
	}

	// A bad signature is refused by the real chain.
	wantStatus(t, e.postWebhook("bad", eventsub.MessageNotification, "not-the-secret-123", redemptionBody(t, broadcaster, rewardID, "x", 100)), http.StatusForbidden)

	const n = 20
	var lat []time.Duration
	for i := range n {
		id := fmt.Sprintf("red-%02d", i)
		b := redemptionBody(t, broadcaster, rewardID, id, 100)
		start := time.Now()
		wantStatus(t, e.postWebhook("m-"+id, eventsub.MessageNotification, config.DevEventSubSecret, b), http.StatusNoContent)
		// Resends: the same message id, and the same redemption under a new one.
		wantStatus(t, e.postWebhook("m-"+id, eventsub.MessageNotification, config.DevEventSubSecret, b), http.StatusNoContent)
		wantStatus(t, e.postWebhook("m2-"+id, eventsub.MessageNotification, config.DevEventSubSecret, b), http.StatusNoContent)
		for got := false; !got; {
			m := readWS(t, ws)
			if m.Type != realtime.MsgEvents {
				continue // e.g. a `redemptions` user message
			}
			for _, ev := range m.Events {
				for _, op := range ev.Ops {
					if op.Op == dto.OpBidAdd && op.Where == dto.WherePending && op.Bid.RedemptionID != "" {
						if op.Bid.Source != "twitch" || op.Bid.Nickname != "Viewer" || op.Bid.Message != "Silksong" {
							t.Fatalf("bid = %+v", op.Bid)
						}
						got = true
					}
				}
			}
		}
		d := time.Since(start)
		if d >= 2*time.Second {
			t.Errorf("redemption %d took %v", i, d)
		}
		lat = append(lat, d)
	}
	sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
	t.Logf("signed webhook → WS events frame (incl. two resends): p50 %v, max %v", lat[len(lat)/2], lat[len(lat)-1])

	time.Sleep(500 * time.Millisecond) // a late duplicate would be committed by now
	st := decode[dto.AuctionState](t, e.do("GET", "/api/v1/auctions/"+sum.ID, nil, false))
	if len(st.Pending) != n {
		t.Fatalf("pending = %d, want %d (each redemption exactly once)", len(st.Pending), n)
	}
	var rows int
	if err := conn.QueryRow(context.Background(), `SELECT count(*) FROM inbox WHERE state = 'delivered'`).Scan(&rows); err != nil || rows != n {
		t.Fatalf("inbox delivered rows = %d, %v", rows, err)
	}
	v := decode[dto.VerifyResult](t, e.do("GET", "/api/v1/auctions/"+sum.ID+"/verify", nil, false))
	if !v.OK {
		t.Fatalf("verify: %+v", v)
	}
	// The redemptions page sees them (live, so nothing unsettled).
	list := decode[dto.RedemptionList](t, e.do("GET", "/api/v1/redemptions?view=recent", nil, false))
	if len(list.Items) != n || list.Unsettled != 0 || list.Items[0].AuctionID != sum.ID {
		t.Fatalf("redemptions = %d items, unsettled %d", len(list.Items), list.Unsettled)
	}
}
