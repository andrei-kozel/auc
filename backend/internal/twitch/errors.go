// Package twitch is the Helix and OAuth client (m3-design §5.6): rate-limit aware, with an
// app token source and per-connection user tokens, and a typed error per outcome callers act
// on. It never logs tokens, codes or query strings.
package twitch

import (
	"errors"
	"fmt"
	"time"
)

// Typed errors (m3-design §5.6). Match with errors.Is / errors.As.
var (
	// ErrNeedsReauth: the user token is revoked or invalid and could not be refreshed; the
	// connection is now needs_reauth.
	ErrNeedsReauth = errors.New("twitch: authorization needed")
	// ErrNotAffiliate: 403 on a channel-points call because the channel is not Affiliate or
	// Partner.
	ErrNotAffiliate = errors.New("twitch: channel is not affiliate or partner")
	// ErrNotManageable: 403 because another client created the reward (only the creating
	// client may update it or its redemptions).
	ErrNotManageable = errors.New("twitch: reward not manageable by this client")
	// ErrNotFound: 404 (reward or subscription gone).
	ErrNotFound = errors.New("twitch: not found")
	// ErrUnavailable: 5xx, timeout or network failure; retry later.
	ErrUnavailable = errors.New("twitch: unavailable")
	// ErrConflict: 409 (a subscription that already exists).
	ErrConflict = errors.New("twitch: conflict")
)

// RateLimited is returned when a bucket is empty for longer than the client waits (10 s).
// Jobs snooze until Reset.
type RateLimited struct{ Reset time.Time }

func (e *RateLimited) Error() string {
	return fmt.Sprintf("twitch: rate limited until %s", e.Reset.UTC().Format(time.RFC3339))
}

// Rejected is any other 4xx. Message is Twitch's text: log it, never show it to users.
type Rejected struct {
	Status  int
	Message string
}

func (e *Rejected) Error() string {
	return fmt.Sprintf("twitch: rejected (%d): %s", e.Status, e.Message)
}

// Redemption statuses as Helix sends and accepts them.
const (
	StatusUnfulfilled = "UNFULFILLED"
	StatusFulfilled   = "FULFILLED"
	StatusCanceled    = "CANCELED"
)
