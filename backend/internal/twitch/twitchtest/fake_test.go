package twitchtest_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

type received struct {
	id, typ string
	env     eventsub.Envelope
}

// receiver verifies every delivery like the real webhook does and answers challenges.
func receiver(t *testing.T, secret string) (*httptest.Server, func() []received) {
	var mu sync.Mutex
	var got []received
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if err := eventsub.Verify(r.Header, body, []string{secret}, time.Now()); err != nil {
			t.Errorf("delivery does not verify: %v", err)
			w.WriteHeader(http.StatusForbidden)
			return
		}
		env, err := eventsub.ParseEnvelope(body)
		if err != nil {
			t.Errorf("bad body: %v", err)
		}
		mu.Lock()
		got = append(got, received{id: r.Header.Get(eventsub.HeaderMessageID), typ: r.Header.Get(eventsub.HeaderMessageType), env: env})
		mu.Unlock()
		if r.Header.Get(eventsub.HeaderMessageType) == eventsub.MessageVerification {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, env.Challenge)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []received {
		mu.Lock()
		defer mu.Unlock()
		return append([]received(nil), got...)
	}
}

func TestSignedDeliveries(t *testing.T) {
	const secret = "fake-test-secret"
	f := twitchtest.New(t, twitchtest.Options{})
	recv, got := receiver(t, secret)
	ctx := context.Background()
	c := twitch.New(twitch.Config{ClientID: f.ClientID, ClientSecret: f.ClientSecret, Issuer: f.Issuer(), APIURL: f.APIURL()})

	// Connect (consent) so the broadcaster has authorised our client.
	q := url.Values{"response_type": {"code"}, "client_id": {f.ClientID}, "redirect_uri": {"http://app.test/cb"},
		"scope": {strings.Join(twitch.ConnectScopes, " ")}, "state": {"s"}}
	hc := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := hc.Get(f.Issuer() + "/authorize?" + q.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	tok, err := c.ExchangeCode(ctx, loc.Query().Get("code"), "http://app.test/cb", "")
	if err != nil {
		t.Fatal(err)
	}

	sub, err := c.CreateSubscription(ctx, eventsub.TypeRedemptionAdd, "1",
		eventsub.Condition{BroadcasterUserID: twitchtest.DefaultUserID}, recv.URL, secret)
	if err != nil {
		t.Fatal(err)
	}
	f.Wait()
	subs, _ := c.ListSubscriptions(ctx, twitch.SubscriptionFilter{UserID: twitchtest.DefaultUserID})
	if len(subs) != 1 || subs[0].ID != sub.ID || subs[0].Status != eventsub.StatusEnabled {
		t.Fatalf("after challenge: %+v", subs)
	}

	reward, err := c.WithToken(tok.AccessToken, twitchtest.DefaultUserID).CreateCustomReward(ctx,
		twitch.RewardFields{Title: twitch.Ptr("Auction 100"), Cost: twitch.Ptr[int64](100)})
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.Redeem(twitchtest.RedeemRequest{RewardID: reward.ID, UserName: "Viewer_One", UserInput: "Silksong"})
	if err != nil {
		t.Fatal(err)
	}
	f.Wait()
	if err := f.SendAgain(id); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	if err := f.Resend(id); err != nil {
		t.Fatal(err)
	}
	f.Wait()
	var notes []received
	for _, r := range got() {
		if r.typ == eventsub.MessageNotification {
			notes = append(notes, r)
		}
	}
	if len(notes) != 3 {
		t.Fatalf("%d notifications", len(notes))
	}
	if notes[0].id != notes[1].id || notes[1].id == notes[2].id {
		t.Fatalf("message ids: send again must repeat, resend must not: %q %q %q", notes[0].id, notes[1].id, notes[2].id)
	}
	ev, err := eventsub.DecodeEvent[eventsub.RedemptionEvent](notes[2].env)
	if err != nil || ev.ID != id || ev.Reward.Cost != 100 || ev.UserName != "Viewer_One" || ev.UserInput != "Silksong" {
		t.Fatalf("event = %+v, %v", ev, err)
	}

	// A paused reward needs force.
	if _, err := c.WithToken(tok.AccessToken, twitchtest.DefaultUserID).UpdateCustomReward(ctx, reward.ID,
		twitch.RewardFields{IsPaused: twitch.Ptr(true)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Redeem(twitchtest.RedeemRequest{RewardID: reward.ID}); err == nil {
		t.Fatal("paused reward redeemed without force")
	}
	if _, err := f.Redeem(twitchtest.RedeemRequest{RewardID: reward.ID, Force: true}); err != nil {
		t.Fatal(err)
	}
	f.Wait()

	// Fail webhooks → a revocation message and the subscription is gone.
	f.FailWebhooks(twitchtest.DefaultUserID)
	f.Wait()
	last := got()[len(got())-1]
	if last.typ != eventsub.MessageRevocation || last.env.Subscription.Status != eventsub.StatusNotificationFailures {
		t.Fatalf("last delivery = %+v", last)
	}
}
