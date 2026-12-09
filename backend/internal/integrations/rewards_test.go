package integrations

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
	"auc/backend/internal/twitch/eventsub"
	"auc/backend/internal/twitch/twitchtest"
)

// putRewards sends PUT /rewards and decodes the answer.
func (e *env) putRewards(w dto.TwitchRewardsWrite) (int, dto.TwitchRewards, dto.ErrorBody) {
	e.t.Helper()
	body, _ := json.Marshal(w)
	req, _ := http.NewRequest(http.MethodPut, e.srv.URL+"/api/v1/integrations/twitch/rewards", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var ok dto.TwitchRewards
	var bad dto.ErrorBody
	if resp.StatusCode == http.StatusOK {
		_ = json.NewDecoder(resp.Body).Decode(&ok)
	} else {
		_ = json.NewDecoder(resp.Body).Decode(&bad)
	}
	return resp.StatusCode, ok, bad
}

func (e *env) getRewards() dto.TwitchRewards {
	e.t.Helper()
	resp, err := http.Get(e.srv.URL + "/api/v1/integrations/twitch/rewards")
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out dto.TwitchRewards
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		e.t.Fatal(err)
	}
	return out
}

func write(cur dto.TwitchRewards, specs ...dto.TwitchRewardSpec) dto.TwitchRewardsWrite {
	return dto.TwitchRewardsWrite{Version: cur.Version, Prefix: cur.Prefix, InputRequired: cur.InputRequired,
		Prompt: cur.Prompt, BindToTimer: cur.BindToTimer, Rewards: specs}
}

func byCost(rs []dto.TwitchReward) map[int64]dto.TwitchReward {
	out := map[int64]dto.TwitchReward{}
	for _, r := range rs {
		out[r.Cost] = r
	}
	return out
}

