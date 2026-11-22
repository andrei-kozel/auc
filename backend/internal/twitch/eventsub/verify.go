package eventsub

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Replay window (m3-design §6.1): older than MaxAge or further than MaxSkew in the future
// is stale.
const (
	MaxAge  = 10 * time.Minute
	MaxSkew = time.Minute
	// MaxMessageIDLen bounds the message id header (it keys the duplicate LRU).
	MaxMessageIDLen = 128
)

// Verify errors. The receiver answers ErrMissingHeader with 400 and the others with 403; all
// three count as failed verifications for the per-IP failure limiter.
var (
	ErrMissingHeader = errors.New("eventsub: missing or malformed header")
	ErrStale         = errors.New("eventsub: message timestamp outside the replay window")
	ErrBadSignature  = errors.New("eventsub: bad signature")
)

// Verify checks a webhook request: the four required headers are present (message id
// 1..MaxMessageIDLen bytes), the timestamp is within [now-MaxAge, now+MaxSkew], and the
// signature matches one of secrets (the first secret signs new subscriptions, every one
// verifies, so rotation works). Comparison is constant time. body is the raw request body.
func Verify(h http.Header, body []byte, secrets []string, now time.Time) error {
	id := h.Get(HeaderMessageID)
	ts := h.Get(HeaderMessageTimestamp)
	sig := h.Get(HeaderMessageSignature)
	if id == "" || len(id) > MaxMessageIDLen || ts == "" || sig == "" || h.Get(HeaderMessageType) == "" {
		return ErrMissingHeader
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ErrMissingHeader
	}
	if at.Before(now.Add(-MaxAge)) || at.After(now.Add(MaxSkew)) {
		return ErrStale
	}
	hexSig, ok := strings.CutPrefix(sig, "sha256=")
	if !ok {
		return ErrBadSignature
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil || len(got) != sha256.Size {
		return ErrBadSignature
	}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		if hmac.Equal(got, mac(s, id, ts, body)) {
			return nil
		}
	}
	return ErrBadSignature
}

// Sign returns the signature header value Twitch would send ("sha256=<hex>"). Used by the
// fake Twitch and by tests.
func Sign(secret, messageID, timestamp string, body []byte) string {
	return "sha256=" + hex.EncodeToString(mac(secret, messageID, timestamp, body))
}

func mac(secret, id, ts string, body []byte) []byte {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(id))
	m.Write([]byte(ts))
	m.Write(body)
	return m.Sum(nil)
}
