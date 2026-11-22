// Package integrations owns the streamer's Twitch channel-points connection (m3-design §5):
// connect and disconnect, encrypted tokens, EventSub subscriptions, the reward set and its
// binding to the auction timer, status and reconcile, the River workers that do this work and
// the HTTP handlers of /api/v1/integrations.
//
// Wiring (engineer B, internal/app): New → SetIngest(ingest service) → SetJobs(River client)
// → go Run(ctx); register Collectors; AddWorkers + PeriodicJobs in the worker's River client
// (queue QueueTwitch); mount Handler's methods (§7.1); pass the Service as Events and
// Directory to the webhook receiver and Redemptions() to redemptions.apply; wire
// engine.Options.OnAuctionOpen to SetOpen.
package integrations

import (
	"context"

	"auc/backend/internal/twitch/eventsub"
)

// Provider names (integration_connections.provider).
const ProviderTwitch = "twitch"

// Connection statuses (integration_connections.status, m3-design §5.3).
const (
	StatusActive       = "active"
	StatusPaused       = "paused"
	StatusReconnecting = "reconnecting"
	StatusError        = "error"
	StatusNeedsReauth  = "needs_reauth"
)

// Connection is what the webhook receiver and ingest need to know about a connection.
type Connection struct {
	ID            string // integration_connections.id; the integration actor id
	StreamerID    string
	BroadcasterID string // Twitch user id of the channel
	Status        string
	Listening     bool
}

// Events receives the EventSub messages that concern connections rather than payments
// (m3-design §6.1). Errors are database errors: the receiver answers 500 and Twitch resends.
type Events interface {
	// Verified marks a subscription enabled after its challenge was answered. Unknown ids
	// are not an error (the challenge can arrive before the create call has returned).
	Verified(ctx context.Context, subscriptionID string) error
	// Revoked handles a revocation message (sub.Status is the reason).
	Revoked(ctx context.Context, sub eventsub.Subscription) error
	// RewardUpdated adopts a Twitch-side change of one of our rewards.
	RewardUpdated(ctx context.Context, ev eventsub.RewardEvent) error
	// RewardRemoved marks one of our rewards deleted on Twitch.
	RewardRemoved(ctx context.Context, ev eventsub.RewardEvent) error
	// AuthorizationRevoked handles user.authorization.revoke for our client id.
	AuthorizationRevoked(ctx context.Context, ev eventsub.RevokeEvent) error
}

// Directory resolves webhook events to connections.
type Directory interface {
	// ByBroadcaster returns the connection of a Twitch channel (cached 30 s); ok is false
	// when no streamer has connected it.
	ByBroadcaster(ctx context.Context, broadcasterID string) (c Connection, ok bool, err error)
	// OwnsReward reports whether rewardID is one of the connection's rewards (any state,
	// including retiring).
	OwnsReward(ctx context.Context, connectionID, rewardID string) (bool, error)
}

// Redemptions changes and reads redemption statuses at Twitch with the connection's user
// token (implemented by the Twitch client; m3-design §6.6). Statuses in both directions are
// the inbox values "fulfilled" | "canceled" | "unfulfilled" (lower case). ids: 1..50.
//
// Errors: twitch.ErrNeedsReauth, twitch.ErrNotFound (the reward was deleted),
// twitch.ErrNotManageable (403), twitch.ErrUnavailable, *twitch.RateLimited,
// *twitch.Rejected.
type Redemptions interface {
	// UpdateRedemptionStatus sets status ("fulfilled" | "canceled") on UNFULFILLED
	// redemptions of one reward. The map holds the ids Twitch changed → their new status;
	// ids Twitch left unchanged (already settled) are absent.
	UpdateRedemptionStatus(ctx context.Context, connectionID, rewardID string, ids []string, status string) (map[string]string, error)
	// GetRedemptions returns the current status of the given redemptions of one reward;
	// unknown ids are absent.
	GetRedemptions(ctx context.Context, connectionID, rewardID string, ids []string) (map[string]string, error)
}

// Ingest is what this package needs from ingest.Service (engineer B). Declared here so that
// ingest may import this package without a cycle.
type Ingest interface {
	// Insert stores one redemption idempotently and schedules its delivery (§6.2). Used by
	// the backfill after a resubscribe.
	Insert(ctx context.Context, conn Connection, ev eventsub.RedemptionEvent, raw []byte) (inserted bool, err error)
	// OpenCount counts the connection's inbox rows still UNFULFILLED at Twitch
	// (redemption_status = 'unfulfilled', whatever their state or status_wanted: a refund
	// that is wanted but not yet applied still counts), for one reward or, with rewardID "",
	// for all. Deleting a reward with such rows would make Twitch fulfil them.
	OpenCount(ctx context.Context, connectionID, rewardID string) (int, error)
}
