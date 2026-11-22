package twitchtest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"auc/backend/internal/twitch/eventsub"
)

// post sends one signed webhook message and logs it. It returns the status and body.
func (f *Fake) post(sub Subscription, msgType, messageID string, body []byte) (int, []byte) {
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	req, err := http.NewRequest(http.MethodPost, sub.Transport.Callback, bytes.NewReader(body))
	if err != nil {
		f.logDelivery(Delivery{MessageID: messageID, Type: msgType, SubType: sub.Type, Error: err.Error()})
		return 0, nil
	}
	h := req.Header
	h.Set("Content-Type", "application/json")
	h.Set(eventsub.HeaderMessageID, messageID)
	h.Set(eventsub.HeaderMessageRetry, "0")
	h.Set(eventsub.HeaderMessageType, msgType)
	h.Set(eventsub.HeaderMessageTimestamp, ts)
	h.Set(eventsub.HeaderMessageSignature, eventsub.Sign(sub.Secret, messageID, ts, body))
	h.Set(eventsub.HeaderSubscriptionType, sub.Type)
	h.Set(eventsub.HeaderSubscriptionVersion, sub.Version)
	resp, err := f.hc.Do(req)
	if err != nil {
		f.logDelivery(Delivery{MessageID: messageID, Type: msgType, SubType: sub.Type, Error: err.Error()})
		return 0, nil
	}
	defer resp.Body.Close()
	rb, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	f.logDelivery(Delivery{MessageID: messageID, Type: msgType, SubType: sub.Type, Status: resp.StatusCode})
	return resp.StatusCode, rb
}

func (f *Fake) logDelivery(d Delivery) {
	d.At = time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deliveries = append(f.deliveries, d)
	if len(f.deliveries) > 5000 {
		f.deliveries = append([]Delivery(nil), f.deliveries[len(f.deliveries)-4000:]...)
	}
}

// sendChallenge verifies a new subscription asynchronously, as Twitch does: enabled when the
// callback answers 2xx with exactly the challenge, else webhook_callback_verification_failed.
func (f *Fake) sendChallenge(sub Subscription) {
	f.wg.Go(func() {
		challenge := randHex()
		body, _ := json.Marshal(map[string]any{"challenge": challenge, "subscription": sub.Subscription})
		status, rb := f.post(sub, eventsub.MessageVerification, newUUID(), body)
		f.mu.Lock()
		defer f.mu.Unlock()
		s := f.subs[sub.ID]
		if s == nil || s.Status != eventsub.StatusVerificationPending {
			return
		}
		if status >= 200 && status < 300 && string(rb) == challenge {
			s.Status = eventsub.StatusEnabled
		} else {
			s.Status = eventsub.StatusVerificationFailed
		}
	})
}

// matchingLocked returns the enabled subscriptions of typ for a broadcaster (or, for
// user.authorization.revoke, for our client id).
func (f *Fake) matchingLocked(typ, broadcasterID, rewardID string) []Subscription {
	var out []Subscription
	for _, id := range f.subOrder {
		s := f.subs[id]
		if s == nil || s.Type != typ || s.Status != eventsub.StatusEnabled {
			continue
		}
		if typ == eventsub.TypeAuthorizationRevoke {
			if s.Condition.ClientID == f.ClientID {
				out = append(out, *s)
			}
			continue
		}
		if s.Condition.BroadcasterUserID == broadcasterID && (s.Condition.RewardID == "" || s.Condition.RewardID == rewardID) {
			out = append(out, *s)
		}
	}
	return out
}

// notify sends a notification of typ to every matching subscription, asynchronously. It
// returns the message ids used.
func (f *Fake) notify(typ, broadcasterID, rewardID string, event any) []string {
	f.mu.Lock()
	subs := f.matchingLocked(typ, broadcasterID, rewardID)
	f.mu.Unlock()
	var ids []string
	for _, s := range subs {
		id := newUUID()
		ids = append(ids, id)
		body, _ := json.Marshal(map[string]any{"subscription": s.Subscription, "event": event})
		if typ == eventsub.TypeRedemptionAdd {
			if ev, ok := event.(eventsub.RedemptionEvent); ok {
				f.mu.Lock()
				f.lastMsg[ev.ID] = sentMessage{sub: s, messageID: id, body: body}
				f.mu.Unlock()
			}
		}
		f.wg.Go(func() { f.post(s, eventsub.MessageNotification, id, body) })
	}
	return ids
}

