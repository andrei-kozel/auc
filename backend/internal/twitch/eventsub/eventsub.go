// Package eventsub holds the Twitch EventSub webhook message and event types we use and
// Verify, the signature and replay check (m3-design §5, §6.1). It is pure: no I/O.
//
// Facts used (dev.twitch.tv/docs/eventsub/handling-webhook-events, checked 2026-11-22): the
// signature is HMAC-SHA256 over message id + timestamp header + raw body, sent as
// "sha256=<hex>"; a resend keeps the message id; reject messages older than 10 minutes.
package eventsub

import (
	"encoding/json"
	"time"
)

// Webhook request headers (canonical form; http.Header lookups are case-insensitive).
const (
	HeaderMessageID           = "Twitch-Eventsub-Message-Id"
	HeaderMessageRetry        = "Twitch-Eventsub-Message-Retry"
	HeaderMessageType         = "Twitch-Eventsub-Message-Type"
	HeaderMessageSignature    = "Twitch-Eventsub-Message-Signature"
	HeaderMessageTimestamp    = "Twitch-Eventsub-Message-Timestamp"
	HeaderSubscriptionType    = "Twitch-Eventsub-Subscription-Type"
	HeaderSubscriptionVersion = "Twitch-Eventsub-Subscription-Version"
)

// Message types (HeaderMessageType).
const (
	MessageVerification = "webhook_callback_verification"
	MessageNotification = "notification"
	MessageRevocation   = "revocation"
)

// Subscription types we create. All are version "1".
const (
	TypeRedemptionAdd       = "channel.channel_points_custom_reward_redemption.add"
	TypeRedemptionUpdate    = "channel.channel_points_custom_reward_redemption.update"
	TypeRewardUpdate        = "channel.channel_points_custom_reward.update"
	TypeRewardRemove        = "channel.channel_points_custom_reward.remove"
	TypeAuthorizationRevoke = "user.authorization.revoke"
	Version1                = "1"
)

// ConnectionTypes are the four subscriptions every connected streamer has (§5.3).
var ConnectionTypes = []string{TypeRedemptionAdd, TypeRedemptionUpdate, TypeRewardUpdate, TypeRewardRemove}

// Subscription statuses Twitch reports that we act on. Revocation reasons arrive as the
// status of the revoked subscription.
const (
	StatusEnabled              = "enabled"
	StatusVerificationPending  = "webhook_callback_verification_pending"
	StatusVerificationFailed   = "webhook_callback_verification_failed"
	StatusNotificationFailures = "notification_failures_exceeded"
	StatusAuthorizationRevoked = "authorization_revoked"
	StatusModeratorRemoved     = "moderator_removed"
	StatusUserRemoved          = "user_removed"
	StatusVersionRemoved       = "version_removed"
)

// Redemption statuses as EventSub sends them (lower case; Helix uses upper case).
const (
	RedemptionUnfulfilled = "unfulfilled"
	RedemptionFulfilled   = "fulfilled"
	RedemptionCanceled    = "canceled"
	RedemptionUnknown     = "unknown"
)

// Subscription is an EventSub subscription as Twitch returns it (Helix and webhook bodies).
type Subscription struct {
	ID        string    `json:"id"`
	Status    string    `json:"status"`
	Type      string    `json:"type"`
	Version   string    `json:"version"`
	Cost      int       `json:"cost"`
	Condition Condition `json:"condition"`
	Transport Transport `json:"transport"`
	CreatedAt time.Time `json:"created_at"`
}

// Condition is the union of the conditions of the types we use.
type Condition struct {
	BroadcasterUserID string `json:"broadcaster_user_id,omitempty"`
	RewardID          string `json:"reward_id,omitempty"`
	ClientID          string `json:"client_id,omitempty"`
}

// Transport is the webhook transport. Secret is only ever sent, never returned.
type Transport struct {
	Method   string `json:"method"`
	Callback string `json:"callback,omitempty"`
	Secret   string `json:"secret,omitempty"`
}

