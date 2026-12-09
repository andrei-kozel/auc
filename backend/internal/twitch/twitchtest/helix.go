package twitchtest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"auc/backend/internal/twitch/eventsub"
)

func parseURL(s string) (*url.URL, error) { return url.Parse(s) }

// redactSecret hides an EventSub transport secret in a logged request body.
func redactSecret(body []byte) string {
	var v map[string]any
	if json.Unmarshal(body, &v) != nil {
		return string(body)
	}
	t, ok := v["transport"].(map[string]any)
	if !ok || t["secret"] == nil {
		return string(body)
	}
	t["secret"] = "[redacted]"
	out, _ := json.Marshal(v)
	return string(out)
}

func pkceOK(method, challenge, verifier string) bool {
	sum := sha256.Sum256([]byte(verifier))
	return method == "S256" && base64.RawURLEncoding.EncodeToString(sum[:]) == challenge
}

// helixCtx is one authenticated Helix request.
type helixCtx struct {
	w      http.ResponseWriter
	r      *http.Request
	q      url.Values
	body   []byte
	tok    *tokenInfo
	status int
}

func (c *helixCtx) json(status int, v any) {
	c.status = status
	writeJSON(c.w, status, v)
}

func (c *helixCtx) err(status int, msg string) { c.json(status, apiErr(status, msg)) }

func (c *helixCtx) noContent() {
	c.status = http.StatusNoContent
	c.w.WriteHeader(http.StatusNoContent)
}

func (f *Fake) helix(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	c := &helixCtx{w: w, r: r, q: r.URL.Query(), body: body}
	defer func() { f.logCall(r, redactSecret(body), c.status) }()

	w.Header().Set("Ratelimit-Limit", "800")
	w.Header().Set("Ratelimit-Remaining", "799")
	w.Header().Set("Ratelimit-Reset", strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10))

	f.mu.Lock()
	if fl := f.fail[r.Method+" "+r.URL.Path]; fl != nil && fl.count > 0 {
		fl.count--
		f.mu.Unlock()
		if fl.status == http.StatusTooManyRequests {
			w.Header().Set("Ratelimit-Remaining", "0")
			w.Header().Set("Ratelimit-Reset", strconv.FormatInt(time.Now().Add(time.Second).Unix(), 10))
		}
		c.err(fl.status, "injected failure")
		return
	}
	tokStr, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	tok := f.tokens[tokStr]
	f.mu.Unlock()
	if r.Header.Get("Client-Id") != f.ClientID {
		c.err(http.StatusUnauthorized, "Client-Id header must match the token's client")
		return
	}
	if tok == nil || time.Now().After(tok.expires) {
		c.err(http.StatusUnauthorized, "Invalid OAuth token")
		return
	}
	c.tok = tok

	switch path := strings.TrimPrefix(r.URL.Path, "/helix"); path {
	case "/channel_points/custom_rewards":
		f.customRewards(c)
	case "/channel_points/custom_rewards/redemptions":
		f.redemptionsAPI(c)
	case "/eventsub/subscriptions":
		f.eventsubAPI(c)
	case "/moderation/moderators":
		f.moderatorsAPI(c)
	default:
		c.err(http.StatusNotFound, "not found")
	}
}

// userCheck verifies the user token belongs to broadcaster_id, has scope and the channel
// has channel points. It returns false after answering.
func (f *Fake) userCheck(c *helixCtx, scopes ...string) (string, bool) {
	b := c.q.Get("broadcaster_id")
	if c.tok.userID == "" {
		c.err(http.StatusUnauthorized, "User OAuth token required")
		return "", false
	}
	if b == "" || b != c.tok.userID {
		c.err(http.StatusForbidden, "The ID in broadcaster_id must match the user ID found in the request's OAuth token.")
		return "", false
	}
	ok := false
	for _, s := range scopes {
		if slices.Contains(c.tok.scopes, s) {
			ok = true
		}
	}
	if !ok {
		c.err(http.StatusUnauthorized, "Missing scope: "+strings.Join(scopes, " or "))
		return "", false
	}
	f.mu.Lock()
	u := f.users[b]
	f.mu.Unlock()
	if u == nil || !u.Affiliate {
		c.err(http.StatusForbidden, "The broadcaster must have partner or affiliate status.")
		return "", false
	}
	return b, true
}

