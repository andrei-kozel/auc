package twitchtest

import (
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

//go:embed control.html
var controlPage []byte

// controlRoutes serves the control page and the JSON control API. Every POST takes and
// returns JSON; errors are {"error": "..."} with 400.
func (f *Fake) controlRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(controlPage)
	})
	mux.HandleFunc("GET /_control/state", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, f.State())
	})
	mux.HandleFunc("GET /_control/log", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"calls": f.Calls(), "deliveries": f.Deliveries()})
	})
	post := func(path string, fn func(body []byte) (any, error)) {
		mux.HandleFunc("POST /_control/"+path, func(w http.ResponseWriter, r *http.Request) {
			// JSON only: a cross-site form post cannot set this content type without a CORS
			// preflight, which the fake never answers (CSRF from pages the developer opens).
			if ct, _, _ := strings.Cut(r.Header.Get("Content-Type"), ";"); strings.TrimSpace(ct) != "application/json" {
				writeJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type must be application/json"})
				return
			}
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<16))
			out, err := fn(body)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
				return
			}
			if out == nil {
				out = map[string]bool{"ok": true}
			}
			writeJSON(w, http.StatusOK, out)
		})
	}
	type idBody struct {
		RedemptionID string `json:"redemptionId"`
		RewardID     string `json:"rewardId"`
		UserID       string `json:"userId"`
	}
	decode := func(b []byte, v any) error {
		if len(b) == 0 {
			return nil
		}
		return json.Unmarshal(b, v)
	}
	post("redeem", func(b []byte) (any, error) {
		var in RedeemRequest
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		id, err := f.Redeem(in)
		return map[string]string{"redemptionId": id}, err
	})
	post("burst", func(b []byte) (any, error) {
		var in struct {
			RewardID  string `json:"rewardId"`
			Count     int    `json:"count"`
			UserInput string `json:"userInput"`
		}
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		in.Count = max(1, min(in.Count, 1000))
		ids, err := f.Burst(in.RewardID, in.Count, in.UserInput)
		return map[string]any{"redemptionIds": ids}, err
	})
	post("send-again", func(b []byte) (any, error) {
		var in idBody
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		return nil, f.SendAgain(in.RedemptionID)
	})
	post("resend", func(b []byte) (any, error) {
		var in idBody
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		return nil, f.Resend(in.RedemptionID)
	})
	post("cancel", func(b []byte) (any, error) {
		var in idBody
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		return nil, f.SetRedemptionStatus(in.RedemptionID, "CANCELED")
	})
	post("accept", func(b []byte) (any, error) {
		var in idBody
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		return nil, f.SetRedemptionStatus(in.RedemptionID, "FULFILLED")
	})
	post("edit-reward", func(b []byte) (any, error) {
		var in RewardEdit
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		return nil, f.EditReward(in)
	})
	post("delete-reward", func(b []byte) (any, error) {
		var in idBody
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		return nil, f.DeleteReward(in.RewardID)
	})
	post("create-foreign-reward", func(b []byte) (any, error) {
		var in struct {
			BroadcasterID string `json:"broadcasterId"`
			Title         string `json:"title"`
			Cost          int64  `json:"cost"`
		}
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		if in.BroadcasterID == "" {
			in.BroadcasterID = f.State().ChannelUser
		}
		id, err := f.CreateForeignReward(in.BroadcasterID, in.Title, in.Cost)
		return map[string]string{"rewardId": id}, err
	})
	post("set-moderators", func(b []byte) (any, error) {
		var in struct {
			BroadcasterID string `json:"broadcasterId"`
			Moderators    []User `json:"moderators"`
		}
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		if in.BroadcasterID == "" {
			in.BroadcasterID = f.State().ChannelUser
		}
		f.SetModerators(in.BroadcasterID, in.Moderators)
		return nil, nil
	})
	post("revoke", func(b []byte) (any, error) {
		var in idBody
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		if in.UserID == "" {
			in.UserID = f.State().ChannelUser
		}
		f.RevokeAuthorization(in.UserID)
		return nil, nil
	})
	post("fail-webhooks", func(b []byte) (any, error) {
		var in idBody
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		if in.UserID == "" {
			in.UserID = f.State().ChannelUser
		}
		f.FailWebhooks(in.UserID)
		return nil, nil
	})
	post("expire-tokens", func([]byte) (any, error) {
		f.ExpireAccessTokens()
		return nil, nil
	})
	post("fail-next", func(b []byte) (any, error) {
		var in struct {
			Method string `json:"method"`
			Path   string `json:"path"`
			Status int    `json:"status"`
			Count  int    `json:"count"`
		}
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		f.FailNext(strings.ToUpper(in.Method), in.Path, in.Status, max(1, in.Count))
		return nil, nil
	})
	post("settings", func(b []byte) (any, error) {
		var in struct {
			LoginUser   *string   `json:"loginUser"`
			ChannelUser *string   `json:"channelUser"`
			Affiliate   *bool     `json:"affiliate"` // of the channel user
			Scopes      *[]string `json:"scopes"`    // [] = default (as asked)
			DenyNext    bool      `json:"denyNext"`
			AutoVerify  *bool     `json:"autoVerify"`
			AddUser     *User     `json:"addUser"`
		}
		if err := decode(b, &in); err != nil {
			return nil, err
		}
		if in.AddUser != nil && in.AddUser.ID != "" {
			f.AddUser(*in.AddUser)
		}
		if in.LoginUser != nil {
			f.SetLoginUser(*in.LoginUser)
		}
		if in.ChannelUser != nil {
			f.SetChannelUser(*in.ChannelUser)
		}
		if in.Affiliate != nil {
			f.SetAffiliate(f.State().ChannelUser, *in.Affiliate)
		}
		if in.Scopes != nil {
			if len(*in.Scopes) == 0 {
				f.SetGrantScopes(nil)
			} else {
				f.SetGrantScopes(*in.Scopes)
			}
		}
		if in.DenyNext {
			f.DenyNext()
		}
		if in.AutoVerify != nil {
			f.SetAutoVerify(*in.AutoVerify)
		}
		return f.State(), nil
	})
}