// revokeSubsLocked marks subscriptions revoked with reason and returns them (removed from
// the list, as Twitch does after a revocation message).
func (f *Fake) revokeSubsLocked(match func(*Subscription) bool, reason string) []Subscription {
	var out []Subscription
	for _, id := range f.subOrder {
		s := f.subs[id]
		if s == nil || !match(s) {
			continue
		}
		s.Status = reason
		out = append(out, *s)
		delete(f.subs, id)
	}
	var keep []string
	for _, id := range f.subOrder {
		if _, ok := f.subs[id]; ok {
			keep = append(keep, id)
		}
	}
	f.subOrder = keep
	return out
}

func (f *Fake) sendRevocations(subs []Subscription) {
	for _, s := range subs {
		body, _ := json.Marshal(map[string]any{"subscription": s.Subscription})
		f.wg.Go(func() { f.post(s, eventsub.MessageRevocation, newUUID(), body) })
	}
}

// ---------------------------------------------------------------------------------------
// Actions (Go API; the control routes call these)

// RedeemRequest describes a viewer redeeming a reward.
type RedeemRequest struct {
	RewardID  string `json:"rewardId"`
	UserID    string `json:"userId"`   // default: derived from UserName
	UserName  string `json:"userName"` // default "Viewer"
	UserInput string `json:"userInput"`
	// Force redeems a paused or disabled reward (simulates the binding race).
	Force bool `json:"force"`
}

// Errors of the actions.
var (
	ErrUnknown       = errors.New("twitchtest: unknown id")
	ErrNotRedeemable = errors.New("twitchtest: reward is paused or disabled (use force)")
)

// Redeem creates a redemption and sends redemption.add. It returns the redemption id.
func (f *Fake) Redeem(in RedeemRequest) (string, error) {
	if in.UserName == "" {
		in.UserName = "Viewer"
	}
	if in.UserID == "" {
		in.UserID = fmt.Sprintf("9%08d", hashString(in.UserName)%100000000)
	}
	f.mu.Lock()
	r := f.rewards[in.RewardID]
	if r == nil {
		f.mu.Unlock()
		return "", ErrUnknown
	}
	if !in.Force && (!r.IsEnabled || r.IsPaused) {
		f.mu.Unlock()
		return "", ErrNotRedeemable
	}
	red := &Redemption{
		ID: newUUID(), BroadcasterID: r.BroadcasterID, RewardID: r.ID, RewardTitle: r.Title, RewardPrompt: r.Prompt,
		Cost: r.Cost, UserID: in.UserID, UserLogin: lower(in.UserName), UserName: in.UserName, UserInput: in.UserInput,
		Status: "UNFULFILLED", RedeemedAt: time.Now().UTC(),
	}
	if r.SkipQueue {
		red.Status = "FULFILLED"
	}
	f.redemptions[red.ID] = red
	f.redOrder = append(f.redOrder, red.ID)
	ev := red.event(f.users[r.BroadcasterID])
	f.mu.Unlock()
	f.notify(eventsub.TypeRedemptionAdd, ev.BroadcasterUserID, ev.Reward.ID, ev)
	return red.ID, nil
}

// SendAgain re-sends the last redemption.add message of a redemption with the same message
// id (a Twitch retry).
func (f *Fake) SendAgain(redemptionID string) error {
	f.mu.Lock()
	m, ok := f.lastMsg[redemptionID]
	f.mu.Unlock()
	if !ok {
		return ErrUnknown
	}
	f.wg.Go(func() { f.post(m.sub, eventsub.MessageNotification, m.messageID, m.body) })
	return nil
}

// Resend sends the same redemption again with a new message id.
func (f *Fake) Resend(redemptionID string) error {
	f.mu.Lock()
	red := f.redemptions[redemptionID]
	if red == nil {
		f.mu.Unlock()
		return ErrUnknown
	}
	ev := red.event(f.users[red.BroadcasterID])
	ev.Status = "unfulfilled"
	f.mu.Unlock()
	f.notify(eventsub.TypeRedemptionAdd, ev.BroadcasterUserID, ev.Reward.ID, ev)
	return nil
}

// SetRedemptionStatus settles a redemption "on Twitch" (CANCELED or FULFILLED) and sends
// redemption.update. Only UNFULFILLED ones change.
func (f *Fake) SetRedemptionStatus(redemptionID, status string) error {
	f.mu.Lock()
	red := f.redemptions[redemptionID]
	if red == nil {
		f.mu.Unlock()
		return ErrUnknown
	}
	if red.Status != "UNFULFILLED" {
		f.mu.Unlock()
		return fmt.Errorf("twitchtest: redemption is %s", red.Status)
	}
	red.Status = status
	ev := red.event(f.users[red.BroadcasterID])
	f.mu.Unlock()
	f.notify(eventsub.TypeRedemptionUpdate, ev.BroadcasterUserID, ev.Reward.ID, ev)
	return nil
}

