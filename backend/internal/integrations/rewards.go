package integrations

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db"
	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/eventsub"
)

// Reward set rules (m3-design §5.4).
const (
	maxPrefix     = 30
	maxTitle      = 45
	maxPrompt     = 200
	maxSetRewards = 20
	minCost       = 1
	maxCost       = 1_000_000_000
	twitchLimit   = 50 // custom rewards per channel
)

var colorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

func rewardTitle(prefix string, cost int64) string { return prefix + " " + strconv.FormatInt(cost, 10) }

// RewardSpec is one reward of a saved set.
type RewardSpec struct {
	Cost  int64
	Color string
}

// RewardSet is a reward set to save (PUT /rewards).
type RewardSet struct {
	Version       int
	Prefix        string
	InputRequired bool
	Prompt        string
	BindToTimer   bool
	Rewards       []RewardSpec
}

// SetError is a refused save: Code is the API error code.
type SetError struct {
	Code    string // invalid | title_too_long | conflict
	Message string
	Version int // current config version (conflict)
}

func (e *SetError) Error() string { return e.Code + ": " + e.Message }

// validateSet checks and normalises a set (colours upper-case, prefix and prompt cleaned).
func validateSet(in RewardSet) (RewardSet, error) {
	prefix, err := auction.CleanText("prefix", in.Prefix, maxPrefix)
	if err != nil {
		return in, &SetError{Code: "invalid", Message: err.Error()}
	}
	in.Prefix = prefix
	prompt := strings.TrimSpace(in.Prompt)
	if !utf8.ValidString(prompt) || strings.ContainsFunc(prompt, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return in, &SetError{Code: "invalid", Message: "prompt contains invalid characters"}
	}
	if utf8.RuneCountInString(prompt) > maxPrompt {
		return in, &SetError{Code: "invalid", Message: fmt.Sprintf("prompt is longer than %d characters", maxPrompt)}
	}
	if in.InputRequired && prompt == "" {
		return in, &SetError{Code: "invalid", Message: "a prompt is required when viewers must enter text"}
	}
	in.Prompt = prompt
	if len(in.Rewards) < 1 || len(in.Rewards) > maxSetRewards {
		return in, &SetError{Code: "invalid", Message: fmt.Sprintf("the set needs 1 to %d rewards", maxSetRewards)}
	}
	seen := map[int64]bool{}
	for i, r := range in.Rewards {
		if r.Cost < minCost || r.Cost > maxCost {
			return in, &SetError{Code: "invalid", Message: fmt.Sprintf("cost must be %d to %d", minCost, maxCost)}
		}
		if seen[r.Cost] {
			return in, &SetError{Code: "invalid", Message: "costs must be distinct"}
		}
		seen[r.Cost] = true
		if !colorPattern.MatchString(r.Color) {
			return in, &SetError{Code: "invalid", Message: "colour must be #RRGGBB"}
		}
		in.Rewards[i].Color = strings.ToUpper(r.Color)
		if utf8.RuneCountInString(rewardTitle(prefix, r.Cost)) > maxTitle {
			return in, &SetError{Code: rewardTitleTooLong, Message: fmt.Sprintf("titles are at most %d characters", maxTitle)}
		}
	}
	return in, nil
}