func (r *Reward) helix() map[string]any {
	return map[string]any{
		"id": r.ID, "broadcaster_id": r.BroadcasterID, "title": r.Title, "prompt": r.Prompt, "cost": r.Cost,
		"background_color": r.BackgroundColor, "is_enabled": r.IsEnabled, "is_user_input_required": r.IsUserInputRequired,
		"is_paused": r.IsPaused, "is_in_stock": true, "should_redemptions_skip_request_queue": r.SkipQueue,
	}
}

func (r *Reward) event(b *User) eventsub.RewardEvent {
	ev := eventsub.RewardEvent{
		ID: r.ID, BroadcasterUserID: r.BroadcasterID, IsEnabled: r.IsEnabled, IsPaused: r.IsPaused,
		IsInStock: true, Title: r.Title, Cost: r.Cost, Prompt: r.Prompt, IsUserInputRequired: r.IsUserInputRequired,
		ShouldRedemptionsSkipRequestQueue: r.SkipQueue, BackgroundColor: r.BackgroundColor,
	}
	if b != nil {
		ev.BroadcasterUserLogin, ev.BroadcasterUserName = b.Login, b.DisplayName
	}
	return ev
}

type rewardBody struct {
	Title               *string `json:"title"`
	Prompt              *string `json:"prompt"`
	Cost                *int64  `json:"cost"`
	BackgroundColor     *string `json:"background_color"`
	IsEnabled           *bool   `json:"is_enabled"`
	IsUserInputRequired *bool   `json:"is_user_input_required"`
	IsPaused            *bool   `json:"is_paused"`
	SkipQueue           *bool   `json:"should_redemptions_skip_request_queue"`
}

// titleTakenLocked reports whether another reward of the channel has the title
// (case-insensitive).
func (f *Fake) titleTakenLocked(broadcasterID, title, exceptID string) bool {
	for _, r := range f.rewards {
		if r.BroadcasterID == broadcasterID && r.ID != exceptID && strings.EqualFold(r.Title, title) {
			return true
		}
	}
	return false
}

