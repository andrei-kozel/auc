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

// Verify errors. The checks run in this order, so the error says what was established:
//   - ErrMissingHeader: a required header is absent or malformed (400). Not authenticated.
//   - ErrBadSignature: no secret matches (403). Not authenticated.
//   - ErrStale: the signature is valid (the message is Twitch's) but its timestamp is outside
//     the replay window (403). Count it as a replay or clock problem, not as an attack: it
//     must not trip a per-IP failure limiter, or Twitch's own deliveries after an outage or
//     with clock drift would block that IP.
var (
	ErrMissingHeader = errors.New("eventsub: missing or malformed header")
	ErrBadSignature  = errors.New("eventsub: bad signature")
	ErrStale         = errors.New("eventsub: message timestamp outside the replay window")
)

// Verify checks a webhook request: the four required headers are present (message id
// 1..MaxMessageIDLen bytes), the signature matches one of secrets (the first secret signs new
// subscriptions, every one verifies, so rotation works; constant-time comparison), and only
// then that the timestamp is within [now-MaxAge, now+MaxSkew]. body is the raw request body.
func Verify(h http.Header, body []byte, secrets []string, now time.Time) error {
	id := h.Get(HeaderMessageID)
	ts := h.Get(HeaderMessageTimestamp)
	sig := h.Get(HeaderMessageSignature)
	if id == "" || len(id) > MaxMessageIDLen || ts == "" || sig == "" || h.Get(HeaderMessageType) == "" {
		return ErrMissingHeader
	}
	if !signedBy(sig, secrets, id, ts, body) {
		return ErrBadSignature
	}
	at, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil || at.Before(now.Add(-MaxAge)) || at.After(now.Add(MaxSkew)) {
		return ErrStale // authentic, but not a timestamp we accept
	}
	return nil
}

func signedBy(sig string, secrets []string, id, ts string, body []byte) bool {
	hexSig, ok := strings.CutPrefix(sig, "sha256=")
	if !ok || len(hexSig) != sha256.Size*2 {
		return false
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	for _, s := range secrets {
		if s != "" && hmac.Equal(got, mac(s, id, ts, body)) {
			return true
		}
	}
	return false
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