// SaveRewards stores a new reward set (m3-design §5.4) and then applies it on Twitch within
// the budget; rows not reached stay pending and twitch.rewards.apply finishes them.
func (s *Service) SaveRewards(ctx context.Context, streamerID string, in RewardSet) error {
	set, err := validateSet(in)
	if err != nil {
		return err
	}
	var connID, streamer string
	var version int
	err = db.InTx(ctx, s.opts.Pool, func(tx pgx.Tx) error {
		c, err := scanConn(tx.QueryRow(ctx, `SELECT `+connColumns+` FROM integration_connections
			WHERE streamer_id = $1 AND provider = 'twitch' FOR UPDATE`, streamerID))
		if err != nil {
			return err
		}
		connID, streamer = c.ID, c.StreamerID
		if set.Version != c.ConfigVersion {
			return &SetError{Code: "conflict", Message: "the reward set changed meanwhile", Version: c.ConfigVersion}
		}
		cfg, _ := json.Marshal(rewardConfig{Prefix: set.Prefix, InputRequired: set.InputRequired, Prompt: set.Prompt, BindToTimer: set.BindToTimer})
		if err := tx.QueryRow(ctx, `UPDATE integration_connections SET config = $2, config_version = config_version + 1,
			version = version + 1, updated_at = now() WHERE id = $1 RETURNING version`, c.ID, cfg).Scan(&version); err != nil {
			return err
		}
		rows, err := s.rewards(ctx, tx, c.ID)
		if err != nil {
			return err
		}
		byCost := map[int64]reward{}
		for _, r := range rows {
			byCost[r.Cost] = r
		}
		want := map[int64]bool{}
		for pos, spec := range set.Rewards {
			want[spec.Cost] = true
			title := rewardTitle(set.Prefix, spec.Cost)
			if r, ok := byCost[spec.Cost]; ok {
				// Kept (or brought back from retiring): pending until applied; a reward deleted
				// on Twitch is recreated by this save.
				if _, err := tx.Exec(ctx, `UPDATE twitch_rewards SET color = $2, title = $3, position = $4,
					state = 'pending', error_code = NULL, updated_at = now() WHERE id = $1`, r.ID, spec.Color, title, pos); err != nil {
					return err
				}
				continue
			}
			if _, err := tx.Exec(ctx, `INSERT INTO twitch_rewards (id, connection_id, cost, color, title, position, state)
				VALUES ($1, $2, $3, $4, $5, $6, 'pending')`, s.opts.NewID(), c.ID, spec.Cost, spec.Color, title, pos); err != nil {
				return err
			}
		}
		for _, r := range rows {
			if want[r.Cost] || r.State == rewardRetiring {
				continue // kept, or already retiring (a PUT that omits it leaves it as it is)
			}
			if r.TwitchID == "" {
				if _, err := tx.Exec(ctx, `DELETE FROM twitch_rewards WHERE id = $1`, r.ID); err != nil {
					return err
				}
				continue
			}
			// Removed from the set: retiring until Twitch has no open redemptions of it.
			if _, err := tx.Exec(ctx, `UPDATE twitch_rewards SET state = 'retiring', error_code = NULL,
				position = 1000 + position, updated_at = now() WHERE id = $1`, r.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	s.notify(streamer, version) // other tabs see the rows pending

	budget, cancel := context.WithTimeout(ctx, s.opts.RewardsBudget)
	defer cancel()
	deadline := s.now().Add(s.opts.RewardsBudget)
	var syncErr error
	ok, lerr := s.withConnLock(budget, connID, 3*time.Second, func() error {
		syncErr = s.syncRewards(budget, connID, syncFull|syncRecreate, deadline)
		return nil
	})
	switch {
	case lerr != nil && budget.Err() == nil:
		s.opts.Logger.WarnContext(ctx, "integrations: rewards lock", "err", lerr)
		fallthrough
	case !ok, syncErr != nil:
		// A dead grant is marked by the token store (guarded); anything else is finished by
		// a full apply. Rows the save still has to (re)create are pending, which every full
		// pass creates (review L14).
		if !errors.Is(syncErr, twitch.ErrNeedsReauth) {
			if err := s.enqueue(ctx, nil, ApplyArgs{ConnectionID: connID, Seq: s.now().UnixNano(), Full: true}); err != nil {
				s.opts.Logger.WarnContext(ctx, "integrations: enqueue rewards apply", "err", err)
			}
		}
	}
	s.changed(ctx, connID)
	return nil
}

// ApplyRewards is twitch.rewards.apply: apply the binding flags (or, when full or when a
// row needs it, the whole set) and repeat while open/listening/config change (≤ 5 rounds).
func (s *Service) ApplyRewards(ctx context.Context, connID string, full bool) error {
	if !s.Configured() {
		return errNotConfigured
	}
	var syncErr error
	ok, err := s.withConnLock(ctx, connID, 10*time.Second, func() error {
		mode := syncFlags
		if full {
			mode = syncFull
		}
		for range 5 {
			before, err := s.connByID(ctx, s.opts.Pool, connID)
			if err != nil {
				syncErr = err
				return nil
			}
			if !before.hasTokens() {
				return nil
			}
			if syncErr = s.syncRewards(ctx, connID, mode, time.Time{}); syncErr != nil {
				return nil
			}
			after, err := s.connByID(ctx, s.opts.Pool, connID)
			if err != nil {
				syncErr = err
				return nil
			}
			if after.Open == before.Open && after.Listening == before.Listening && after.ConfigVersion == before.ConfigVersion {
				return nil
			}
			mode = syncFlags
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !ok {
		return errSnooze{after: time.Second}
	}
	switch {
	case errors.Is(syncErr, twitch.ErrNeedsReauth):
		return nil // a dead grant is marked by the token store (guarded)
	case errors.Is(syncErr, twitch.ErrUnavailable):
		// Also when only some rewards failed (review M10): the status shows it, and the job
		// is retried with River's growing backoff and attempt limit, not snoozed forever.
		s.markUnavailable(ctx, connID)
	}
	// A rate limit snoozes until Twitch's reset (jobResult); anything else is retried.
	return syncErr
}

type syncMode int

const (
	syncFlags    syncMode = 0
	syncFull     syncMode = 1 << iota // read every reward from Twitch, create/update/delete
	syncRecreate                      // a save: recreate rewards deleted on Twitch, retry errors
)

// errRewardsRetry: some rows could not be applied now (Twitch unavailable, rate limited, or
// the budget ran out); a job retries. syncRewards returns it as a *retryError, which also
// matches the Twitch error that caused it (errors.Is ErrUnavailable, errors.As *RateLimited).
var errRewardsRetry = errors.New("integrations: rewards need another pass")

type retryError struct{ cause error } // cause nil: the budget ran out

func (e *retryError) Error() string {
	if e.cause == nil {
		return errRewardsRetry.Error()
	}
	return errRewardsRetry.Error() + ": " + e.cause.Error()
}
func (e *retryError) Is(target error) bool { return target == errRewardsRetry }
func (e *retryError) Unwrap() error        { return e.cause }

// retryState collects whether a pass must be retried and the first Twitch error why.
type retryState struct {
	retry bool
	cause error
}

func (r *retryState) mark(cause error) {
	r.retry = true
	if r.cause == nil {
		r.cause = cause
	}
}

func (r *retryState) err() error {
	if !r.retry {
		return nil
	}
	return &retryError{cause: r.cause}
}

// desiredFlags is the binding (m3-design §5.5): listening off hides the reward; otherwise it
// is visible and paused while bound and no auction is open. Retiring rewards are hidden.
func desiredFlags(c conn, r reward) (enabled, paused bool) {
	paused = c.Config.BindToTimer && !c.Open
	if r.State == rewardRetiring || !c.Listening {
		return false, paused
	}
	return true, paused
}

// syncRewards brings Twitch to our rows. Must run under withConnLock. deadline zero = none.
func (s *Service) syncRewards(ctx context.Context, connID string, mode syncMode, deadline time.Time) error {
	c, err := s.connByID(ctx, s.opts.Pool, connID)
	if err != nil {
		return err
	}
	if !c.hasTokens() {
		return nil
	}
	rows, err := s.rewards(ctx, s.opts.Pool, connID)
	if err != nil {
		return err
	}
	if mode&syncFull == 0 {
		for _, r := range rows {
			// Only a reward still to be created needs the full pass; flags of every other
			// reward on Twitch (also errored and retiring ones) are applied directly, so a
			// timer start is one PATCH per reward. Retiring rewards are deleted by full passes
			// (save, reconcile).
			if r.TwitchID == "" && (r.State == rewardPending || r.State == rewardError && r.ErrorCode == rewardUnavailable) {
				mode |= syncFull
				break
			}
		}
	}
	u := s.client.ForConnection(connID)
	if mode&syncFull == 0 {
		return s.applyFlags(ctx, c, rows, u)
	}

	all, err := u.GetCustomRewards(ctx, false)
	if errors.Is(err, twitch.ErrNotAffiliate) {
		for _, r := range rows {
			s.setRewardError(ctx, r.ID, rewardRejected)
		}
		return nil
	}
	if err != nil {
		return err
	}
	onTwitch := map[string]twitch.Reward{}
	for _, t := range all {
		onTwitch[t.ID] = t
	}
	ours := map[string]bool{}
	for _, r := range rows {
		if r.TwitchID != "" {
			ours[r.TwitchID] = true
		}
	}
	// manageable reports whether we may change reward id (only rewards our client created):
	// one listing per pass, and its errors abort the pass (review M15), so a failed lookup
	// never turns our own reward into a title collision.
	var own map[string]bool
	manageable := func(id string) (bool, error) {
		if own == nil {
			list, err := u.GetCustomRewards(ctx, true)
			if err != nil {
				return false, err
			}
			own = make(map[string]bool, len(list))
			for _, t := range list {
				own[t.ID] = true
			}
		}
		return own[id], nil
	}
	// gone records that a row's reward is no longer on Twitch: a save recreates it (pending,
	// which every full pass creates, so a job finishes it if the budget runs out — review
	// L14); otherwise it is missing until the streamer's next save.
	gone := func(r *reward) error {
		r.TwitchID, r.State, r.ErrorCode = "", rewardMissing, rewardDeletedOnTwitch
		if mode&syncRecreate != 0 {
			r.State, r.ErrorCode = rewardPending, ""
		}
		return s.saveReward(ctx, *r, nil)
	}
	// Rewards gone from Twitch are missing; manageable rewards of ours that lost their row
	// (a disconnect that could not delete them) are adopted by title.
	for i := range rows {
		r := &rows[i]
		if r.TwitchID != "" {
			if _, ok := onTwitch[r.TwitchID]; !ok {
				if r.State == rewardRetiring {
					if err := s.deleteRewardRow(ctx, r.ID); err != nil {
						return err
					}
					r.State = "deleted"
					continue
				}
				if err := gone(r); err != nil {
					return err
				}
			}
			continue
		}
		if r.State == rewardRetiring {
			continue
		}
		for _, t := range all {
			if ours[t.ID] || !strings.EqualFold(t.Title, r.Title) {
				continue
			}
			ok, err := manageable(t.ID)
			if err != nil {
				return err
			}
			if ok {
				r.TwitchID = t.ID
				ours[t.ID] = true
				if err := s.saveReward(ctx, *r, nil); err != nil {
					return err
				}
				break
			}
		}
	}

	// Pre-checks: the 50-reward limit and title collisions with rewards that are not ours.
	// Retiring rewards first: deleting them frees slots for new ones.
	slices.SortStableFunc(rows, func(a, b reward) int {
		return cmp.Compare(boolRank(a.State != rewardRetiring), boolRank(b.State != rewardRetiring))
	})
	// wantTitle is the title each of our rewards on Twitch has after this pass. A title one of
	// them gives up is free once it is renamed, so a row that needs it waits for the rename
	// (review L13: a title swap within one save is not a collision).
	wantTitle := map[string]string{}
	for _, r := range rows {
		if r.TwitchID == "" || r.State == rewardRetiring || r.State == "deleted" {
			continue
		}
		want := r.Title
		if t, ok := onTwitch[r.TwitchID]; ok && mode&syncRecreate == 0 && r.State == rewardOK {
			want = t.Title // not a save: Twitch wins (adopted below)
		}
		wantTitle[r.TwitchID] = want
	}
	// clash reports whether title is taken on Twitch by a reward other than exceptID; later:
	// by one of ours that this pass renames first (on the final pass it is taken).
	clash := func(title, exceptID string, final bool) (taken, later bool) {
		for _, t := range all {
			if t.ID == exceptID || !strings.EqualFold(t.Title, title) {
				continue
			}
			if want, mine := wantTitle[t.ID]; mine && !strings.EqualFold(want, title) && !final {
				return false, true
			}
			return true, false
		}
		return false, false
	}
	// seen records a reward as Twitch now has it (titles of later pre-checks).
	seen := func(t twitch.Reward) {
		for k := range all {
			if all[k].ID == t.ID {
				all[k] = t
				return
			}
		}
		all = append(all, t)
	}
	slots := twitchLimit - len(all)
	var retry retryState
	var process func(r *reward, final bool) (later bool, err error)
	process = func(r *reward, final bool) (bool, error) {
		if r.State == rewardRetiring {
			deleted, err := s.retire(ctx, c, *r, onTwitch, u)
			if err != nil {
				if code, again := rewardErrorCode(err); code != "" {
					// One reward's refusal must not stop the others; it is retried later.
					s.opts.Logger.WarnContext(ctx, "integrations: retire reward", "code", code, "message", twitch.Message(err))
					if again {
						retry.mark(err)
					}
					return false, nil
				}
				return false, err
			}
			if deleted {
				slots++
				all = slices.DeleteFunc(all, func(t twitch.Reward) bool { return t.ID == r.TwitchID })
			}
			return false, nil
		}
		if r.TwitchID == "" {
			if (r.State == rewardMissing || r.State == rewardError && r.ErrorCode != rewardUnavailable) && mode&syncRecreate == 0 {
				return false, nil // waits for the streamer's next save
			}
			taken, later := clash(r.Title, "", final)
			if later {
				return true, nil
			}
			if taken {
				s.setRewardError(ctx, r.ID, rewardTitleTaken)
				return false, nil
			}
			if slots <= 0 {
				s.setRewardError(ctx, r.ID, rewardLimit)
				return false, nil
			}
			created, err := u.CreateCustomReward(ctx, s.rewardFields(c, *r, true))
			if err != nil {
				if code, again := rewardErrorCode(err); code != "" {
					s.setRewardError(ctx, r.ID, code)
					if again {
						retry.mark(err)
					}
					return false, nil
				}
				return false, err
			}
			slots--
			r.TwitchID, r.State, r.ErrorCode = created.ID, rewardOK, ""
			ours[created.ID] = true
			wantTitle[created.ID] = created.Title
			seen(created)
			return false, s.saveReward(ctx, *r, &created)
		}
		t := onTwitch[r.TwitchID]
		if mode&syncRecreate == 0 && r.State == rewardOK {
			// Not a save: Twitch wins for title, cost and colour (m3-design §5.4).
			if err := s.adopt(ctx, r, t); err != nil {
				return false, err
			}
		}
		taken, later := clash(r.Title, r.TwitchID, final)
		if later {
			return true, nil
		}
		if taken {
			s.setRewardError(ctx, r.ID, rewardTitleTaken)
			r.State = rewardError
			again, err := s.patchFlags(ctx, c, *r, &t, u)
			if again != nil {
				retry.mark(again)
			}
			return false, err
		}
		patch, needed := s.diff(c, *r, t)
		if !needed {
			r.State, r.ErrorCode = rewardOK, ""
			return false, s.saveReward(ctx, *r, &t)
		}
		updated, err := u.UpdateCustomReward(ctx, r.TwitchID, patch)
		if err != nil {
			if errors.Is(err, twitch.ErrNotFound) {
				old := r.TwitchID
				all = slices.DeleteFunc(all, func(t twitch.Reward) bool { return t.ID == old })
				slots++ // it no longer counts against the limit
				delete(wantTitle, old)
				if err := gone(r); err != nil {
					return false, err
				}
				if r.State == rewardPending {
					return process(r, final) // a save: create it again now
				}
				return false, nil
			}
			if code, again := rewardErrorCode(err); code != "" {
				s.setRewardError(ctx, r.ID, code)
				if again {
					retry.mark(err)
					return false, nil
				}
				// The rest was refused (e.g. AutoMod on the prompt): the binding still
				// applies, with a flags-only PATCH.
				r.State = rewardError
				fAgain, err := s.patchFlags(ctx, c, *r, &t, u)
				if fAgain != nil {
					retry.mark(fAgain)
				}
				return false, err
			}
			return false, err
		}
		r.State, r.ErrorCode = rewardOK, ""
		seen(updated)
		return false, s.saveReward(ctx, *r, &updated)
	}
	var later []int
	for i := range rows {
		if rows[i].State == "deleted" {
			continue
		}
		if deadlinePassed(s, deadline) {
			retry.mark(nil)
			break
		}
		wait, err := process(&rows[i], false)
		if err != nil {
			return err
		}
		if wait {
			later = append(later, i)
		}
	}
	for _, i := range later {
		if deadlinePassed(s, deadline) {
			retry.mark(nil)
			break
		}
		if _, err := process(&rows[i], true); err != nil {
			return err
		}
	}
	return retry.err()
}

func deadlinePassed(s *Service, deadline time.Time) bool {
	return !deadline.IsZero() && !s.now().Before(deadline)
}

func retryable(err error) bool {
	var rl *twitch.RateLimited
	return errors.Is(err, twitch.ErrUnavailable) || errors.As(err, &rl)
}

// rewardErrorCode maps a Twitch error on one reward to its row code; again means a job
// should retry. "" = not a per-row error (abort).
func rewardErrorCode(err error) (code string, again bool) {
	var rej *twitch.Rejected
	switch {
	case retryable(err):
		return rewardUnavailable, true
	case errors.Is(err, twitch.ErrNotManageable), errors.Is(err, twitch.ErrNotAffiliate):
		return rewardNotManageable, false
	case errors.As(err, &rej):
		m := strings.ToUpper(rej.Message)
		switch {
		case strings.Contains(m, "DUPLICATE"):
			return rewardTitleTaken, false
		case strings.Contains(m, "TOO_MANY") || strings.Contains(m, "MAXIMUM"):
			return rewardLimit, false
		case strings.Contains(m, "COST"):
			return rewardCostInvalid, false
		case strings.Contains(m, "TITLE") && strings.Contains(m, "LONG"):
			return rewardTitleTooLong, false
		}
		return rewardRejected, false
	}
	return "", false
}

// rewardFields are the full fields of a reward (create) or of a PATCH.
func (s *Service) rewardFields(c conn, r reward, create bool) twitch.RewardFields {
	enabled, paused := desiredFlags(c, r)
	f := twitch.RewardFields{
		Title: twitch.Ptr(r.Title), Cost: twitch.Ptr(r.Cost), BackgroundColor: twitch.Ptr(r.Color),
		Prompt: twitch.Ptr(c.Config.Prompt), IsUserInputRequired: twitch.Ptr(c.Config.InputRequired),
		ShouldRedemptionsSkipRequestQueue: twitch.Ptr(false), // refunds need UNFULFILLED
		IsEnabled:                         twitch.Ptr(enabled), IsPaused: twitch.Ptr(paused),
	}
	if create {
		f.IsMaxPerStreamEnabled, f.IsMaxPerUserPerStreamEnabled, f.IsGlobalCooldownEnabled = twitch.Ptr(false), twitch.Ptr(false), twitch.Ptr(false)
	}
	return f
}

// diff returns the PATCH that makes t match the row and the config, if any field differs.
func (s *Service) diff(c conn, r reward, t twitch.Reward) (twitch.RewardFields, bool) {
	want := s.rewardFields(c, r, false)
	var p twitch.RewardFields
	needed := false
	if t.Title != r.Title {
		p.Title, needed = want.Title, true
	}
	if t.Cost != r.Cost {
		p.Cost, needed = want.Cost, true
	}
	if !strings.EqualFold(t.BackgroundColor, r.Color) {
		p.BackgroundColor, needed = want.BackgroundColor, true
	}
	if t.Prompt != c.Config.Prompt {
		p.Prompt, needed = want.Prompt, true
	}
	if t.IsUserInputRequired != c.Config.InputRequired {
		p.IsUserInputRequired, needed = want.IsUserInputRequired, true
	}
	if t.ShouldRedemptionsSkipRequestQueue {
		p.ShouldRedemptionsSkipRequestQueue, needed = twitch.Ptr(false), true
	}
	if t.IsEnabled != *want.IsEnabled {
		p.IsEnabled, needed = want.IsEnabled, true
	}
	if t.IsPaused != *want.IsPaused {
		p.IsPaused, needed = want.IsPaused, true
	}
	return p, needed
}

// applyFlags is the fast path of the binding: PATCH the flags of every reward on Twitch
// whose stored flags differ from the desired ones, whatever its state (a reward whose last
// full update failed must still follow the timer and the listening switch).
func (s *Service) applyFlags(ctx context.Context, c conn, rows []reward, u *twitch.User) error {
	var retry retryState
	for _, r := range rows {
		if r.TwitchID == "" || r.State == rewardMissing {
			continue
		}
		again, err := s.patchFlags(ctx, c, r, nil, u)
		if err != nil {
			return err
		}
		if again != nil {
			retry.mark(again)
		}
	}
	return retry.err()
}

// patchFlags PATCHes is_enabled/is_paused of one reward to the binding when they differ from
// seen (as Twitch has them) or, without seen, from the stored flags. It keeps the row's state
// and error code (only the flags are written). again is a Twitch error to retry later.
func (s *Service) patchFlags(ctx context.Context, c conn, r reward, seen *twitch.Reward, u *twitch.User) (again, err error) {
	enabled, paused := desiredFlags(c, r)
	curEnabled, curPaused := r.Enabled, r.Paused
	if seen != nil {
		curEnabled, curPaused = &seen.IsEnabled, &seen.IsPaused
	}
	var p twitch.RewardFields
	if curEnabled == nil || *curEnabled != enabled {
		p.IsEnabled = twitch.Ptr(enabled)
	}
	if curPaused == nil || *curPaused != paused {
		p.IsPaused = twitch.Ptr(paused)
	}
	if p.IsEnabled == nil && p.IsPaused == nil {
		return nil, nil
	}
	updated, err := u.UpdateCustomReward(ctx, r.TwitchID, p)
	switch {
	case errors.Is(err, twitch.ErrNotFound) && r.State == rewardRetiring:
		return nil, s.deleteRewardRow(ctx, r.ID) // already gone: nothing left to retire (review L15)
	case errors.Is(err, twitch.ErrNotFound):
		r.TwitchID, r.State, r.ErrorCode = "", rewardMissing, rewardDeletedOnTwitch
		return nil, s.saveReward(ctx, r, nil)
	case err != nil:
		code, retry := rewardErrorCode(err)
		if code == "" {
			return nil, err
		}
		if r.State != rewardRetiring {
			s.setRewardError(ctx, r.ID, code)
		}
		if retry {
			return err, nil
		}
		return nil, nil
	}
	_, err = s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET is_enabled = $2, is_paused = $3, synced_at = now(),
		updated_at = now() WHERE id = $1`, r.ID, updated.IsEnabled, updated.IsPaused)
	return nil, err
}

// retire deletes a retiring reward only when nothing of it is UNFULFILLED: deleting a reward
// makes Twitch fulfil its UNFULFILLED redemptions, so the viewers' points would be spent with
// no bid (I1). It is hidden first; then our inbox (OpenCount) and Twitch itself must both show
// no open redemption. Ones Twitch has and we never received are ingested (they are then
// delivered or refunded like any other) and the reward stays retiring.
func (s *Service) retire(ctx context.Context, c conn, r reward, onTwitch map[string]twitch.Reward, u *twitch.User) (deleted bool, err error) {
	if t, ok := onTwitch[r.TwitchID]; ok && t.IsEnabled {
		updated, err := u.UpdateCustomReward(ctx, r.TwitchID, twitch.RewardFields{IsEnabled: twitch.Ptr(false)})
		if errors.Is(err, twitch.ErrNotFound) {
			return true, s.deleteRewardRow(ctx, r.ID)
		}
		if err != nil {
			return false, err
		}
		if err := s.saveReward(ctx, r, &updated); err != nil {
			return false, err
		}
	} else if ok {
		if err := s.saveReward(ctx, r, &t); err != nil {
			return false, err
		}
	}
	if s.ingest == nil {
		return false, nil
	}
	open, err := s.ingest.OpenCount(ctx, c.ID, r.TwitchID)
	if err != nil || open > 0 {
		return false, err
	}
	settled, err := s.settledOnTwitch(ctx, c, u, r.TwitchID, true)
	if err != nil || !settled {
		return false, err
	}
	if err := u.DeleteCustomReward(ctx, r.TwitchID); err != nil && !errors.Is(err, twitch.ErrNotFound) {
		if code, _ := rewardErrorCode(err); code == rewardNotManageable {
			return false, s.deleteRewardRow(ctx, r.ID) // not ours to delete: forget it
		}
		return false, err
	}
	return true, s.deleteRewardRow(ctx, r.ID)
}

// settledOnTwitch reports whether Twitch lists no UNFULFILLED redemption of the reward (a
// reward that is gone counts as settled). With ingest set, the ones it lists are inserted
// through Ingest.Insert (idempotent).
func (s *Service) settledOnTwitch(ctx context.Context, c conn, u *twitch.User, rewardID string, ingest bool) (bool, error) {
	after, found := "", 0
	for range 1000 {
		page, cursor, err := u.ListRedemptions(ctx, rewardID, twitch.StatusUnfulfilled, after)
		if errors.Is(err, twitch.ErrNotFound) {
			return true, nil
		}
		if err != nil {
			return false, err
		}
		found += len(page)
		if !ingest || s.ingest == nil {
			break
		}
		for _, red := range page {
			raw, _ := json.Marshal(red)
			if _, err := s.ingest.Insert(ctx, c.public(), red.Event(), raw); err != nil {
				return false, err
			}
		}
		if cursor == "" || len(page) == 0 {
			break
		}
		after = cursor
	}
	if found > 0 {
		s.opts.Logger.InfoContext(ctx, "twitch reward has unfulfilled redemptions; kept", "connection_id", c.ID, "count", found)
	}
	return found == 0, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}

// saveReward writes a row's sync state; seen (if given) is the reward as Twitch returned it.
func (s *Service) saveReward(ctx context.Context, r reward, seen *twitch.Reward) error {
	var enabled, paused *bool
	var synced *time.Time
	if seen != nil {
		enabled, paused = &seen.IsEnabled, &seen.IsPaused
		now := s.now()
		synced = &now
	}
	_, err := s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET twitch_reward_id = NULLIF($2, ''), state = $3,
		error_code = NULLIF($4, ''), is_enabled = COALESCE($5, is_enabled), is_paused = COALESCE($6, is_paused),
		synced_at = COALESCE($7, synced_at), updated_at = now()
		WHERE id = $1`, r.ID, r.TwitchID, r.State, r.ErrorCode, enabled, paused, synced)
	if db.IsUniqueViolation(err, "twitch_rewards_twitch_id_key") {
		return nil // another row already holds that Twitch reward
	}
	return err
}

func (s *Service) setRewardError(ctx context.Context, rowID, code string) {
	if _, err := s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET state = CASE WHEN state = 'retiring' THEN state ELSE 'error' END,
		error_code = $2, updated_at = now() WHERE id = $1`, rowID, code); err != nil {
		s.opts.Logger.WarnContext(ctx, "integrations: reward error", "err", err)
	}
}

func (s *Service) deleteRewardRow(ctx context.Context, rowID string) error {
	_, err := s.opts.Pool.Exec(ctx, `DELETE FROM twitch_rewards WHERE id = $1`, rowID)
	return err
}

// adopt copies a reward's title, cost and colour from Twitch into the row (a cost that is
// another row's is not adopted).
func (s *Service) adopt(ctx context.Context, r *reward, t twitch.Reward) error {
	title, cost, color := r.Title, r.Cost, r.Color
	if t.Title != "" && utf8.RuneCountInString(t.Title) <= maxTitle {
		title = t.Title
	}
	if t.Cost >= minCost && t.Cost <= maxCost {
		cost = t.Cost
	}
	if c := strings.ToUpper(t.BackgroundColor); colorPattern.MatchString(c) {
		color = c
	}
	if title == r.Title && cost == r.Cost && color == r.Color {
		return nil
	}
	_, err := s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET title = $2, cost = $3, color = $4, updated_at = now() WHERE id = $1`,
		r.ID, title, cost, color)
	if db.IsUniqueViolation(err, "twitch_rewards_connection_cost_key") {
		cost = r.Cost
		_, err = s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET title = $2, color = $3, updated_at = now() WHERE id = $1`,
			r.ID, title, color)
	}
	if err != nil {
		return err
	}
	r.Title, r.Cost, r.Color = title, cost, color
	return nil
}

// ---------------------------------------------------------------------------------------
// Twitch-side changes (m3-design §5.4)

// RewardUpdated implements Events: Twitch wins for title, cost and colour; the flags are
// adopted and, when they differ from the binding, re-applied.
func (s *Service) RewardUpdated(ctx context.Context, ev eventsub.RewardEvent) error {
	var rowID, connID, state string
	var cost int64
	err := s.opts.Pool.QueryRow(ctx, `SELECT r.id::text, r.connection_id::text, r.state, r.cost FROM twitch_rewards r
		JOIN integration_connections c ON c.id = r.connection_id
		WHERE r.twitch_reward_id = $1 AND c.provider_user_id = $2`, ev.ID, ev.BroadcasterUserID).Scan(&rowID, &connID, &state, &cost)
	if db.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	color := strings.ToUpper(ev.BackgroundColor)
	if !colorPattern.MatchString(color) {
		color = ""
	}
	title := ev.Title
	if title == "" || utf8.RuneCountInString(title) > maxTitle {
		title = ""
	}
	newCost := ev.Cost
	if newCost < minCost || newCost > maxCost {
		newCost = cost
	}
	if state == rewardPending {
		// A save is being applied: its values win over an event that may predate it (review
		// L18); only the flags as Twitch has them are recorded.
		title, newCost, color = "", cost, ""
	}
	_, err = s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET title = COALESCE(NULLIF($2, ''), title), cost = $3,
		color = COALESCE(NULLIF($4, ''), color), is_enabled = $5, is_paused = $6, synced_at = now(), updated_at = now()
		WHERE id = $1`, rowID, title, newCost, color, ev.IsEnabled, ev.IsPaused)
	if db.IsUniqueViolation(err, "twitch_rewards_connection_cost_key") {
		// The new cost is another row's: keep ours, adopt the rest.
		_, err = s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET title = COALESCE(NULLIF($2, ''), title),
			color = COALESCE(NULLIF($3, ''), color), is_enabled = $4, is_paused = $5, synced_at = now(), updated_at = now()
			WHERE id = $1`, rowID, title, color, ev.IsEnabled, ev.IsPaused)
	}
	if err != nil {
		return err
	}
	c, err := s.connByID(ctx, s.opts.Pool, connID)
	if err != nil {
		return nil
	}
	enabled, paused := desiredFlags(c, reward{State: state})
	if (ev.IsEnabled != enabled || ev.IsPaused != paused) && s.jobs != nil {
		if err := s.enqueueApply(ctx, nil, connID); err != nil {
			return err
		}
	}
	s.changed(ctx, connID)
	return nil
}

// RewardRemoved implements Events: a retiring reward is done; any other is missing ("deleted
// on Twitch — Save to recreate").
func (s *Service) RewardRemoved(ctx context.Context, ev eventsub.RewardEvent) error {
	var rowID, connID, state string
	err := s.opts.Pool.QueryRow(ctx, `SELECT r.id::text, r.connection_id::text, r.state FROM twitch_rewards r
		JOIN integration_connections c ON c.id = r.connection_id
		WHERE r.twitch_reward_id = $1 AND c.provider_user_id = $2`, ev.ID, ev.BroadcasterUserID).Scan(&rowID, &connID, &state)
	if db.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if state == rewardRetiring {
		err = s.deleteRewardRow(ctx, rowID)
	} else {
		_, err = s.opts.Pool.Exec(ctx, `UPDATE twitch_rewards SET twitch_reward_id = NULL, state = 'missing',
			error_code = 'deleted_on_twitch', is_enabled = NULL, is_paused = NULL, updated_at = now() WHERE id = $1`, rowID)
	}
	if err != nil {
		return err
	}
	s.changed(ctx, connID)
	return nil
}