// State is the fake's state for the control page.
type State struct {
	ClientID    string         `json:"clientId"`
	LoginUser   string         `json:"loginUser"`
	ChannelUser string         `json:"channelUser"` // effective: the login user when not set
	GrantScopes []string       `json:"grantScopes"`
	DenyNext    bool           `json:"denyNext"`
	AutoVerify  bool           `json:"autoVerify"`
	Users       []User         `json:"users"`
	Rewards     []Reward       `json:"rewards"`
	Redemptions []Redemption   `json:"redemptions"`
	Subs        []Subscription `json:"subscriptions"`
}

// State returns a snapshot (redemptions newest first, at most 200).
func (f *Fake) State() State {
	f.mu.Lock()
	defer f.mu.Unlock()
	s := State{ClientID: f.ClientID, LoginUser: f.loginUser, ChannelUser: f.channelUser, GrantScopes: f.grantScopes,
		DenyNext: f.denyNext, AutoVerify: f.autoVerify}
	if s.ChannelUser == "" {
		s.ChannelUser = f.loginUser
	}
	for _, id := range f.userOrder {
		s.Users = append(s.Users, *f.users[id])
	}
	for _, id := range f.rewardOrder {
		s.Rewards = append(s.Rewards, *f.rewards[id])
	}
	for i := len(f.redOrder) - 1; i >= 0 && len(s.Redemptions) < 200; i-- {
		s.Redemptions = append(s.Redemptions, *f.redemptions[f.redOrder[i]])
	}
	for _, id := range f.subOrder {
		s.Subs = append(s.Subs, *f.subs[id])
	}
	return s
}

// MarshalJSON includes the subscription fields flat.
func (s Subscription) MarshalJSON() ([]byte, error) { return json.Marshal(s.Subscription) }