// RewardEdit changes a reward "on Twitch" (the streamer's dashboard). nil fields stay.
type RewardEdit struct {
	RewardID  string  `json:"rewardId"`
	Title     *string `json:"title"`
	Cost      *int64  `json:"cost"`
	Color     *string `json:"color"`
	IsEnabled *bool   `json:"isEnabled"`
	IsPaused  *bool   `json:"isPaused"`
}

// EditReward edits a reward on Twitch's side and sends reward.update.
func (f *Fake) EditReward(e RewardEdit) error {
	f.mu.Lock()
	r := f.rewards[e.RewardID]
	if r == nil {
		f.mu.Unlock()
		return ErrUnknown
	}
	if status, msg := f.applyRewardLocked(r, rewardBody{Title: e.Title, Cost: e.Cost, BackgroundColor: e.Color, IsEnabled: e.IsEnabled, IsPaused: e.IsPaused}); status != 0 {
		f.mu.Unlock()
		return errors.New(msg)
	}
	ev := r.event(f.users[r.BroadcasterID])
	f.mu.Unlock()
	f.notify(eventsub.TypeRewardUpdate, ev.BroadcasterUserID, ev.ID, ev)
	return nil
}

// DeleteReward deletes a reward on Twitch's side (its UNFULFILLED redemptions become
// FULFILLED) and sends reward.remove.
func (f *Fake) DeleteReward(rewardID string) error {
	f.mu.Lock()
	r := f.rewards[rewardID]
	if r == nil {
		f.mu.Unlock()
		return ErrUnknown
	}
	ev := r.event(f.users[r.BroadcasterID])
	f.deleteRewardLocked(rewardID)
	f.mu.Unlock()
	f.notify(eventsub.TypeRewardRemove, ev.BroadcasterUserID, ev.ID, ev)
	return nil
}

// CreateForeignReward creates a reward owned by another application (we may not manage
// it), e.g. to collide with our titles.
func (f *Fake) CreateForeignReward(broadcasterID, title string, cost int64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.users[broadcasterID] == nil {
		return "", ErrUnknown
	}
	r, _, msg := f.createRewardLocked(broadcasterID, ForeignClientID, rewardBody{Title: &title, Cost: &cost})
	if r == nil {
		return "", errors.New(msg)
	}
	return r.ID, nil
}

// RevokeAuthorization simulates the user disconnecting our app on Twitch: their tokens die,
// user.authorization.revoke is sent and their subscriptions are revoked
// (authorization_revoked).
func (f *Fake) RevokeAuthorization(userID string) {
	f.mu.Lock()
	for k, t := range f.tokens {
		if t.userID == userID {
			delete(f.tokens, k)
		}
	}
	for k, t := range f.refresh {
		if t.userID == userID {
			delete(f.refresh, k)
		}
	}
	u := f.users[userID]
	revoked := f.revokeSubsLocked(func(s *Subscription) bool { return s.Condition.BroadcasterUserID == userID }, eventsub.StatusAuthorizationRevoked)
	f.mu.Unlock()
	ev := eventsub.RevokeEvent{ClientID: f.ClientID, UserID: userID}
	if u != nil {
		ev.UserLogin, ev.UserName = u.Login, u.DisplayName
	}
	f.notify(eventsub.TypeAuthorizationRevoke, "", "", ev)
	f.sendRevocations(revoked)
}

// FailWebhooks simulates Twitch giving up on our callback: the broadcaster's subscriptions
// are revoked with notification_failures_exceeded.
func (f *Fake) FailWebhooks(userID string) {
	f.mu.Lock()
	revoked := f.revokeSubsLocked(func(s *Subscription) bool { return s.Condition.BroadcasterUserID == userID }, eventsub.StatusNotificationFailures)
	f.mu.Unlock()
	f.sendRevocations(revoked)
}

// Burst redeems a reward n times concurrently (forced) and returns the redemption ids.
func (f *Fake) Burst(rewardID string, n int, input string) ([]string, error) {
	var ids []string
	for i := range n {
		id, err := f.Redeem(RedeemRequest{RewardID: rewardID, UserName: fmt.Sprintf("Viewer%d", i%50), UserInput: input, Force: true})
		if err != nil {
			return ids, err
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func lower(s string) string { return string(bytes.ToLower([]byte(s))) }

func hashString(s string) uint32 {
	h := uint32(2166136261)
	for i := range len(s) {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return h
}
