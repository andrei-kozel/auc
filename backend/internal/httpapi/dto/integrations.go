package dto

import "time"

// Integrations: the streamer's connections to providers and the Twitch reward set
// (docs/architecture/m3-design.md §5, §7.2). Account audience: only the streamer sees them.

// Integration statuses.
const (
	IntegrationActive       = "active"       // tokens valid, subscriptions enabled, listening
	IntegrationPaused       = "paused"       // listening switched off; rewards hidden
	IntegrationReconnecting = "reconnecting" // setting up, resubscribing, or Twitch failing transiently
	IntegrationError        = "error"        // persistent failure, see ErrorCode
	IntegrationNeedsReauth  = "needs_reauth" // token revoked or invalid, or scopes missing
)

// ProviderTwitch is the provider of Twitch channel points.
const ProviderTwitch = "twitch"

// Integration is one provider connection. A provider that is not connected has only
// Provider, Connected=false, Listening and Version.
type Integration struct {
	Provider    string     `json:"provider"` // twitch
	Connected   bool       `json:"connected"`
	Status      string     `json:"status,omitempty"`    // active|paused|reconnecting|error|needs_reauth
	ErrorCode   string     `json:"errorCode,omitempty"` // see m3-design §5.3
	Login       string     `json:"login,omitempty"`     // the channel login
	Listening   bool       `json:"listening"`
	Version     int        `json:"version"`
	Unsettled   int        `json:"unsettled"` // open redemptions of ended auctions
	ConnectedAt *time.Time `json:"connectedAt,omitempty"`
}

// IntegrationList is GET /api/v1/integrations: always one twitch item.
type IntegrationList struct {
	Items []Integration `json:"items"`
}

// ListeningRequest is PUT /api/v1/integrations/twitch/listening.
type ListeningRequest struct {
	Listening bool `json:"listening"`
}

// Twitch reward states.
const (
	RewardPending  = "pending"  // not yet applied on Twitch
	RewardOK       = "ok"       // matches Twitch
	RewardError    = "error"    // Twitch refused it, see ErrorCode
	RewardMissing  = "missing"  // deleted on Twitch; Save recreates it
	RewardRetiring = "retiring" // removed from the set, disabled until its redemptions are settled
)

// TwitchRewards is the reward set (GET/PUT /api/v1/integrations/twitch/rewards).
type TwitchRewards struct {
	Version       int            `json:"version"`
	Prefix        string         `json:"prefix"`
	InputRequired bool           `json:"inputRequired"`
	Prompt        string         `json:"prompt"`
	BindToTimer   bool           `json:"bindToTimer"`
	Rewards       []TwitchReward `json:"rewards"`
}

// TwitchReward is one reward of the set as last applied to Twitch.
type TwitchReward struct {
	Cost      int64  `json:"cost"`
	Color     string `json:"color"` // #RRGGBB
	Title     string `json:"title"`
	State     string `json:"state"` // pending|ok|error|missing|retiring
	ErrorCode string `json:"errorCode,omitempty"`
	Enabled   bool   `json:"enabled"` // as last seen on Twitch
	Paused    bool   `json:"paused"`
}

// TwitchRewardsWrite is the body of PUT /api/v1/integrations/twitch/rewards. Version is the
// version the client read; a stale one is a 409 conflict with the current one in Seq.
type TwitchRewardsWrite struct {
	Version       int                `json:"version"`
	Prefix        string             `json:"prefix"`
	InputRequired bool               `json:"inputRequired"`
	Prompt        string             `json:"prompt"`
	BindToTimer   bool               `json:"bindToTimer"`
	Rewards       []TwitchRewardSpec `json:"rewards"` // 1..20, order = position
}

// TwitchRewardSpec is one reward of a TwitchRewardsWrite.
type TwitchRewardSpec struct {
	Cost  int64  `json:"cost"`  // 1..10⁹, distinct
	Color string `json:"color"` // #RRGGBB
}