func TestRewardSetSync(t *testing.T) {
	e := newEnv(t)
	e.connect()
	cur := e.getRewards()
	if len(cur.Rewards) != 4 || cur.Prefix != "Auction" || !cur.BindToTimer || !cur.InputRequired {
		t.Fatalf("defaults = %+v", cur)
	}
	for _, r := range cur.Rewards {
		if r.State != rewardOK || !r.Enabled || !r.Paused {
			t.Fatalf("after setup: %+v", r)
		}
	}
	// 5000 has an open redemption: removing it retires it (hidden) instead of deleting it.
	r5000 := e.fakeRewards()["Auction 5000"]
	e.ingest.setOpen(r5000.ID, 1)
	status, got, bad := e.putRewards(write(cur,
		dto.TwitchRewardSpec{Cost: 100, Color: "#ff0000"}, dto.TwitchRewardSpec{Cost: 500, Color: "#FF0000"},
		dto.TwitchRewardSpec{Cost: 1000, Color: "#ff0000"}, dto.TwitchRewardSpec{Cost: 25000, Color: "#ff0000"}))
	if status != http.StatusOK {
		t.Fatalf("PUT = %d %+v", status, bad)
	}
	m := byCost(got.Rewards)
	if got.Version != cur.Version+1 || m[25000].State != rewardOK || m[25000].Color != "#FF0000" || m[5000].State != rewardRetiring || m[5000].Enabled {
		t.Fatalf("after save: %+v", got)
	}
	fr := e.fakeRewards()
	if r := fr["Auction 25000"]; r.Cost != 25000 || r.BackgroundColor != "#FF0000" || !r.IsPaused {
		t.Fatalf("created on Twitch: %+v", r)
	}
	if r := fr["Auction 100"]; r.BackgroundColor != "#FF0000" {
		t.Fatalf("colour not applied: %+v", r)
	}
	if r, ok := fr["Auction 5000"]; !ok || r.IsEnabled {
		t.Fatalf("retiring reward: %+v (%v)", r, ok)
	}
	// A save that leaves the retiring reward out (the editor shows it read-only) keeps it
	// retiring: not re-created, not an error. GET still lists it.
	cur = e.getRewards()
	var keep []dto.TwitchRewardSpec
	for _, r := range cur.Rewards {
		if r.State != rewardRetiring {
			keep = append(keep, dto.TwitchRewardSpec{Cost: r.Cost, Color: r.Color})
		}
	}
	if status, got, bad := e.putRewards(write(cur, keep...)); status != http.StatusOK || byCost(got.Rewards)[5000].State != rewardRetiring {
		t.Fatalf("save without the retiring reward: %d %+v %+v", status, got, bad)
	}
	if r := e.fakeRewards()["Auction 5000"]; r.IsEnabled {
		t.Fatal("retiring reward visible again")
	}
	// Once settled, the next pass deletes it.
	e.ingest.setOpen(r5000.ID, 0)
	if err := e.svc.ApplyRewards(e.ctx, e.conn().ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.fakeRewards()["Auction 5000"]; ok {
		t.Fatal("retired reward not deleted on Twitch")
	}
	if _, ok := byCost(e.getRewards().Rewards)[5000]; ok {
		t.Fatal("retired row kept")
	}

	// A new prefix re-titles every reward.
	cur = e.getRewards()
	w := write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#00FF00"})
	w.Prefix = "Bid"
	if status, got, _ := e.putRewards(w); status != http.StatusOK || got.Rewards[0].Title != "Bid 100" {
		t.Fatalf("prefix change: %d %+v", status, got)
	}
	if _, ok := e.fakeRewards()["Bid 100"]; !ok {
		t.Fatal("not re-titled on Twitch")
	}
}

func TestRewardSetValidationAndConflicts(t *testing.T) {
	e := newEnv(t)
	e.connect()
	cur := e.getRewards()
	// A prefix over 30 characters is refused (with ≤ 30, prefix + " " + cost fits 45).
	long := write(cur, dto.TwitchRewardSpec{Cost: 1_000_000_000, Color: "#9147FF"})
	long.Prefix = "An auction prefix of 41 characters long!!"
	if status, _, bad := e.putRewards(long); status != http.StatusBadRequest || bad.Code != dto.CodeInvalid {
		t.Fatalf("long prefix: %d %+v", status, bad)
	}
	long.Prefix = "An auction prefix of 30 chars!"
	if status, got, bad := e.putRewards(long); status != http.StatusOK || got.Rewards[0].Title != "An auction prefix of 30 chars! 1000000000" {
		t.Fatalf("longest title: %d %+v %+v", status, got, bad)
	}
	cur = e.getRewards()
	for name, w := range map[string]dto.TwitchRewardsWrite{
		"no rewards":     write(cur),
		"duplicate cost": write(cur, dto.TwitchRewardSpec{Cost: 5, Color: "#9147FF"}, dto.TwitchRewardSpec{Cost: 5, Color: "#9147FF"}),
		"bad colour":     write(cur, dto.TwitchRewardSpec{Cost: 5, Color: "purple"}),
		"zero cost":      write(cur, dto.TwitchRewardSpec{Cost: 0, Color: "#9147FF"}),
	} {
		if status, _, bad := e.putRewards(w); status != http.StatusBadRequest || bad.Code != dto.CodeInvalid {
			t.Fatalf("%s: %d %+v", name, status, bad)
		}
	}
	noPrompt := write(cur, dto.TwitchRewardSpec{Cost: 5, Color: "#9147FF"})
	noPrompt.Prompt = " "
	if status, _, bad := e.putRewards(noPrompt); status != http.StatusBadRequest {
		t.Fatalf("no prompt: %d %+v", status, bad)
	}
	stale := write(cur, dto.TwitchRewardSpec{Cost: 5, Color: "#9147FF"})
	stale.Version = cur.Version - 1
	if status, _, bad := e.putRewards(stale); status != http.StatusConflict || bad.Seq == nil || *bad.Seq != int64(cur.Version) {
		t.Fatalf("stale version: %d %+v", status, bad)
	}
}

func TestRewardPreChecksAndTwitchErrors(t *testing.T) {
	e := newEnv(t)
	// Another app already has "Auction 1000": that row cannot be created.
	if _, err := e.fake.CreateForeignReward(twitchtest.DefaultUserID, "auction 1000", 10); err != nil {
		t.Fatal(err)
	}
	e.connect()
	m := byCost(e.getRewards().Rewards)
	if m[1000].State != rewardError || m[1000].ErrorCode != rewardTitleTaken || m[100].State != rewardOK {
		t.Fatalf("collision: %+v", m)
	}
	// Fill the channel to 50 rewards: a new one is refused before calling Twitch.
	for i := range 46 {
		if _, err := e.fake.CreateForeignReward(twitchtest.DefaultUserID, "Other "+itoa(i), 10); err != nil {
			t.Fatal(err)
		}
	}
	cur := e.getRewards()
	specs := []dto.TwitchRewardSpec{{Cost: 100, Color: "#9147FF"}, {Cost: 500, Color: "#9147FF"}, {Cost: 5000, Color: "#9147FF"}, {Cost: 7, Color: "#9147FF"}}
	posts := e.fake.CountCalls(http.MethodPost, "/helix/channel_points/custom_rewards")
	status, got, _ := e.putRewards(write(cur, specs...))
	if status != http.StatusOK || byCost(got.Rewards)[7].ErrorCode != rewardLimit {
		t.Fatalf("limit: %d %+v", status, got)
	}
	if e.fake.CountCalls(http.MethodPost, "/helix/channel_points/custom_rewards") != posts {
		t.Fatal("create attempted over the limit")
	}

	// Any other 400 → rejected_by_twitch; 403 on update → not_manageable.
	e.fake.FailNext(http.MethodPatch, "/helix/channel_points/custom_rewards", http.StatusForbidden, 1)
	cur = e.getRewards()
	specs[0].Color = "#123456"
	status, got, _ = e.putRewards(write(cur, specs[:3]...))
	if status != http.StatusOK || byCost(got.Rewards)[100].ErrorCode != rewardNotManageable {
		t.Fatalf("403: %+v", got)
	}
	e.fake.FailNext(http.MethodPost, "/helix/channel_points/custom_rewards", http.StatusBadRequest, 1)
	cur = e.getRewards()
	status, got, _ = e.putRewards(write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#123456"}, dto.TwitchRewardSpec{Cost: 9, Color: "#123456"}))
	if status != http.StatusOK || byCost(got.Rewards)[9].ErrorCode != rewardRejected {
		t.Fatalf("400: %+v", got)
	}
	// Twitch down: the row is left for the job.
	e.fake.FailNext(http.MethodPost, "/helix/channel_points/custom_rewards", http.StatusServiceUnavailable, 1)
	applies := e.jobs("twitch.rewards.apply")
	cur = e.getRewards()
	status, got, _ = e.putRewards(write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#123456"}, dto.TwitchRewardSpec{Cost: 11, Color: "#123456"}))
	if status != http.StatusOK || byCost(got.Rewards)[11].ErrorCode != rewardUnavailable || e.jobs("twitch.rewards.apply") <= applies {
		t.Fatalf("503: %+v", got)
	}
	if err := e.svc.ApplyRewards(e.ctx, e.conn().ID, false); err != nil {
		t.Fatal(err)
	}
	if r := byCost(e.getRewards().Rewards)[11]; r.State != rewardOK {
		t.Fatalf("job did not finish the row: %+v", r)
	}
}

func TestTimerBindingAndListening(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	ctx, cancel := contextWithCancel(e)
	defer cancel()
	go e.svc.Run(ctx)

	e.svc.SetOpen(e.ctx, e.userID, true)
	// The flag and its apply job commit in one transaction.
	waitFor(t, "open written with its apply job", func() bool { return e.conn().Open && e.jobs("twitch.rewards.apply") > 0 })
	patches := e.fake.CountCalls(http.MethodPatch, "/helix/channel_points/custom_rewards")
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	for title, r := range e.fakeRewards() {
		if r.IsPaused || !r.IsEnabled {
			t.Fatalf("%s while open: %+v", title, r)
		}
	}
	if n := e.fake.CountCalls(http.MethodPatch, "/helix/channel_points/custom_rewards") - patches; n != 4 {
		t.Fatalf("%d PATCHes for the flag change (want one per reward, no reads)", n)
	}
	// Applying again changes nothing.
	patches += 4
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if n := e.fake.CountCalls(http.MethodPatch, "/helix/channel_points/custom_rewards") - patches; n != 0 {
		t.Fatalf("%d PATCHes without a change", n)
	}

	// Timer stops: paused again.
	e.svc.SetOpen(e.ctx, e.userID, false)
	waitFor(t, "closed written", func() bool { return !e.conn().Open })
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	for title, r := range e.fakeRewards() {
		if !r.IsPaused {
			t.Fatalf("%s after close: %+v", title, r)
		}
	}

	// Listening off hides them and shows "paused"; on brings them back.
	if err := e.svc.SetListening(e.ctx, e.userID, false); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := e.conn(); got.Status != StatusPaused || got.Listening {
		t.Fatalf("status %s", got.Status)
	}
	for title, r := range e.fakeRewards() {
		if r.IsEnabled {
			t.Fatalf("%s visible while not listening", title)
		}
	}
	if err := e.svc.SetListening(e.ctx, e.userID, true); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if e.conn().Status != StatusActive {
		t.Fatal("not active again")
	}
	for title, r := range e.fakeRewards() {
		if !r.IsEnabled {
			t.Fatalf("%s still hidden", title)
		}
	}

	// Blocked streamer: SetListening(false) still works (admin block path), SetListening(true) is refused.
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET blocked_at = now(), blocked_reason = 'abuse' WHERE id = $1`, e.userID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetListening(e.ctx, e.userID, false); err != nil {
		t.Fatalf("disable listening while blocked: %v", err)
	}
	if err := e.svc.SetListening(e.ctx, e.userID, true); !errors.Is(err, errUserBlocked) {
		t.Fatalf("enable listening while blocked = %v, want errUserBlocked", err)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE users SET blocked_at = NULL, blocked_reason = NULL WHERE id = $1`, e.userID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.SetListening(e.ctx, e.userID, true); err != nil {
		t.Fatalf("enable listening after unblock: %v", err)
	}

	// Binding off: redeemable between auctions.
	cur := e.getRewards()
	w := write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#9147FF"})
	w.BindToTimer = false
	if status, _, bad := e.putRewards(w); status != http.StatusOK {
		t.Fatalf("%d %+v", status, bad)
	}
	if r := e.fakeRewards()["Auction 100"]; r.IsPaused || !r.IsEnabled {
		t.Fatalf("unbound reward: %+v", r)
	}
}

func TestTwitchSideChanges(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	r := e.fakeRewards()["Auction 500"]

	// Edited on Twitch (title, cost, colour, unpaused): adopted, and the flags re-applied
	// because the binding wants it paused.
	if err := e.fake.EditReward(twitchtest.RewardEdit{RewardID: r.ID, Title: ptr("Five hundred"), Cost: ptr[int64](550),
		Color: ptr("#00ff00"), IsPaused: ptr(false)}); err != nil {
		t.Fatal(err)
	}
	ev := eventsub.RewardEvent{ID: r.ID, BroadcasterUserID: twitchtest.DefaultUserID, Title: "Five hundred", Cost: 550,
		BackgroundColor: "#00FF00", IsEnabled: true, IsPaused: false}
	applies := e.jobs("twitch.rewards.apply")
	if err := e.svc.RewardUpdated(e.ctx, ev); err != nil {
		t.Fatal(err)
	}
	m := byCost(e.getRewards().Rewards)
	if got := m[550]; got.Title != "Five hundred" || got.Color != "#00FF00" {
		t.Fatalf("not adopted: %+v", m)
	}
	if e.jobs("twitch.rewards.apply") <= applies {
		t.Fatal("flags not re-applied")
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := e.fakeRewards()["Five hundred"]; !got.IsPaused {
		t.Fatalf("binding not restored: %+v", got)
	}
	// A reconcile pass keeps Twitch's title (no revert).
	if err := e.svc.ApplyRewards(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.fakeRewards()["Five hundred"]; !ok {
		t.Fatal("reconcile reverted a Twitch-side title")
	}
	// Missed edits are adopted by the reconcile pass too.
	if err := e.fake.EditReward(twitchtest.RewardEdit{RewardID: r.ID, Title: ptr("Renamed again")}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := byCost(e.getRewards().Rewards)[550]; got.Title != "Renamed again" {
		t.Fatalf("missed edit not adopted: %+v", got)
	}

	// Deleted on Twitch → missing; the next save recreates it.
	r100 := e.fakeRewards()["Auction 100"]
	if err := e.fake.DeleteReward(r100.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.RewardRemoved(e.ctx, eventsub.RewardEvent{ID: r100.ID, BroadcasterUserID: twitchtest.DefaultUserID}); err != nil {
		t.Fatal(err)
	}
	cur := e.getRewards()
	if got := byCost(cur.Rewards)[100]; got.State != rewardMissing || got.ErrorCode != rewardDeletedOnTwitch {
		t.Fatalf("after delete on Twitch: %+v", got)
	}
	// A plain apply does not recreate it.
	if err := e.svc.ApplyRewards(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.fakeRewards()["Auction 100"]; ok {
		t.Fatal("recreated without a save")
	}
	specs := []dto.TwitchRewardSpec{}
	for _, r := range cur.Rewards {
		specs = append(specs, dto.TwitchRewardSpec{Cost: r.Cost, Color: r.Color})
	}
	if status, got, _ := e.putRewards(write(cur, specs...)); status != http.StatusOK || byCost(got.Rewards)[100].State != rewardOK {
		t.Fatalf("save did not recreate: %+v", got)
	}
	if _, ok := e.fakeRewards()["Auction 100"]; !ok {
		t.Fatal("not on Twitch after save")
	}
	// Directory: OwnsReward knows our rewards only.
	own, err := e.svc.OwnsReward(e.ctx, c.ID, e.fakeRewards()["Auction 100"].ID)
	if err != nil || !own {
		t.Fatalf("own reward: %v %v", own, err)
	}
	foreign, _ := e.fake.CreateForeignReward(twitchtest.DefaultUserID, "Hydrate", 5)
	if own, _ := e.svc.OwnsReward(e.ctx, c.ID, foreign); own {
		t.Fatal("foreign reward owned")
	}
}

func TestDisconnect(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	r100 := e.fakeRewards()["Auction 100"]
	e.ingest.setOpen("", 2)
	e.ingest.setOpen(r100.ID, 2)

	req, _ := http.NewRequest(http.MethodDelete, e.srv.URL+"/api/v1/integrations/twitch", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var bad dto.ErrorBody
	_ = json.NewDecoder(resp.Body).Decode(&bad)
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || bad.Code != dto.CodeUnsettledRedemptions || bad.Count == nil || *bad.Count != 2 {
		t.Fatalf("unforced: %d %+v", resp.StatusCode, bad)
	}
	// No inbox rows behind the fake's count: all of it is "in progress", and the split adds up.
	if bad.Ended == nil || bad.Live == nil || bad.InProgress == nil || *bad.Ended != 0 || *bad.Live != 0 || *bad.InProgress != 2 {
		t.Fatalf("split: %v %v %v", bad.Ended, bad.Live, bad.InProgress)
	}

	req, _ = http.NewRequest(http.MethodDelete, e.srv.URL+"/api/v1/integrations/twitch?force=true", nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("forced: %d", resp.StatusCode)
	}
	if n := e.count(`SELECT count(*) FROM integration_connections`); n != 0 {
		t.Fatal("row kept")
	}
	for _, s := range e.fake.Subscriptions() {
		if s.Condition.BroadcasterUserID == twitchtest.DefaultUserID {
			t.Fatalf("subscription left: %+v", s)
		}
	}
	fr := e.fakeRewards()
	if r, ok := fr["Auction 100"]; !ok || r.IsEnabled {
		t.Fatalf("reward with open redemptions: %+v %v", r, ok)
	}
	if len(fr) != 1 {
		t.Fatalf("rewards left: %v", fr)
	}
	if e.fake.UserTokens(twitchtest.DefaultUserID) != 0 {
		t.Fatal("tokens not revoked")
	}
	if _, ok, _ := e.svc.ByBroadcaster(e.ctx, twitchtest.DefaultUserID); ok {
		t.Fatal("directory still knows the channel")
	}

	// List shows not connected; connecting again adopts the disabled leftover by title.
	resp, err = http.Get(e.srv.URL + "/api/v1/integrations")
	if err != nil {
		t.Fatal(err)
	}
	var list dto.IntegrationList
	_ = json.NewDecoder(resp.Body).Decode(&list)
	resp.Body.Close()
	if len(list.Items) != 1 || list.Items[0].Connected || list.Items[0].Provider != "twitch" {
		t.Fatalf("list = %+v", list)
	}
	e.connect()
	fr = e.fakeRewards()
	if len(fr) != 4 || !fr["Auction 100"].IsEnabled || fr["Auction 100"].ID != r100.ID {
		t.Fatalf("after reconnect: %+v", fr)
	}
	_ = c
}

func TestRateLimits(t *testing.T) {
	e := newEnv(t)
	e.connect()
	e.svc.rewardsLimit = httpx.NewKeyLimiter(2*time.Second, 3)
	e.svc.connectLimit = httpx.NewKeyLimiter(12*time.Second, 5)
	cur := e.getRewards()
	codes := []int{}
	for range 4 {
		status, got, _ := e.putRewards(write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#9147FF"}))
		codes = append(codes, status)
		if status == http.StatusOK {
			cur = got
		}
	}
	if codes[2] != http.StatusOK || codes[3] != http.StatusTooManyRequests {
		t.Fatalf("rewards PUT statuses %v", codes)
	}
	e.svc.checkLimit = httpx.NewKeyLimiter(10*time.Second, 1)
	e.svc.listeningLimit = httpx.NewKeyLimiter(2*time.Second, 3)
	send := func(method, path, body string) int {
		req, _ := http.NewRequest(method, e.srv.URL+path, bytes.NewReader([]byte(body)))
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if a, b := send(http.MethodPost, "/api/v1/integrations/twitch/check", ""), send(http.MethodPost, "/api/v1/integrations/twitch/check", ""); a != http.StatusAccepted || b != http.StatusTooManyRequests {
		t.Fatalf("check statuses %d %d", a, b)
	}
	codes = nil
	for range 4 {
		codes = append(codes, send(http.MethodPut, "/api/v1/integrations/twitch/listening", `{"listening":true}`))
	}
	if codes[2] != http.StatusOK || codes[3] != http.StatusTooManyRequests {
		t.Fatalf("listening statuses %v", codes)
	}
	b := e.browser()
	for i := range 6 {
		resp := e.get(b, e.srv.URL+"/api/v1/integrations/twitch/connect")
		loc := resp.Header.Get("Location")
		if limited := contains(loc, "twitch_error=rate_limited"); limited != (i == 5) {
			t.Fatalf("connect %d → %s", i+1, loc)
		}
	}
}

// Never delete a reward Twitch still has UNFULFILLED redemptions of, even when our inbox has
// none (review H2): they are ingested and the reward stays retiring, hidden.
func TestRetireChecksTwitchForOpenRedemptions(t *testing.T) {
	e := newEnv(t)
	e.connect()
	r5000 := e.fakeRewards()["Auction 5000"]
	missed, err := e.fake.Redeem(twitchtest.RedeemRequest{RewardID: r5000.ID, Force: true, UserInput: "missed"})
	if err != nil {
		t.Fatal(err)
	}
	cur := e.getRewards()
	if status, got, _ := e.putRewards(write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#9147FF"})); status != http.StatusOK ||
		byCost(got.Rewards)[5000].State != rewardRetiring {
		t.Fatalf("PUT: %d %+v", status, got)
	}
	if red, _ := e.fake.Redemption(missed); red.Status != "UNFULFILLED" {
		t.Fatalf("missed redemption is %s", red.Status)
	}
	if r, ok := e.fakeRewards()["Auction 5000"]; !ok || r.IsEnabled {
		t.Fatalf("reward: %+v %v", r, ok)
	}
	if _, ok := e.ingest.inserted[missed]; !ok {
		t.Fatal("missed redemption not ingested")
	}
	// Settled on Twitch (refunded by the inbox): the next pass deletes the reward.
	if err := e.fake.SetRedemptionStatus(missed, "CANCELED"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ApplyRewards(e.ctx, e.conn().ID, true); err != nil {
		t.Fatal(err)
	}
	if _, ok := e.fakeRewards()["Auction 5000"]; ok {
		t.Fatal("settled retiring reward not deleted")
	}
}

// A reward whose last full update was refused still follows the binding and the listening
// switch (review M2), with one PATCH per reward on a timer change.
func TestErroredRewardFollowsTheBinding(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	cur := e.getRewards()
	w := write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#9147FF"}, dto.TwitchRewardSpec{Cost: 500, Color: "#9147FF"},
		dto.TwitchRewardSpec{Cost: 1000, Color: "#9147FF"}, dto.TwitchRewardSpec{Cost: 5000, Color: "#9147FF"})
	w.Prompt = "A new prompt"
	e.fake.FailNext(http.MethodPatch, "/helix/channel_points/custom_rewards", http.StatusBadRequest, 1)
	status, got, _ := e.putRewards(w)
	if status != http.StatusOK || byCost(got.Rewards)[100].ErrorCode != rewardRejected {
		t.Fatalf("PUT: %+v", got)
	}
	if _, err := e.pool.Exec(e.ctx, `UPDATE integration_connections SET open = true WHERE id = $1`, c.ID); err != nil {
		t.Fatal(err)
	}
	patches := e.fake.CountCalls(http.MethodPatch, "/helix/channel_points/custom_rewards")
	gets := e.fake.CountCalls(http.MethodGet, "/helix/channel_points/custom_rewards")
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	for title, r := range e.fakeRewards() {
		if r.IsPaused {
			t.Fatalf("%s still paused while open", title)
		}
	}
	if e.fake.CountCalls(http.MethodGet, "/helix/channel_points/custom_rewards") != gets {
		t.Fatal("the timer change read every reward")
	}
	if n := e.fake.CountCalls(http.MethodPatch, "/helix/channel_points/custom_rewards") - patches; n > 4 {
		t.Fatalf("%d PATCHes", n)
	}
	if err := e.svc.SetListening(e.ctx, e.userID, false); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, false); err != nil {
		t.Fatal(err)
	}
	for title, r := range e.fakeRewards() {
		if r.IsEnabled {
			t.Fatalf("%s visible while not listening", title)
		}
	}
}

// PUT /rewards answers within its budget; what is not applied yet is pending and finished by
// the job (review M4).
func TestSaveAnswersWithinBudget(t *testing.T) {
	e := newEnv(t)
	c := e.connect()
	e.svc.opts.RewardsBudget = time.Millisecond
	cur := e.getRewards()
	start := time.Now()
	status, got, _ := e.putRewards(write(cur, dto.TwitchRewardSpec{Cost: 100, Color: "#9147FF"}, dto.TwitchRewardSpec{Cost: 42, Color: "#9147FF"}))
	if status != http.StatusOK || byCost(got.Rewards)[42].State != rewardPending {
		t.Fatalf("PUT: %d %+v", status, got)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %s", d)
	}
	if e.count(`SELECT count(*) FROM river_job WHERE kind = 'twitch.rewards.apply' AND (args->>'full')::boolean`) == 0 {
		t.Fatal("no job to finish the save")
	}
	if err := e.svc.ApplyRewards(e.ctx, c.ID, true); err != nil {
		t.Fatal(err)
	}
	if r := byCost(e.getRewards().Rewards)[42]; r.State != rewardOK {
		t.Fatalf("after the job: %+v", r)
	}
}
