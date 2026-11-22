package eventsub

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestVerify(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	body := []byte(`{"subscription":{"id":"s1"},"event":{"id":"r1"}}`)
	const secret, old = "first-secret-0123", "older-secret-4567"
	ts := func(d time.Duration) string { return now.Add(d).Format(time.RFC3339Nano) }
	headers := func(id, stamp, sig string) http.Header {
		h := http.Header{}
		h.Set(HeaderMessageID, id)
		h.Set(HeaderMessageTimestamp, stamp)
		h.Set(HeaderMessageSignature, sig)
		h.Set(HeaderMessageType, MessageNotification)
		return h
	}
	ok := func(id, stamp string) http.Header { return headers(id, stamp, Sign(secret, id, stamp, body)) }

	tests := []struct {
		name    string
		h       http.Header
		body    []byte
		secrets []string
		want    error
	}{
		{"valid", ok("m1", ts(0)), body, []string{secret}, nil},
		{"valid with the second secret", headers("m1", ts(0), Sign(old, "m1", ts(0), body)), body, []string{secret, old}, nil},
		{"nanosecond timestamp", ok("m1", "2026-11-22T11:59:59.123456789Z"), body, []string{secret}, nil},
		{"9 minutes old", ok("m1", ts(-9*time.Minute)), body, []string{secret}, nil},
		{"11 minutes old", ok("m1", ts(-11*time.Minute)), body, []string{secret}, ErrStale},
		{"2 minutes in the future", ok("m1", ts(2*time.Minute)), body, []string{secret}, ErrStale},
		{"30 s in the future", ok("m1", ts(30*time.Second)), body, []string{secret}, nil},
		{"body changed", ok("m1", ts(0)), []byte(`{"subscription":{"id":"s2"}}`), []string{secret}, ErrBadSignature},
		{"other message id", headers("m2", ts(0), Sign(secret, "m1", ts(0), body)), body, []string{secret}, ErrBadSignature},
		{"unknown secret", ok("m1", ts(0)), body, []string{old}, ErrBadSignature},
		{"no secrets", ok("m1", ts(0)), body, nil, ErrBadSignature},
		{"empty secret is skipped", headers("m1", ts(0), Sign("", "m1", ts(0), body)), body, []string{""}, ErrBadSignature},
		{"no sha256= prefix", headers("m1", ts(0), strings.TrimPrefix(Sign(secret, "m1", ts(0), body), "sha256=")), body, []string{secret}, ErrBadSignature},
		{"not hex", headers("m1", ts(0), "sha256=zz"), body, []string{secret}, ErrBadSignature},
		{"short signature", headers("m1", ts(0), "sha256=abcd"), body, []string{secret}, ErrBadSignature},
		{"missing id", headers("", ts(0), "sha256=00"), body, []string{secret}, ErrMissingHeader},
		{"id too long", ok(strings.Repeat("a", 129), ts(0)), body, []string{secret}, ErrMissingHeader},
		{"missing timestamp", headers("m1", "", "sha256=00"), body, []string{secret}, ErrMissingHeader},
		{"bad timestamp, bad signature", headers("m1", "yesterday", "sha256=00"), body, []string{secret}, ErrBadSignature},
		{"bad timestamp, valid signature", ok("m1", "yesterday"), body, []string{secret}, ErrStale},
		// The signature is checked first: a forged old message is a bad signature, not stale.
		{"stale and forged", headers("m1", ts(-time.Hour), Sign("wrong-secret-xx", "m1", ts(-time.Hour), body)), body, []string{secret}, ErrBadSignature},
		{"missing signature", headers("m1", ts(0), ""), body, []string{secret}, ErrMissingHeader},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Verify(tt.h, tt.body, tt.secrets, now); !errors.Is(got, tt.want) {
				t.Fatalf("Verify = %v, want %v", got, tt.want)
			}
		})
	}

	t.Run("missing type", func(t *testing.T) {
		h := ok("m1", ts(0))
		h.Del(HeaderMessageType)
		if got := Verify(h, body, []string{secret}, now); !errors.Is(got, ErrMissingHeader) {
			t.Fatalf("Verify = %v", got)
		}
	})
	t.Run("headers are case-insensitive", func(t *testing.T) {
		h := http.Header{}
		stamp := ts(0)
		for k, v := range map[string]string{
			"twitch-eventsub-message-id": "m1", "TWITCH-EVENTSUB-MESSAGE-TIMESTAMP": stamp,
			"Twitch-EventSub-Message-Signature": Sign(secret, "m1", stamp, body), "twitch-eventsub-message-type": "notification",
		} {
			h.Set(k, v) // Set canonicalises
		}
		if err := Verify(h, body, []string{secret}, now); err != nil {
			t.Fatal(err)
		}
	})
}

func TestParseEnvelope(t *testing.T) {
	raw := []byte(`{"subscription":{"id":"f1c2a387","status":"enabled","type":"channel.channel_points_custom_reward_redemption.add","version":"1","condition":{"broadcaster_user_id":"1337","reward_id":""},"transport":{"method":"webhook","callback":"https://example.com/webhooks/callback"},"created_at":"2019-11-16T10:11:12.634234626Z","cost":0},
	"event":{"id":"17fa2df1-ad76-4804-bfa5-a40ef63efe63","broadcaster_user_id":"1337","broadcaster_user_login":"cool_user","broadcaster_user_name":"Cool_User","user_id":"9001","user_login":"cooler_user","user_name":"Cooler_User","user_input":"pogchamp","status":"unfulfilled","reward":{"id":"92af127c-7326-4483-a52b-b0da0be61c01","title":"title","cost":100,"prompt":"reward prompt"},"redeemed_at":"2020-07-15T17:16:03.17106713Z"}}`)
	e, err := ParseEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	if e.Subscription.Type != TypeRedemptionAdd || e.Subscription.Condition.BroadcasterUserID != "1337" {
		t.Fatalf("subscription = %+v", e.Subscription)
	}
	var ev RedemptionEvent
	if err := func() error { var err error; ev, err = DecodeEvent[RedemptionEvent](e); return err }(); err != nil {
		t.Fatal(err)
	}
	if ev.Reward.Cost != 100 || ev.UserName != "Cooler_User" || ev.Status != RedemptionUnfulfilled || ev.RedeemedAt.IsZero() {
		t.Fatalf("event = %+v", ev)
	}

	var rev RevokeEvent
	if err := json.Unmarshal([]byte(`{"client_id":"c","user_id":"1","user_login":null,"user_name":null}`), &rev); err != nil || rev.UserID != "1" || rev.UserLogin != "" {
		t.Fatalf("revoke = %+v, %v", rev, err)
	}
}
