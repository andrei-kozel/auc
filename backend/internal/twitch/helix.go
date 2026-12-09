package twitch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"auc/backend/internal/twitch/eventsub"
)

// MaxIDsPerCall is Helix's limit of ids per redemptions call.
const MaxIDsPerCall = 50

// Reward is a custom reward as Helix returns it (the fields we use).
type Reward struct {
	ID                                string `json:"id"`
	BroadcasterID                     string `json:"broadcaster_id"`
	Title                             string `json:"title"`
	Prompt                            string `json:"prompt"`
	Cost                              int64  `json:"cost"`
	BackgroundColor                   string `json:"background_color"`
	IsEnabled                         bool   `json:"is_enabled"`
	IsUserInputRequired               bool   `json:"is_user_input_required"`
	IsPaused                          bool   `json:"is_paused"`
	IsInStock                         bool   `json:"is_in_stock"`
	ShouldRedemptionsSkipRequestQueue bool   `json:"should_redemptions_skip_request_queue"`
}

// RewardFields are the writable fields of a reward. nil pointers are left out of a PATCH.
// Create sends every non-nil field.
type RewardFields struct {
	Title                             *string `json:"title,omitempty"`
	Prompt                            *string `json:"prompt,omitempty"`
	Cost                              *int64  `json:"cost,omitempty"`
	BackgroundColor                   *string `json:"background_color,omitempty"`
	IsEnabled                         *bool   `json:"is_enabled,omitempty"`
	IsUserInputRequired               *bool   `json:"is_user_input_required,omitempty"`
	IsPaused                          *bool   `json:"is_paused,omitempty"`
	ShouldRedemptionsSkipRequestQueue *bool   `json:"should_redemptions_skip_request_queue,omitempty"`
	IsMaxPerStreamEnabled             *bool   `json:"is_max_per_stream_enabled,omitempty"`
	IsMaxPerUserPerStreamEnabled      *bool   `json:"is_max_per_user_per_stream_enabled,omitempty"`
	IsGlobalCooldownEnabled           *bool   `json:"is_global_cooldown_enabled,omitempty"`
}

// Ptr returns a pointer to v (for RewardFields).
func Ptr[T any](v T) *T { return &v }

// Redemption is a redemption as Helix returns it.
type Redemption struct {
	ID               string    `json:"id"`
	BroadcasterID    string    `json:"broadcaster_id"`
	BroadcasterLogin string    `json:"broadcaster_login"`
	BroadcasterName  string    `json:"broadcaster_name"`
	UserID           string    `json:"user_id"`
	UserLogin        string    `json:"user_login"`
	UserName         string    `json:"user_name"`
	UserInput        string    `json:"user_input"`
	Status           string    `json:"status"` // UNFULFILLED | FULFILLED | CANCELED
	RedeemedAt       time.Time `json:"redeemed_at"`
	Reward           struct {
		ID     string `json:"id"`
		Title  string `json:"title"`
		Prompt string `json:"prompt"`
		Cost   int64  `json:"cost"`
	} `json:"reward"`
}

// Event converts a Helix redemption to the EventSub event shape ingest takes (status lower
// case), for the backfill.
func (r Redemption) Event() eventsub.RedemptionEvent {
	return eventsub.RedemptionEvent{
		ID: r.ID, BroadcasterUserID: r.BroadcasterID, BroadcasterUserLogin: r.BroadcasterLogin,
		BroadcasterUserName: r.BroadcasterName, UserID: r.UserID, UserLogin: r.UserLogin,
		UserName: r.UserName, UserInput: r.UserInput, Status: strings.ToLower(r.Status),
		Reward:     eventsub.RewardRef{ID: r.Reward.ID, Title: r.Reward.Title, Cost: r.Reward.Cost, Prompt: r.Reward.Prompt},
		RedeemedAt: r.RedeemedAt,
	}
}

type dataResp[T any] struct {
	Data       []T `json:"data"`
	Pagination struct {
		Cursor string `json:"cursor"`
	} `json:"pagination"`
}