// Envelope is the JSON body of every webhook message. Event is set for notifications,
// Challenge for webhook_callback_verification; a revocation has only Subscription.
type Envelope struct {
	Subscription Subscription    `json:"subscription"`
	Event        json.RawMessage `json:"event,omitempty"`
	Challenge    string          `json:"challenge,omitempty"`
}

// ParseEnvelope decodes a webhook body (after Verify).
func ParseEnvelope(body []byte) (Envelope, error) {
	var e Envelope
	err := json.Unmarshal(body, &e)
	return e, err
}

// RewardRef is the reward as embedded in a redemption event. Cost is the cost at
// redemption time: the amount the viewer paid.
type RewardRef struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Cost   int64  `json:"cost"`
	Prompt string `json:"prompt"`
}

// RedemptionEvent is the event of channel.channel_points_custom_reward_redemption.add and
// .update. Status is one of the Redemption* constants.
type RedemptionEvent struct {
	ID                   string    `json:"id"`
	BroadcasterUserID    string    `json:"broadcaster_user_id"`
	BroadcasterUserLogin string    `json:"broadcaster_user_login"`
	BroadcasterUserName  string    `json:"broadcaster_user_name"`
	UserID               string    `json:"user_id"`
	UserLogin            string    `json:"user_login"`
	UserName             string    `json:"user_name"`
	UserInput            string    `json:"user_input"`
	Status               string    `json:"status"`
	Reward               RewardRef `json:"reward"`
	RedeemedAt           time.Time `json:"redeemed_at"`
}

// MaxPerStream is the "max per stream" setting of a reward.
type MaxPerStream struct {
	IsEnabled bool  `json:"is_enabled"`
	Value     int64 `json:"value"`
}

// GlobalCooldown is the cooldown setting of a reward.
type GlobalCooldown struct {
	IsEnabled bool  `json:"is_enabled"`
	Seconds   int64 `json:"seconds"`
}

// RewardEvent is the event of channel.channel_points_custom_reward.update and .remove (the
// reward as it is on Twitch after the change). Only the fields we read are decoded.
type RewardEvent struct {
	ID                                string         `json:"id"`
	BroadcasterUserID                 string         `json:"broadcaster_user_id"`
	BroadcasterUserLogin              string         `json:"broadcaster_user_login"`
	BroadcasterUserName               string         `json:"broadcaster_user_name"`
	IsEnabled                         bool           `json:"is_enabled"`
	IsPaused                          bool           `json:"is_paused"`
	IsInStock                         bool           `json:"is_in_stock"`
	Title                             string         `json:"title"`
	Cost                              int64          `json:"cost"`
	Prompt                            string         `json:"prompt"`
	IsUserInputRequired               bool           `json:"is_user_input_required"`
	ShouldRedemptionsSkipRequestQueue bool           `json:"should_redemptions_skip_request_queue"`
	BackgroundColor                   string         `json:"background_color"`
	MaxPerStream                      MaxPerStream   `json:"max_per_stream"`
	MaxPerUserPerStream               MaxPerStream   `json:"max_per_user_per_stream"`
	GlobalCooldown                    GlobalCooldown `json:"global_cooldown"`
}

// RevokeEvent is the event of user.authorization.revoke. UserLogin and UserName are null in
// Twitch's payload when the user was deleted; they decode to "".
type RevokeEvent struct {
	ClientID  string `json:"client_id"`
	UserID    string `json:"user_id"`
	UserLogin string `json:"user_login"`
	UserName  string `json:"user_name"`
}

// DecodeEvent decodes an envelope's event into one of the event types.
func DecodeEvent[T RedemptionEvent | RewardEvent | RevokeEvent](e Envelope) (T, error) {
	var v T
	err := json.Unmarshal(e.Event, &v)
	return v, err
}