func (f *Fake) customRewards(c *helixCtx) {
	scopes := []string{"channel:manage:redemptions"}
	if c.r.Method == http.MethodGet {
		scopes = append(scopes, "channel:read:redemptions")
	}
	b, ok := f.userCheck(c, scopes...)
	if !ok {
		return
	}
	switch c.r.Method {
	case http.MethodGet:
		ids := c.q["id"]
		onlyOwn := c.q.Get("only_manageable_rewards") == "true"
		f.mu.Lock()
		out := []map[string]any{}
		for _, id := range f.rewardOrder {
			r := f.rewards[id]
			if r == nil || r.BroadcasterID != b || (len(ids) > 0 && !slices.Contains(ids, id)) || (onlyOwn && r.OwnerClientID != f.ClientID) {
				continue
			}
			out = append(out, r.helix())
		}
		f.mu.Unlock()
		c.json(http.StatusOK, map[string]any{"data": out})
	case http.MethodPost:
		var in rewardBody
		if json.Unmarshal(c.body, &in) != nil || in.Title == nil || in.Cost == nil {
			c.err(http.StatusBadRequest, "Missing required parameter title or cost")
			return
		}
		f.mu.Lock()
		r, status, msg := f.createRewardLocked(b, f.ClientID, in)
		var ev map[string]any
		if r != nil {
			ev = r.helix()
		}
		f.mu.Unlock()
		if r == nil {
			c.err(status, msg)
			return
		}
		c.json(http.StatusOK, map[string]any{"data": []any{ev}})
	case http.MethodPatch:
		var in rewardBody
		if json.Unmarshal(c.body, &in) != nil {
			c.err(http.StatusBadRequest, "bad body")
			return
		}
		f.mu.Lock()
		r := f.rewards[c.q.Get("id")]
		switch {
		case r == nil || r.BroadcasterID != b:
			f.mu.Unlock()
			c.err(http.StatusNotFound, "Custom Reward not found")
			return
		case r.OwnerClientID != f.ClientID:
			f.mu.Unlock()
			c.err(http.StatusForbidden, "The ID in header Client-Id must match the client ID used to create the custom reward.")
			return
		}
		if status, msg := f.applyRewardLocked(r, in); status != 0 {
			f.mu.Unlock()
			c.err(status, msg)
			return
		}
		out, ev, bu := r.helix(), *r, f.users[b]
		f.mu.Unlock()
		f.notify(eventsub.TypeRewardUpdate, b, ev.ID, ev.event(bu))
		c.json(http.StatusOK, map[string]any{"data": []any{out}})
	case http.MethodDelete:
		f.mu.Lock()
		r := f.rewards[c.q.Get("id")]
		switch {
		case r == nil || r.BroadcasterID != b:
			f.mu.Unlock()
			c.err(http.StatusNotFound, "Custom Reward not found")
			return
		case r.OwnerClientID != f.ClientID:
			f.mu.Unlock()
			c.err(http.StatusForbidden, "The ID in header Client-Id must match the client ID used to create the custom reward.")
			return
		}
		ev, bu := *r, f.users[b]
		f.deleteRewardLocked(r.ID)
		f.mu.Unlock()
		f.notify(eventsub.TypeRewardRemove, b, ev.ID, ev.event(bu))
		c.noContent()
	default:
		c.err(http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (f *Fake) createRewardLocked(b, owner string, in rewardBody) (*Reward, int, string) {
	n := 0
	for _, r := range f.rewards {
		if r.BroadcasterID == b {
			n++
		}
	}
	if n >= maxRewards {
		return nil, http.StatusBadRequest, "CREATE_CUSTOM_REWARD_TOO_MANY_REWARDS"
	}
	r := &Reward{ID: newUUID(), BroadcasterID: b, IsEnabled: true, BackgroundColor: "#9147FF", OwnerClientID: owner}
	if status, msg := f.applyRewardLocked(r, in); status != 0 {
		return nil, status, msg
	}
	f.rewards[r.ID] = r
	f.rewardOrder = append(f.rewardOrder, r.ID)
	return r, 0, ""
}

// applyRewardLocked validates and applies fields; status 0 = ok.
func (f *Fake) applyRewardLocked(r *Reward, in rewardBody) (int, string) {
	if in.Title != nil {
		t := *in.Title
		if t == "" || utf8.RuneCountInString(t) > maxTitle {
			return http.StatusBadRequest, "title must be 1-45 characters"
		}
		if f.titleTakenLocked(r.BroadcasterID, t, r.ID) {
			return http.StatusBadRequest, "CREATE_CUSTOM_REWARD_DUPLICATE_REWARD"
		}
	}
	if in.Cost != nil && (*in.Cost < 1 || *in.Cost > 1_000_000_000) {
		return http.StatusBadRequest, "cost must be at least 1"
	}
	if in.BackgroundColor != nil && (len(*in.BackgroundColor) != 7 || !strings.HasPrefix(*in.BackgroundColor, "#")) {
		return http.StatusBadRequest, "background_color must be a hex colour"
	}
	if in.Title != nil {
		r.Title = *in.Title
	}
	if in.Prompt != nil {
		r.Prompt = *in.Prompt
	}
	if in.Cost != nil {
		r.Cost = *in.Cost
	}
	if in.BackgroundColor != nil {
		r.BackgroundColor = strings.ToUpper(*in.BackgroundColor)
	}
	if in.IsEnabled != nil {
		r.IsEnabled = *in.IsEnabled
	}
	if in.IsUserInputRequired != nil {
		r.IsUserInputRequired = *in.IsUserInputRequired
	}
	if in.IsPaused != nil {
		r.IsPaused = *in.IsPaused
	}
	if in.SkipQueue != nil {
		r.SkipQueue = *in.SkipQueue
	}
	return 0, ""
}

// deleteRewardLocked removes a reward; its UNFULFILLED redemptions become FULFILLED
// (documented Twitch behaviour).
func (f *Fake) deleteRewardLocked(id string) {
	for _, red := range f.redemptions {
		if red.RewardID == id && red.Status == "UNFULFILLED" {
			red.Status = "FULFILLED"
		}
	}
	delete(f.rewards, id)
	f.rewardOrder = slices.DeleteFunc(f.rewardOrder, func(s string) bool { return s == id })
}

func (r *Redemption) helix(b *User) map[string]any {
	out := map[string]any{
		"id": r.ID, "broadcaster_id": r.BroadcasterID, "user_id": r.UserID, "user_login": r.UserLogin,
		"user_name": r.UserName, "user_input": r.UserInput, "status": r.Status,
		"redeemed_at": r.RedeemedAt.Format(time.RFC3339Nano),
		"reward":      map[string]any{"id": r.RewardID, "title": r.RewardTitle, "prompt": r.RewardPrompt, "cost": r.Cost},
	}
	if b != nil {
		out["broadcaster_login"], out["broadcaster_name"] = b.Login, b.DisplayName
	}
	return out
}

func (r *Redemption) event(b *User) eventsub.RedemptionEvent {
	ev := eventsub.RedemptionEvent{
		ID: r.ID, BroadcasterUserID: r.BroadcasterID, UserID: r.UserID, UserLogin: r.UserLogin, UserName: r.UserName,
		UserInput: r.UserInput, Status: strings.ToLower(r.Status), RedeemedAt: r.RedeemedAt,
		Reward: eventsub.RewardRef{ID: r.RewardID, Title: r.RewardTitle, Cost: r.Cost, Prompt: r.RewardPrompt},
	}
	if b != nil {
		ev.BroadcasterUserLogin, ev.BroadcasterUserName = b.Login, b.DisplayName
	}
	return ev
}

func (f *Fake) redemptionsAPI(c *helixCtx) {
	scopes := []string{"channel:manage:redemptions"}
	if c.r.Method == http.MethodGet {
		scopes = append(scopes, "channel:read:redemptions")
	}
	b, ok := f.userCheck(c, scopes...)
	if !ok {
		return
	}
	rewardID, ids := c.q.Get("reward_id"), c.q["id"]
	if rewardID == "" {
		c.err(http.StatusBadRequest, "Missing required parameter reward_id")
		return
	}
	if len(ids) > 50 {
		c.err(http.StatusBadRequest, "The maximum number of ids is 50")
		return
	}
	f.mu.Lock()
	rw := f.rewards[rewardID]
	if rw == nil || rw.BroadcasterID != b {
		f.mu.Unlock()
		c.err(http.StatusNotFound, "Custom Reward not found")
		return
	}
	if rw.OwnerClientID != f.ClientID {
		f.mu.Unlock()
		c.err(http.StatusForbidden, "The ID in header Client-Id must match the client ID used to create the custom reward.")
		return
	}
	bu := f.users[b]
	switch c.r.Method {
	case http.MethodGet:
		status := c.q.Get("status")
		if len(ids) == 0 && status == "" {
			f.mu.Unlock()
			c.err(http.StatusBadRequest, "status is required when id is not given")
			return
		}
		var match []*Redemption
		for _, id := range f.redOrder {
			red := f.redemptions[id]
			if red.RewardID != rewardID || (len(ids) > 0 && !slices.Contains(ids, id)) || (status != "" && red.Status != status) {
				continue
			}
			match = append(match, red)
		}
		if c.q.Get("sort") == "NEWEST" {
			slices.Reverse(match)
		}
		first := 20
		if n, err := strconv.Atoi(c.q.Get("first")); err == nil && n >= 1 && n <= 50 {
			first = n
		}
		start := 0
		if a, err := strconv.Atoi(c.q.Get("after")); err == nil && a > 0 {
			start = a
		}
		out := []map[string]any{}
		end := min(len(match), start+first)
		for i := start; i < end; i++ {
			out = append(out, match[i].helix(bu))
		}
		f.mu.Unlock()
		resp := map[string]any{"data": out, "pagination": map[string]any{}}
		if end < len(match) {
			resp["pagination"] = map[string]any{"cursor": strconv.Itoa(end)}
		}
		c.json(http.StatusOK, resp)
	case http.MethodPatch:
		var in struct {
			Status string `json:"status"`
		}
		if len(ids) == 0 || json.Unmarshal(c.body, &in) != nil || (in.Status != "FULFILLED" && in.Status != "CANCELED") {
			f.mu.Unlock()
			c.err(http.StatusBadRequest, "id and status FULFILLED or CANCELED are required")
			return
		}
		out := []map[string]any{}
		var changed []eventsub.RedemptionEvent
		found := 0
		for _, id := range ids {
			red := f.redemptions[id]
			if red == nil || red.RewardID != rewardID {
				continue
			}
			found++
			if red.Status != "UNFULFILLED" {
				continue // ignored and omitted (documented)
			}
			red.Status = in.Status
			out = append(out, red.helix(bu))
			changed = append(changed, red.event(bu))
		}
		f.mu.Unlock()
		if found == 0 {
			c.err(http.StatusNotFound, "No redemptions found")
			return
		}
		for _, ev := range changed {
			f.notify(eventsub.TypeRedemptionUpdate, b, ev.Reward.ID, ev)
		}
		c.json(http.StatusOK, map[string]any{"data": out})
	default:
		f.mu.Unlock()
		c.err(http.StatusMethodNotAllowed, "method not allowed")
	}
}

// knownTypes are the EventSub types the fake accepts.
var knownTypes = []string{eventsub.TypeRedemptionAdd, eventsub.TypeRedemptionUpdate, eventsub.TypeRewardUpdate,
	eventsub.TypeRewardRemove, eventsub.TypeAuthorizationRevoke}

func (f *Fake) eventsubAPI(c *helixCtx) {
	if c.tok.userID != "" {
		c.err(http.StatusUnauthorized, "An app access token is required for webhook subscriptions")
		return
	}
	switch c.r.Method {
	case http.MethodPost:
		var in struct {
			Type      string             `json:"type"`
			Version   string             `json:"version"`
			Condition eventsub.Condition `json:"condition"`
			Transport eventsub.Transport `json:"transport"`
		}
		if json.Unmarshal(c.body, &in) != nil || !slices.Contains(knownTypes, in.Type) || in.Version != "1" {
			c.err(http.StatusBadRequest, "unknown type or version")
			return
		}
		if in.Transport.Method != "webhook" || in.Transport.Callback == "" || len(in.Transport.Secret) < 10 || len(in.Transport.Secret) > 100 {
			c.err(http.StatusBadRequest, "webhook transport needs a callback and a secret of 10-100 characters")
			return
		}
		f.mu.Lock()
		if in.Type == eventsub.TypeAuthorizationRevoke {
			if in.Condition.ClientID != f.ClientID {
				f.mu.Unlock()
				c.err(http.StatusBadRequest, "client_id must be your client id")
				return
			}
		} else if !f.authorisedLocked(in.Condition.BroadcasterUserID) {
			f.mu.Unlock()
			c.err(http.StatusForbidden, "subscription missing proper authorization")
			return
		}
		for _, s := range f.subs {
			if s.Type == in.Type && s.Condition == in.Condition && s.Transport.Callback == in.Transport.Callback &&
				(s.Status == eventsub.StatusEnabled || s.Status == eventsub.StatusVerificationPending) {
				f.mu.Unlock()
				c.err(http.StatusConflict, "subscription already exists")
				return
			}
		}
		sub := &Subscription{Subscription: eventsub.Subscription{
			ID: newUUID(), Status: eventsub.StatusVerificationPending, Type: in.Type, Version: "1",
			Condition: in.Condition, Transport: eventsub.Transport{Method: "webhook", Callback: in.Transport.Callback},
			CreatedAt: time.Now().UTC(),
		}, Secret: in.Transport.Secret}
		if f.autoVerify {
			sub.Status = eventsub.StatusEnabled
		}
		f.subs[sub.ID] = sub
		f.subOrder = append(f.subOrder, sub.ID)
		auto, out := f.autoVerify, sub.Subscription
		total := len(f.subs)
		f.mu.Unlock()
		if !auto {
			f.sendChallenge(*sub)
		}
		c.json(http.StatusAccepted, map[string]any{"data": []any{out}, "total": total, "total_cost": 0, "max_total_cost": 10000})
	case http.MethodGet:
		status, typ, user := c.q.Get("status"), c.q.Get("type"), c.q.Get("user_id")
		f.mu.Lock()
		out := []eventsub.Subscription{}
		for _, id := range f.subOrder {
			s := f.subs[id]
			if s == nil || (status != "" && s.Status != status) || (typ != "" && s.Type != typ) ||
				(user != "" && s.Condition.BroadcasterUserID != user) {
				continue
			}
			out = append(out, s.Subscription)
		}
		f.mu.Unlock()
		c.json(http.StatusOK, map[string]any{"data": out, "total": len(out), "total_cost": 0, "max_total_cost": 10000, "pagination": map[string]any{}})
	case http.MethodDelete:
		f.mu.Lock()
		_, ok := f.subs[c.q.Get("id")]
		delete(f.subs, c.q.Get("id"))
		f.subOrder = slices.DeleteFunc(f.subOrder, func(s string) bool { return s == c.q.Get("id") })
		f.mu.Unlock()
		if !ok {
			c.err(http.StatusNotFound, "subscription not found")
			return
		}
		c.noContent()
	default:
		c.err(http.StatusMethodNotAllowed, "method not allowed")
	}
}

// authorisedLocked reports whether the broadcaster has a live grant to our client with a
// channel-points scope (EventSub's authorization check).
func (f *Fake) authorisedLocked(broadcasterID string) bool {
	for _, t := range f.refresh {
		if t.userID == broadcasterID && (slices.Contains(t.scopes, "channel:read:redemptions") || slices.Contains(t.scopes, "channel:manage:redemptions")) {
			return true
		}
	}
	return false
}

// moderatorsAPI is Get Moderators: user token with moderation:read (or
// channel:manage:moderators) of the same broadcaster, else 401; no Affiliate status needed.
// first is 1..100 (default 20); the cursor is the index of the next entry.
func (f *Fake) moderatorsAPI(c *helixCtx) {
	if c.r.Method != http.MethodGet {
		c.err(http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	b := c.q.Get("broadcaster_id")
	if c.tok.userID == "" || b == "" || b != c.tok.userID {
		c.err(http.StatusUnauthorized, "The ID in broadcaster_id must match the user ID found in the request's OAuth token.")
		return
	}
	if !slices.Contains(c.tok.scopes, "moderation:read") && !slices.Contains(c.tok.scopes, "channel:manage:moderators") {
		c.err(http.StatusUnauthorized, "Missing scope: moderation:read or channel:manage:moderators")
		return
	}
	first := 20
	if n, err := strconv.Atoi(c.q.Get("first")); err == nil && n >= 1 && n <= 100 {
		first = n
	}
	start := 0
	if a, err := strconv.Atoi(c.q.Get("after")); err == nil && a > 0 {
		start = a
	}
	f.mu.Lock()
	all := f.moderators[b]
	end := min(len(all), start+first)
	out := []map[string]any{}
	for i := start; i < end; i++ {
		out = append(out, map[string]any{"user_id": all[i].ID, "user_login": all[i].Login, "user_name": all[i].DisplayName})
	}
	more := end < len(all)
	f.mu.Unlock()
	resp := map[string]any{"data": out, "pagination": map[string]any{}}
	if more {
		resp["pagination"] = map[string]any{"cursor": strconv.Itoa(end)}
	}
	c.json(http.StatusOK, resp)
}