// User is a Helix client acting with one broadcaster's user token.
type User struct {
	c             *Client
	a             auth
	broadcasterID string
}

// ForConnection returns a user client that takes tokens from UserTokens. The broadcaster id
// is read from the token store on each call.
func (c *Client) ForConnection(connectionID string) *User {
	return &User{c: c, a: auth{connID: connectionID}}
}

// WithToken returns a user client for a token that is not stored (connect flow checks).
func (c *Client) WithToken(token, broadcasterID string) *User {
	return &User{c: c, a: auth{token: token}, broadcasterID: broadcasterID}
}

func (u *User) broadcaster(ctx context.Context) (string, error) {
	if u.broadcasterID != "" {
		return u.broadcasterID, nil
	}
	if u.c.cfg.Users == nil {
		return "", errors.New("twitch: no token source")
	}
	_, b, err := u.c.cfg.Users.AccessToken(ctx, u.a.connID)
	return b, err
}

// Moderator is a channel moderator as Get Moderators returns it.
type Moderator struct {
	UserID string `json:"user_id"`
	Login  string `json:"user_login"`
	Name   string `json:"user_name"`
}

const moderatorsPageSize = 100

// GetModerators lists the broadcaster's moderators in Twitch's order, at most max of them.
// truncated is true when Twitch has more than max, or when the pages run out (max/100 + 2 of
// them, Twitch answering short pages) with a cursor left: the list is partial then. Needs
// moderation:read (or channel:manage:moderators); a token without it answers ErrNeedsReauth.
// A max below 1 returns nothing (and truncated false) without calling Twitch.
func (u *User) GetModerators(ctx context.Context, max int) (mods []Moderator, truncated bool, err error) {
	if max < 1 {
		return nil, false, nil
	}
	b, err := u.broadcaster(ctx)
	if err != nil {
		return nil, false, err
	}
	after := ""
	for range max/moderatorsPageSize + 2 {
		q := url.Values{"broadcaster_id": {b}, "first": {strconv.Itoa(moderatorsPageSize)}}
		if after != "" {
			q.Set("after", after)
		}
		var out dataResp[Moderator]
		if _, err := u.c.helix(ctx, u.a, helixReq{endpoint: "moderators", method: http.MethodGet,
			path: "/moderation/moderators", query: q}, &out); err != nil {
			return nil, false, err
		}
		mods = append(mods, out.Data...)
		if len(mods) > max {
			return mods[:max], true, nil
		}
		if out.Pagination.Cursor == "" || len(out.Data) == 0 {
			return mods, false, nil
		}
		after = out.Pagination.Cursor
	}
	return mods, true, nil // a cursor is left: Twitch has more than we read
}

// GetCustomRewards lists the channel's custom rewards (all, or only those this client may
// manage). A channel that is not Affiliate/Partner answers ErrNotAffiliate.
func (u *User) GetCustomRewards(ctx context.Context, onlyManageable bool) ([]Reward, error) {
	b, err := u.broadcaster(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{"broadcaster_id": {b}}
	if onlyManageable {
		q.Set("only_manageable_rewards", "true")
	}
	var out dataResp[Reward]
	_, err = u.c.helix(ctx, u.a, helixReq{endpoint: "custom_rewards", method: http.MethodGet,
		path: "/channel_points/custom_rewards", query: q, forbidden: ErrNotAffiliate}, &out)
	return out.Data, err
}

// CreateCustomReward creates a reward. Title and Cost are required.
func (u *User) CreateCustomReward(ctx context.Context, f RewardFields) (Reward, error) {
	b, err := u.broadcaster(ctx)
	if err != nil {
		return Reward{}, err
	}
	var out dataResp[Reward]
	_, err = u.c.helix(ctx, u.a, helixReq{endpoint: "custom_rewards_create", method: http.MethodPost,
		path: "/channel_points/custom_rewards", query: url.Values{"broadcaster_id": {b}}, body: f}, &out)
	if err != nil {
		return Reward{}, err
	}
	if len(out.Data) == 0 {
		return Reward{}, fmt.Errorf("%w: empty create response", ErrUnavailable)
	}
	return out.Data[0], nil
}

// UpdateCustomReward PATCHes a reward. ErrNotManageable when another client created it,
// ErrNotFound when it is gone.
func (u *User) UpdateCustomReward(ctx context.Context, rewardID string, f RewardFields) (Reward, error) {
	b, err := u.broadcaster(ctx)
	if err != nil {
		return Reward{}, err
	}
	var out dataResp[Reward]
	_, err = u.c.helix(ctx, u.a, helixReq{endpoint: "custom_rewards_update", method: http.MethodPatch,
		path: "/channel_points/custom_rewards", query: url.Values{"broadcaster_id": {b}, "id": {rewardID}}, body: f}, &out)
	if err != nil {
		return Reward{}, err
	}
	if len(out.Data) == 0 {
		return Reward{}, fmt.Errorf("%w: empty update response", ErrUnavailable)
	}
	return out.Data[0], nil
}

// DeleteCustomReward deletes a reward. Twitch then marks its UNFULFILLED redemptions
// FULFILLED. ErrNotFound when it is already gone.
func (u *User) DeleteCustomReward(ctx context.Context, rewardID string) error {
	b, err := u.broadcaster(ctx)
	if err != nil {
		return err
	}
	_, err = u.c.helix(ctx, u.a, helixReq{endpoint: "custom_rewards_delete", method: http.MethodDelete,
		path: "/channel_points/custom_rewards", query: url.Values{"broadcaster_id": {b}, "id": {rewardID}}}, nil)
	return err
}

// ListRedemptions returns one page (≤ 50) of a reward's redemptions with status
// (UNFULFILLED, FULFILLED or CANCELED), oldest first, and the cursor of the next page ("" at
// the end).
func (u *User) ListRedemptions(ctx context.Context, rewardID, status, after string) ([]Redemption, string, error) {
	b, err := u.broadcaster(ctx)
	if err != nil {
		return nil, "", err
	}
	q := url.Values{"broadcaster_id": {b}, "reward_id": {rewardID}, "status": {status}, "sort": {"OLDEST"}, "first": {"50"}}
	if after != "" {
		q.Set("after", after)
	}
	var out dataResp[Redemption]
	_, err = u.c.helix(ctx, u.a, helixReq{endpoint: "redemptions", method: http.MethodGet,
		path: "/channel_points/custom_rewards/redemptions", query: q}, &out)
	return out.Data, out.Pagination.Cursor, err
}

// GetRedemptions returns the given redemptions (1..50 ids) of one reward.
func (u *User) GetRedemptions(ctx context.Context, rewardID string, ids []string) ([]Redemption, error) {
	if len(ids) == 0 || len(ids) > MaxIDsPerCall {
		return nil, fmt.Errorf("twitch: %d ids (1..%d)", len(ids), MaxIDsPerCall)
	}
	b, err := u.broadcaster(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{"broadcaster_id": {b}, "reward_id": {rewardID}, "id": ids}
	var out dataResp[Redemption]
	_, err = u.c.helix(ctx, u.a, helixReq{endpoint: "redemptions", method: http.MethodGet,
		path: "/channel_points/custom_rewards/redemptions", query: q}, &out)
	return out.Data, err
}

// UpdateRedemptionStatus sets status (FULFILLED or CANCELED) on 1..50 UNFULFILLED
// redemptions of one reward and returns those Twitch changed.
func (u *User) UpdateRedemptionStatus(ctx context.Context, rewardID string, ids []string, status string) ([]Redemption, error) {
	if len(ids) == 0 || len(ids) > MaxIDsPerCall {
		return nil, fmt.Errorf("twitch: %d ids (1..%d)", len(ids), MaxIDsPerCall)
	}
	if status != StatusFulfilled && status != StatusCanceled {
		return nil, fmt.Errorf("twitch: bad redemption status %q", status)
	}
	b, err := u.broadcaster(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{"broadcaster_id": {b}, "reward_id": {rewardID}, "id": ids}
	var out dataResp[Redemption]
	_, err = u.c.helix(ctx, u.a, helixReq{endpoint: "redemptions_update", method: http.MethodPatch,
		path: "/channel_points/custom_rewards/redemptions", query: q, body: map[string]string{"status": status}}, &out)
	return out.Data, err
}

// ---------------------------------------------------------------------------------------
// EventSub (app access token)

// CreateSubscription creates a webhook subscription. A duplicate returns the existing
// subscription's id with ErrConflict (the id is taken from Twitch's message when it holds
// one, else looked up).
func (c *Client) CreateSubscription(ctx context.Context, typ, version string, cond eventsub.Condition, callback, secret string) (eventsub.Subscription, error) {
	body := map[string]any{
		"type": typ, "version": version, "condition": cond,
		"transport": eventsub.Transport{Method: "webhook", Callback: callback, Secret: secret},
	}
	var out dataResp[eventsub.Subscription]
	_, err := c.helix(ctx, auth{app: true}, helixReq{endpoint: "eventsub_create", method: http.MethodPost,
		path: "/eventsub/subscriptions", body: body}, &out)
	if errors.Is(err, ErrConflict) {
		if id := uuidPattern.FindString(Message(err)); id != "" {
			return eventsub.Subscription{ID: id, Type: typ, Version: version, Condition: cond}, err
		}
		subs, lerr := c.ListSubscriptions(ctx, SubscriptionFilter{Type: typ})
		if lerr != nil {
			return eventsub.Subscription{}, lerr
		}
		for _, s := range subs {
			// Twitch keeps failed and revoked subscriptions listed: only a live one of this
			// version is the duplicate.
			if s.Condition.BroadcasterUserID == cond.BroadcasterUserID && s.Condition.ClientID == cond.ClientID &&
				s.Condition.RewardID == cond.RewardID && s.Transport.Callback == callback && s.Version == version &&
				(s.Status == eventsub.StatusEnabled || s.Status == eventsub.StatusVerificationPending) {
				return s, err
			}
		}
		return eventsub.Subscription{}, err
	}
	if err != nil {
		return eventsub.Subscription{}, err
	}
	if len(out.Data) == 0 {
		return eventsub.Subscription{}, fmt.Errorf("%w: empty subscription response", ErrUnavailable)
	}
	return out.Data[0], nil
}

var uuidPattern = regexp.MustCompile(`[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}`)

// SubscriptionFilter selects subscriptions; Twitch accepts at most one of the fields.
type SubscriptionFilter struct {
	Status string
	Type   string
	UserID string
}

// ListSubscriptions lists the app's subscriptions (all pages).
func (c *Client) ListSubscriptions(ctx context.Context, f SubscriptionFilter) ([]eventsub.Subscription, error) {
	var all []eventsub.Subscription
	after := ""
	for range 1000 {
		q := url.Values{}
		switch {
		case f.Status != "":
			q.Set("status", f.Status)
		case f.Type != "":
			q.Set("type", f.Type)
		case f.UserID != "":
			q.Set("user_id", f.UserID)
		}
		if after != "" {
			q.Set("after", after)
		}
		var out dataResp[eventsub.Subscription]
		if _, err := c.helix(ctx, auth{app: true}, helixReq{endpoint: "eventsub_list", method: http.MethodGet,
			path: "/eventsub/subscriptions", query: q}, &out); err != nil {
			return nil, err
		}
		all = append(all, out.Data...)
		if out.Pagination.Cursor == "" || len(out.Data) == 0 {
			return all, nil
		}
		after = out.Pagination.Cursor
	}
	return all, nil
}

// DeleteSubscription deletes a subscription; a missing one is not an error.
func (c *Client) DeleteSubscription(ctx context.Context, id string) error {
	_, err := c.helix(ctx, auth{app: true}, helixReq{endpoint: "eventsub_delete", method: http.MethodDelete,
		path: "/eventsub/subscriptions", query: url.Values{"id": {id}}}, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
