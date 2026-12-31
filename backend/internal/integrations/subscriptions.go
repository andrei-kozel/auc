package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/platform/db"
	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/eventsub"
)

// stuckAfter: a connection reconnecting for longer is shown as error twitch_unavailable
// (still retried, m3-design §5.3).
const stuckAfter = 10 * time.Minute

// withConnLock runs fn while holding a session advisory lock for the connection, so the
// reward sync, setup and disconnect of one connection never run concurrently (across
// instances). It waits up to wait; ok is false when the lock stayed busy.
func (s *Service) withConnLock(ctx context.Context, connID string, wait time.Duration, fn func() error) (bool, error) {
	return s.withLock(ctx, "auc/twitch-connection:"+connID, wait, func(querier) error { return fn() })
}

// withLock runs fn holding the session advisory lock named key (on a pooled connection, no
// transaction), passing that connection for fn's own queries. Waiting respects ctx; the
// unlock does not.
func (s *Service) withLock(ctx context.Context, key string, wait time.Duration, fn func(q querier) error) (bool, error) {
	c, err := s.opts.Pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer c.Release()
	deadline := s.now().Add(wait)
	for {
		var got bool
		if err := c.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&got); err != nil {
			return false, err
		}
		if got {
			break
		}
		if !s.now().Before(deadline) {
			return false, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}
	defer func() {
		// If the unlock fails the connection is destroyed, which releases the lock too.
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := c.Exec(uctx, `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key); err != nil {
			_ = c.Conn().Close(uctx)
		}
	}()
	return true, fn(c)
}

// Setup is twitch.setup: subscriptions, rewards, binding, then the status (m3-design §5.2).
// Idempotent; "Check again" reruns it.
func (s *Service) Setup(ctx context.Context, connID string, backfill bool) error {
	return s.setup(ctx, connID, backfill, s.now())
}

// verifyWait bounds how long a setup waits for Twitch to verify new subscriptions.
const verifyWait = 2 * time.Minute

// setup runs twitch.setup; since is when the job was created (database clock). Failed
// subscriptions created before since are recreated; one created by this setup that fails
// (our callback did not answer the challenge), or verification still pending verifyWait after
// since or after the newest subscription was stored (whichever is later, see awaitEnabled),
// ends the job with error callback_unreachable instead of recreating forever.
func (s *Service) setup(ctx context.Context, connID string, backfill bool, since time.Time) error {
	if !s.Configured() {
		return errNotConfigured
	}
	var guard []byte
	var setupErr error
	ok, err := s.withConnLock(ctx, connID, 30*time.Second, func() error {
		guard, setupErr = s.setupLocked(ctx, connID, backfill, since)
		return nil
	})
	if err != nil {
		return err
	}
	if !ok {
		return errSnooze{after: 5 * time.Second}
	}
	return s.setupOutcome(ctx, connID, guard, setupErr)
}

// setupLocked runs under the connection lock and returns, with its error, the sealed refresh
// token of the grant it worked with (setupOutcome's guard for needs_reauth).
//
// Order (I1, review H4): the four subscriptions on the current callback must all be enabled
// before anything they replace is deleted and before the rewards are synced and the backfill
// runs. Until then the job snoozes and does nothing else; so every redemption is either
// delivered by a webhook or still UNFULFILLED at Twitch when the backfill lists it.
func (s *Service) setupLocked(ctx context.Context, connID string, backfill bool, since time.Time) ([]byte, error) {
	// Read under the lock: a reconnect (even to another channel) may have changed the row
	// while this job waited (review M9).
	c, err := s.connByID(ctx, s.opts.Pool, connID)
	if err != nil {
		return nil, err
	}
	if !c.hasTokens() {
		// needs_reauth: nothing to set up until the streamer reconnects.
		return nil, s.repairTokenless(ctx, connID)
	}
	if !hasScopes(c.Scopes) {
		return c.RefreshToken, errMissingAuthorization
	}
	// A revoked grant shows here first: validate answers 401 → refresh fails → needs_reauth.
	tok, v, err := s.checkGrant(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	if !hasScopes(v.Scopes) {
		return nil, s.missingScopes(ctx, c.ID, tok)
	}
	// The grant the rest works with (the check may have refreshed it).
	if c, err = s.connByID(ctx, s.opts.Pool, connID); err != nil {
		return nil, err
	}
	if !c.hasTokens() {
		return nil, nil
	}
	guard := c.RefreshToken
	superseded, err := s.ensureSubscriptions(ctx, c, since)
	if err != nil {
		return guard, err
	}
	if err := s.awaitEnabled(ctx, c, since); err != nil {
		return guard, err
	}
	// The new subscriptions deliver: the ones they replace (another key id, duplicates) go.
	for _, id := range superseded {
		if err := s.client.DeleteSubscription(ctx, id); err != nil {
			return guard, err
		}
	}
	if err := s.syncRewards(ctx, c.ID, syncFull, time.Time{}); err != nil {
		if !errors.Is(err, errRewardsRetry) {
			return guard, err
		}
		// Rows Twitch did not take now are retried by a job, not left to the next reconcile.
		if err := s.enqueue(ctx, nil, ApplyArgs{ConnectionID: c.ID, Seq: s.now().UnixNano(), Full: true}); err != nil {
			s.opts.Logger.WarnContext(ctx, "integrations: enqueue rewards apply", "err", err)
		}
	}
	if backfill {
		if err := s.relink(ctx, c); err != nil {
			return guard, err
		}
		if err := s.backfill(ctx, c); err != nil {
			return guard, err
		}
	}
	return guard, s.finishSetup(ctx, c.ID)
}

// checkGrant validates the connection's user token at Twitch and returns it with Twitch's
// answer. A token Twitch rejects is refreshed once; a dead refresh token marks the connection
// needs_reauth (the token store does that, guarded) and returns twitch.ErrNeedsReauth. A
// refreshed token that is still rejected returns ErrNeedsReauth without dropping the grant:
// only a refused refresh does that (m3-design §5.3).
func (s *Service) checkGrant(ctx context.Context, connID string) (string, twitch.Validation, error) {
	tok, _, err := s.tokens.AccessToken(ctx, connID)
	if err != nil {
		return "", twitch.Validation{}, err
	}
	v, err := s.client.Validate(ctx, tok)
	if errors.Is(err, twitch.ErrNeedsReauth) {
		if tok, err = s.tokens.ForceRefresh(ctx, connID, tok); err != nil {
			return "", twitch.Validation{}, err
		}
		v, err = s.client.Validate(ctx, tok)
	}
	return tok, v, err
}

// missingScopes marks the connection needs_reauth missing_scopes, but only while it still
// holds the grant whose token tok was validated without the scopes.
func (s *Service) missingScopes(ctx context.Context, connID, tok string) error {
	c, err := s.connByID(ctx, s.opts.Pool, connID)
	if errors.Is(err, errNoConnection) {
		return nil
	}
	if err != nil {
		return err
	}
	if !c.hasTokens() {
		return nil
	}
	cur, err := s.opts.Keyring.Open(c.AccessToken, tokenAAD(connID, "access"))
	if err != nil || string(cur) != tok {
		return nil // another grant (or a refresh) since: its own check decides
	}
	return s.needsReauthIf(ctx, connID, codeMissingScopes, c.RefreshToken)
}

// setupOutcome turns a setup error into the connection status and the job result. guard is
// the sealed refresh token of the grant the setup worked with: a needs_reauth it causes never
// touches a grant a reconnect stored meanwhile (review H2).
func (s *Service) setupOutcome(ctx context.Context, connID string, guard []byte, err error) error {
	var sn errSnooze
	var rej *twitch.Rejected
	switch {
	case err == nil, errors.Is(err, errNoConnection):
		return nil
	case errors.Is(err, twitch.ErrNeedsReauth):
		// The token store has marked the connection if its grant is dead (guarded); a token
		// rejected right after a good refresh drops nothing and is retried by reconcile.
		return nil
	case errors.Is(err, errMissingAuthorization):
		return s.needsReauthIf(ctx, connID, codeMissingScopes, guard)
	case errors.Is(err, errCallbackUnreachable):
		s.opts.Logger.WarnContext(ctx, "twitch webhook verification failed", "connection_id", connID)
		return s.setStatus(ctx, connID, StatusError, codeCallbackUnreachable)
	case errors.As(err, &sn):
		s.markStuck(ctx, connID)
		return err
	case errors.As(err, &rej):
		s.opts.Logger.WarnContext(ctx, "twitch setup rejected", "connection_id", connID, "status", rej.Status, "message", rej.Message)
		if serr := s.setStatus(ctx, connID, StatusError, codeSubscriptionFailed); serr != nil {
			return serr
		}
		return nil
	case errors.Is(err, twitch.ErrUnavailable):
		// Twitch failing transiently: reconnecting (error after 10 min), retried.
		s.markUnavailable(ctx, connID)
		return err
	default:
		s.markStuck(ctx, connID)
		return err
	}
}

// markUnavailable shows that Twitch cannot be reached for a connection (QA-2): an active or
// paused connection becomes reconnecting (and a setup is queued to bring it back), one
// reconnecting for over 10 min becomes error twitch_unavailable.
func (s *Service) markUnavailable(ctx context.Context, connID string) {
	c, err := s.connByID(ctx, s.opts.Pool, connID)
	if err != nil || !c.hasTokens() {
		return
	}
	switch c.Status {
	case StatusActive, StatusPaused:
		if err := s.setStatus(ctx, connID, StatusReconnecting, ""); err != nil {
			s.opts.Logger.WarnContext(ctx, "integrations: mark reconnecting", "err", err)
			return
		}
		if s.jobs != nil {
			if err := s.enqueueSetup(ctx, nil, connID, true); err != nil {
				s.opts.Logger.WarnContext(ctx, "integrations: enqueue setup", "err", err)
			}
		}
	default:
		s.markStuck(ctx, connID)
	}
}

// markStuck shows a connection that has been reconnecting for too long as an error (still
// retried).
func (s *Service) markStuck(ctx context.Context, connID string) {
	c, err := s.connByID(ctx, s.opts.Pool, connID)
	if err == nil && c.Status == StatusReconnecting && s.now().Sub(c.StatusSince) > stuckAfter {
		_ = s.setStatus(ctx, connID, StatusError, codeTwitchUnavailable)
	}
}

func hasScopes(scopes []string) bool {
	return slices.Contains(scopes, twitch.ScopeReadRedemptions) && slices.Contains(scopes, twitch.ScopeManageRedemptions)
}

var (
	errMissingAuthorization = errors.New("integrations: subscription missing authorization")
	errCallbackUnreachable  = errors.New("integrations: webhook verification failed")
)

// ensureSubscriptions makes the four per-connection subscriptions exist on the current
// callback (m3-design §5.3): adopt the ones Twitch has (enabled preferred over pending),
// create the missing ones, and delete ours that deliver nothing (failed, revoked, pending on
// another key id). Ours that are enabled but replaced (another key id, a duplicate) are
// returned, not deleted: they go only once the new ones are enabled, so a secret rotation
// never leaves a gap (duplicate deliveries meanwhile dedupe in the inbox). Subscriptions with
// another deployment's callback are left alone.
//
// A failed subscription on the current callback that this setup created (its row in
// twitch_subscriptions is not older than since; both times are the database's, review M14)
// ends the setup with errCallbackUnreachable instead of being recreated in a loop.
func (s *Service) ensureSubscriptions(ctx context.Context, c conn, since time.Time) (superseded []string, err error) {
	existing, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{UserID: c.BroadcasterID})
	if err != nil {
		return nil, err
	}
	known := map[string]time.Time{}
	rows, err := s.opts.Pool.Query(ctx, `SELECT id, created_at FROM twitch_subscriptions WHERE connection_id = $1`, c.ID)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			rows.Close()
			return nil, err
		}
		known[id] = at
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	keep := map[string]eventsub.Subscription{}
	var remove []string
	drop := func(sub eventsub.Subscription) {
		if sub.Status == eventsub.StatusEnabled {
			superseded = append(superseded, sub.ID)
		} else {
			remove = append(remove, sub.ID)
		}
	}
	for _, sub := range existing {
		if sub.Condition.BroadcasterUserID != c.BroadcasterID || !slices.Contains(eventsub.ConnectionTypes, sub.Type) ||
			!s.ourCallback(sub.Transport.Callback) {
			continue
		}
		current := sub.Transport.Callback == s.callback
		if current && sub.Status == eventsub.StatusVerificationFailed {
			if at, ok := known[sub.ID]; ok && !at.Before(since) {
				return nil, errCallbackUnreachable // created by this setup and failed: do not loop
			}
		}
		if current && (sub.Status == eventsub.StatusEnabled || sub.Status == eventsub.StatusVerificationPending) {
			k, dup := keep[sub.Type]
			if !dup || k.Status != eventsub.StatusEnabled && sub.Status == eventsub.StatusEnabled {
				if dup {
					drop(k)
				}
				keep[sub.Type] = sub
				continue
			}
		}
		drop(sub)
	}
	for _, typ := range eventsub.ConnectionTypes {
		if _, ok := keep[typ]; ok {
			continue
		}
		sub, err := s.client.CreateSubscription(ctx, typ, eventsub.Version1,
			eventsub.Condition{BroadcasterUserID: c.BroadcasterID}, s.callback, s.signingSecret())
		switch {
		case errors.Is(err, twitch.ErrConflict) && sub.ID != "":
			if sub.Status == "" {
				sub.Status = eventsub.StatusVerificationPending
			}
		case errors.Is(err, twitch.ErrConflict):
			// Exists, but we could not find it (it changed meanwhile): list again shortly.
			return nil, errSnooze{after: 2 * time.Second}
		case errors.Is(err, twitch.ErrNotManageable), errors.Is(err, twitch.ErrNotAffiliate):
			return nil, errMissingAuthorization // 403: the user has not granted the scopes
		case err != nil:
			return nil, err
		}
		keep[typ] = sub
	}
	for _, id := range remove {
		if err := s.client.DeleteSubscription(ctx, id); err != nil {
			return nil, err
		}
	}
	// Store exactly the kept ones (a row keeps its created_at: when we first stored it).
	ids := make([]string, 0, len(keep))
	for _, sub := range keep {
		ids = append(ids, sub.ID)
		if _, err := s.opts.Pool.Exec(ctx, `INSERT INTO twitch_subscriptions (id, connection_id, type, status)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (id) DO UPDATE SET connection_id = EXCLUDED.connection_id, status = EXCLUDED.status, updated_at = now()`,
			sub.ID, c.ID, sub.Type, sub.Status); err != nil {
			return nil, err
		}
	}
	if _, err := s.opts.Pool.Exec(ctx, `DELETE FROM twitch_subscriptions WHERE connection_id = $1 AND NOT (id = ANY($2))`, c.ID, ids); err != nil {
		return nil, err
	}
	return superseded, nil
}

func (s *Service) signingSecret() string {
	if len(s.opts.EventSubSecrets) == 0 {
		return ""
	}
	return s.opts.EventSubSecrets[0]
}

// awaitEnabled returns nil once each of the four types has an enabled subscription on the
// current callback; while any is pending it snoozes; a failed verification, or pending for
// longer than verifyWait, is callback_unreachable.
//
// The wait runs from the later of since (the job's creation) and the newest of the
// connection's stored subscriptions, both on the database's clock: a job that was retried
// through a long Twitch outage keeps its creation time, and the subscriptions it creates
// once Twitch answers again still get the whole wait (review follow-up 10).
func (s *Service) awaitEnabled(ctx context.Context, c conn, since time.Time) error {
	subs, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{UserID: c.BroadcasterID})
	if err != nil {
		return err
	}
	var dbNow time.Time
	var newest *time.Time
	if err := s.opts.Pool.QueryRow(ctx, `SELECT now(), max(created_at) FROM twitch_subscriptions WHERE connection_id = $1`,
		c.ID).Scan(&dbNow, &newest); err != nil {
		return err
	}
	start := since
	if newest != nil && newest.After(start) {
		start = *newest
	}
	enabled, failed := map[string]bool{}, false
	for _, sub := range subs {
		if sub.Condition.BroadcasterUserID != c.BroadcasterID || !slices.Contains(eventsub.ConnectionTypes, sub.Type) ||
			sub.Transport.Callback != s.callback {
			continue
		}
		switch sub.Status {
		case eventsub.StatusEnabled:
			enabled[sub.Type] = true
		case eventsub.StatusVerificationFailed:
			failed = true
		}
		if _, err := s.opts.Pool.Exec(ctx, `UPDATE twitch_subscriptions SET status = $2, updated_at = now() WHERE id = $1`,
			sub.ID, sub.Status); err != nil {
			return err
		}
	}
	switch {
	case failed, len(enabled) < len(eventsub.ConnectionTypes) && dbNow.Sub(start) > verifyWait:
		return errCallbackUnreachable
	case len(enabled) < len(eventsub.ConnectionTypes):
		return errSnooze{after: 2 * time.Second}
	}
	return nil
}

// finishSetup sets active or paused (by listening) on a connection that still has tokens.
func (s *Service) finishSetup(ctx context.Context, connID string) error {
	cur, err := s.connByID(ctx, s.opts.Pool, connID)
	if err != nil {
		return err
	}
	if !cur.hasTokens() {
		return nil
	}
	status := StatusActive
	if !cur.Listening {
		status = StatusPaused
	}
	return s.setStatus(ctx, connID, status, "")
}

// relink gives open redemptions of an earlier, disconnected connection to this one, so they
// can be refunded or accepted again. Only those of rewards we manage on this channel: the
// streamer may have connected another one. Rewards kept on Twitch under an old title count too.
func (s *Service) relink(ctx context.Context, c conn) error {
	var open bool
	if err := s.opts.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM inbox
		WHERE streamer_id = $1 AND source = 'twitch' AND connection_id IS NULL AND redemption_status = 'unfulfilled')`, c.StreamerID).Scan(&open); err != nil || !open {
		return err
	}
	rewards, err := s.client.ForConnection(c.ID).GetCustomRewards(ctx, true)
	if err != nil {
		if errors.Is(err, twitch.ErrNotAffiliate) {
			return nil
		}
		return err
	}
	ids := make([]string, len(rewards))
	for i, r := range rewards {
		ids[i] = r.ID
	}
	tag, err := s.opts.Pool.Exec(ctx, `UPDATE inbox SET connection_id = $2, status_error = NULL
		WHERE streamer_id = $1 AND source = 'twitch' AND connection_id IS NULL
		  AND redemption_status = 'unfulfilled' AND reward_id = ANY($3)`, c.StreamerID, c.ID, ids)
	if err != nil {
		return err
	}
	if n := tag.RowsAffected(); n > 0 {
		s.opts.Logger.InfoContext(ctx, "twitch redemptions of an earlier connection taken over", "connection_id", c.ID, "count", n)
	}
	return nil
}

// backfill inserts the UNFULFILLED redemptions of our rewards (all pages) through ingest,
// which is idempotent (m3-design §5.3).
func (s *Service) backfill(ctx context.Context, c conn) error {
	if s.ingest == nil {
		return errors.New("integrations: no ingest service")
	}
	rows, err := s.rewards(ctx, s.opts.Pool, c.ID)
	if err != nil {
		return err
	}
	u := s.client.ForConnection(c.ID)
	n := 0
	for _, r := range rows {
		if r.TwitchID == "" {
			continue
		}
		after := ""
		for range 1000 {
			page, cursor, err := u.ListRedemptions(ctx, r.TwitchID, twitch.StatusUnfulfilled, after)
			if errors.Is(err, twitch.ErrNotFound) || errors.Is(err, twitch.ErrNotManageable) || errors.Is(err, twitch.ErrNotAffiliate) {
				break
			}
			if err != nil {
				return err
			}
			for _, red := range page {
				raw, _ := json.Marshal(red)
				inserted, err := s.ingest.Insert(ctx, c.public(), red.Event(), raw)
				if err != nil {
					return err
				}
				if inserted {
					n++
				}
			}
			if cursor == "" || len(page) == 0 {
				break
			}
			after = cursor
		}
	}
	if n > 0 {
		s.opts.Logger.InfoContext(ctx, "twitch backfill", "connection_id", c.ID, "inserted", n)
	}
	return nil
}

// AppSetup ensures the app-wide user.authorization.revoke subscription on the current
// callback (and secret).
func (s *Service) AppSetup(ctx context.Context) error {
	return s.appSetup(ctx, s.now())
}

// appSetup is twitch.app_setup; since is when the job was created (database clock). Ours on
// another key id are deleted only once the one on the current callback is enabled (waiting up
// to verifyWait, then left to the next run: reconcile schedules one while they remain).
func (s *Service) appSetup(ctx context.Context, since time.Time) error {
	if !s.Configured() || s.opts.EventSubCallbackURL == "" {
		return errNotConfigured
	}
	subs, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{Type: eventsub.TypeAuthorizationRevoke})
	if err != nil {
		return err
	}
	var keep *eventsub.Subscription
	var remove, superseded []string
	drop := func(sub eventsub.Subscription) {
		if sub.Status == eventsub.StatusEnabled {
			superseded = append(superseded, sub.ID)
		} else {
			remove = append(remove, sub.ID)
		}
	}
	for _, sub := range subs {
		if sub.Condition.ClientID != s.opts.ClientID || !s.ourCallback(sub.Transport.Callback) {
			continue
		}
		usable := sub.Transport.Callback == s.callback &&
			(sub.Status == eventsub.StatusEnabled || sub.Status == eventsub.StatusVerificationPending)
		if usable && (keep == nil || keep.Status != eventsub.StatusEnabled && sub.Status == eventsub.StatusEnabled) {
			if keep != nil {
				drop(*keep)
			}
			keep = &sub
			continue
		}
		drop(sub)
	}
	if keep == nil {
		sub, err := s.client.CreateSubscription(ctx, eventsub.TypeAuthorizationRevoke, eventsub.Version1,
			eventsub.Condition{ClientID: s.opts.ClientID}, s.callback, s.signingSecret())
		if err != nil && !errors.Is(err, twitch.ErrConflict) {
			return err
		}
		keep = &sub
	}
	for _, id := range remove {
		if err := s.client.DeleteSubscription(ctx, id); err != nil {
			return err
		}
	}
	if len(superseded) == 0 {
		return nil
	}
	if keep.Status != eventsub.StatusEnabled {
		// since is on the database's clock (the job's creation): compare with that clock.
		var dbNow time.Time
		if err := s.opts.Pool.QueryRow(ctx, `SELECT now()`).Scan(&dbNow); err != nil {
			return err
		}
		if dbNow.Sub(since) < verifyWait {
			return errSnooze{after: 2 * time.Second}
		}
		s.opts.Logger.WarnContext(ctx, "twitch app subscription not verified; the older one is kept")
		return nil
	}
	for _, id := range superseded {
		if err := s.client.DeleteSubscription(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

// resubscribeStale finds our enabled subscriptions whose callback is not the current one
// (signed with an older secret, or created before the key id was added) and schedules their
// replacement: twitch.setup (with backfill) per connection, twitch.app_setup for the
// app-wide one. It sets auc_twitch_stale_subscriptions; a rotation is complete when it is 0.
func (s *Service) resubscribeStale(ctx context.Context) error {
	subs, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{Status: eventsub.StatusEnabled})
	if err != nil {
		return err
	}
	return s.resubscribeStaleIn(ctx, subs)
}

// resubscribeStaleIn is resubscribeStale over subs, Twitch's enabled subscriptions.
func (s *Service) resubscribeStaleIn(ctx context.Context, subs []eventsub.Subscription) error {
	stale := 0
	conns := map[string]bool{}
	app := false
	for _, sub := range subs {
		if !s.ourCallback(sub.Transport.Callback) || sub.Transport.Callback == s.callback {
			continue
		}
		stale++
		if sub.Type == eventsub.TypeAuthorizationRevoke {
			app = true
			continue
		}
		if b := sub.Condition.BroadcasterUserID; b != "" && !conns[b] {
			conns[b] = true
			c, err := s.connByBroadcaster(ctx, s.opts.Pool, b)
			if errors.Is(err, errNoConnection) {
				continue // left over from a disconnect: twitch.cleanup's business
			}
			if err != nil {
				return err
			}
			if c.hasTokens() {
				if err := s.enqueueSetup(ctx, nil, c.ID, true); err != nil {
					return err
				}
			}
		}
	}
	s.staleSubs.Set(float64(stale))
	if stale > 0 {
		s.opts.Logger.InfoContext(ctx, "twitch subscriptions on an older secret; resubscribing", "count", stale)
	}
	if app {
		return s.enqueue(ctx, nil, AppSetupArgs{})
	}
	return nil
}

// ---------------------------------------------------------------------------------------
// Events

// Verified implements Events.
func (s *Service) Verified(ctx context.Context, subscriptionID string) error {
	var connID string
	err := s.opts.Pool.QueryRow(ctx, `UPDATE twitch_subscriptions SET status = 'enabled', updated_at = now()
		WHERE id = $1 RETURNING connection_id::text`, subscriptionID).Scan(&connID)
	if err != nil && !isNoRows(err) {
		return err
	}
	return nil
}

// Revoked implements Events (m3-design §5.3). Only a subscription known in
// twitch_subscriptions on one of our callbacks counts (review H3): a late revocation of one a
// reconnect or a rotation has replaced must not touch the connection.
func (s *Service) Revoked(ctx context.Context, sub eventsub.Subscription) error {
	if sub.Transport.Callback != "" && !s.ourCallback(sub.Transport.Callback) {
		return nil // another deployment's (same client id)
	}
	if sub.Type == eventsub.TypeAuthorizationRevoke {
		if s.jobs == nil {
			return nil
		}
		return s.enqueue(ctx, nil, AppSetupArgs{}) // our app-wide subscription: make it again
	}
	var connID string
	err := s.opts.Pool.QueryRow(ctx, `DELETE FROM twitch_subscriptions WHERE id = $1 RETURNING connection_id::text`, sub.ID).Scan(&connID)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	switch sub.Status {
	case eventsub.StatusAuthorizationRevoked, eventsub.StatusUserRemoved:
		return s.recheckGrant(ctx, connID, sub.Status)
	case eventsub.StatusVerificationFailed:
		return s.setStatus(ctx, connID, StatusError, codeCallbackUnreachable)
	default: // notification_failures_exceeded, version_removed, …
		return s.resubscribe(ctx, connID, sub.Status)
	}
}

// recheckGrant answers a revoked authorization (a revocation message or
// user.authorization.revoke): the connection shows reconnecting and a setup (with backfill)
// runs now. The setup validates the stored grant first, so a dead grant becomes needs_reauth
// token_revoked within seconds, while a message that arrives after the streamer reconnected
// (it concerns the old grant) leaves the new grant alone and restores the subscriptions
// (review H3; reconcile treats a listed revocation the same way). Nothing slow runs in the
// webhook.
func (s *Service) recheckGrant(ctx context.Context, connID, reason string) error {
	return s.resubscribe(ctx, connID, reason)
}

// AuthorizationRevoked implements Events.
func (s *Service) AuthorizationRevoked(ctx context.Context, ev eventsub.RevokeEvent) error {
	if ev.ClientID != s.opts.ClientID || ev.UserID == "" {
		return nil
	}
	c, err := s.connByBroadcaster(ctx, s.opts.Pool, ev.UserID)
	if errors.Is(err, errNoConnection) {
		return nil
	}
	if err != nil {
		return err
	}
	if !c.hasTokens() {
		return nil
	}
	return s.recheckGrant(ctx, c.ID, eventsub.TypeAuthorizationRevoke)
}

// ---------------------------------------------------------------------------------------
// Periodic jobs

// ValidateAll is twitch.validate: the app token, then every connection with tokens
// (m3-design §5.3: tokens must be validated hourly). 401 → refresh → needs_reauth on
// failure. A token with less than a quarter of an hour left is refreshed now (proactive).
func (s *Service) ValidateAll(ctx context.Context) error {
	if !s.Configured() {
		return nil
	}
	if err := s.client.ValidateApp(ctx); err != nil {
		s.opts.Logger.WarnContext(ctx, "twitch app token validation failed", "err", err)
	}
	rows, err := s.opts.Pool.Query(ctx, `SELECT id::text FROM integration_connections
		WHERE provider = 'twitch' AND access_token IS NOT NULL ORDER BY validated_at NULLS FIRST`)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	// Spread a little (validate has no documented bucket), within the job timeout.
	gap := time.Duration(0)
	if len(ids) > 1 {
		gap = min(100*time.Millisecond, 4*time.Minute/time.Duration(len(ids)))
	}
	for i, id := range ids {
		if i > 0 && gap > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(gap):
			}
		}
		if err := s.validateOne(ctx, id); err != nil && ctx.Err() == nil {
			s.opts.Logger.WarnContext(ctx, "twitch token validation", "connection_id", id, "err", err)
		}
	}
	return nil
}

const proactiveRefresh = 75 * time.Minute

func (s *Service) validateOne(ctx context.Context, connID string) error {
	tok, v, err := s.checkGrant(ctx, connID)
	if errors.Is(err, twitch.ErrNeedsReauth) {
		return nil // a dead grant is marked by the token store
	}
	if err != nil {
		return err
	}
	if !hasScopes(v.Scopes) {
		return s.missingScopes(ctx, connID, tok)
	}
	if _, err := s.opts.Pool.Exec(ctx, `UPDATE integration_connections SET validated_at = now() WHERE id = $1`, connID); err != nil {
		return err
	}
	if time.Duration(v.ExpiresIn)*time.Second < proactiveRefresh {
		_, err = s.tokens.ForceRefresh(ctx, connID, tok)
		if errors.Is(err, twitch.ErrNeedsReauth) {
			return nil
		}
	}
	return err
}

// Reconcile is twitch.reconcile (m3-design §5.3): act on subscriptions Twitch reports as
// not enabled, retry reconnecting/error connections, adopt reward changes and finish
// retiring rewards, refresh the status gauge.
func (s *Service) Reconcile(ctx context.Context) error {
	if !s.Configured() {
		return nil
	}
	if err := s.refreshGauge(ctx); err != nil {
		s.opts.Logger.WarnContext(ctx, "integrations gauge", "err", err)
	}
	// open is written by SetOpen from the engine; a crash between an end and that write
	// would leave the rewards redeemable with no live auction. Close it here — but only rows
	// unchanged since they were found: a concurrent auction start plus SetOpen(true) bumps
	// updated_at, so it is never overwritten (an UPDATE's re-check would use the old snapshot
	// for the auctions subquery).
	cand, err := s.opts.Pool.Query(ctx, `SELECT c.id::text, c.updated_at FROM integration_connections c
		WHERE c.provider = 'twitch' AND c.open
		  AND NOT EXISTS (SELECT 1 FROM auctions a WHERE a.streamer_id = c.streamer_id AND a.status = 'live')`)
	if err != nil {
		return err
	}
	type candidate struct {
		id string
		at time.Time
	}
	cands, err := pgx.CollectRows(cand, func(r pgx.CollectableRow) (candidate, error) {
		var c candidate
		return c, r.Scan(&c.id, &c.at)
	})
	if err != nil {
		return err
	}
	for _, c := range cands {
		err := db.InTx(ctx, s.opts.Pool, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE integration_connections c SET open = false, updated_at = now()
				WHERE c.id = $1 AND c.open AND c.updated_at = $2
				  AND NOT EXISTS (SELECT 1 FROM auctions a WHERE a.streamer_id = c.streamer_id AND a.status = 'live')`, c.id, c.at)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return s.enqueueApply(ctx, tx, c.id)
		})
		if err != nil {
			return err
		}
	}
	// Connections that lost their tokens but show another status: needs_reauth (review H3).
	if err := s.repairTokenless(ctx, ""); err != nil {
		return err
	}
	// Per connection first (database only): it must run while Twitch is down too, so that
	// failing syncs show in the status (QA-2). Read before Twitch's subscriptions are listed:
	// a connection active by then has its subscriptions enabled.
	rows, err := s.opts.Pool.Query(ctx, `SELECT id::text, status, COALESCE(error_code, ''), status_since, provider_user_id
		FROM integration_connections WHERE provider = 'twitch' AND access_token IS NOT NULL`)
	if err != nil {
		return err
	}
	type item struct {
		id, status, code, broadcaster string
		since                         time.Time
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.id, &it.status, &it.code, &it.since, &it.broadcaster); err != nil {
			rows.Close()
			return err
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	listening := map[string]string{} // active or paused connection id → broadcaster id
	for _, it := range items {
		var err error
		switch it.status {
		case StatusError:
			// An unreachable callback is a configuration problem: retried hourly (and by
			// "Check again"), not every pass; the status stays error until a setup succeeds.
			if it.code == codeCallbackUnreachable {
				if s.now().Sub(it.since) < time.Hour {
					continue
				}
				// A failed retry leaves status and code as they are, so status_since is moved
				// here: for this code it is the last retry (review M13).
				if _, err := s.opts.Pool.Exec(ctx, `UPDATE integration_connections SET status_since = now()
					WHERE id = $1 AND status = 'error' AND error_code = 'callback_unreachable'`, it.id); err != nil {
					return err
				}
			}
			err = s.enqueueSetupNow(ctx, nil, it.id, true)
		case StatusReconnecting:
			s.markStuck(ctx, it.id)
			// Run now, not after the growing retry backoff of an outage (≤ one pass).
			err = s.enqueueSetupNow(ctx, nil, it.id, true)
		default:
			// A full reward sync adopts edits we missed and deletes retiring rewards whose
			// redemptions are settled.
			err = s.enqueueApplyFull(ctx, it.id)
			if it.status == StatusActive || it.status == StatusPaused {
				listening[it.id] = it.broadcaster
			}
		}
		if err != nil {
			return err
		}
	}
	for _, status := range []string{eventsub.StatusVerificationFailed, eventsub.StatusNotificationFailures,
		eventsub.StatusAuthorizationRevoked, eventsub.StatusUserRemoved, eventsub.StatusVersionRemoved} {
		subs, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{Status: status})
		if err != nil {
			return s.jobResult(ctx, err)
		}
		for _, sub := range subs {
			if err := s.reconcileSubscription(ctx, sub); err != nil {
				return err
			}
			if !s.ourCallback(sub.Transport.Callback) {
				continue
			}
			if err := s.client.DeleteSubscription(ctx, sub.ID); err != nil {
				return s.jobResult(ctx, err)
			}
		}
	}
	enabled, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{Status: eventsub.StatusEnabled})
	if err != nil {
		return s.jobResult(ctx, err)
	}
	if err := s.resubscribeStaleIn(ctx, enabled); err != nil {
		return s.jobResult(ctx, err)
	}
	return s.resubscribeMissing(ctx, listening, enabled)
}

// resubscribeMissing finds active or paused connections (id → broadcaster) that lack an
// enabled subscription of ours for one of the four types — gone at Twitch without a
// revocation reaching us, so no redemption would arrive while the card says "Listening" —
// and resubscribes them (review M13); likewise the app-wide revoke subscription.
func (s *Service) resubscribeMissing(ctx context.Context, conns map[string]string, enabled []eventsub.Subscription) error {
	have := map[string]map[string]bool{} // broadcaster → types
	app := false
	for _, sub := range enabled {
		if !s.ourCallback(sub.Transport.Callback) {
			continue
		}
		if sub.Type == eventsub.TypeAuthorizationRevoke {
			app = app || sub.Condition.ClientID == s.opts.ClientID
			continue
		}
		b := sub.Condition.BroadcasterUserID
		if have[b] == nil {
			have[b] = map[string]bool{}
		}
		have[b][sub.Type] = true
	}
	for id, b := range conns {
		for _, typ := range eventsub.ConnectionTypes {
			if !have[b][typ] {
				if err := s.resubscribe(ctx, id, "subscription missing"); err != nil {
					return err
				}
				break
			}
		}
	}
	if !app && s.opts.EventSubCallbackURL != "" && s.jobs != nil {
		return s.enqueue(ctx, nil, AppSetupArgs{})
	}
	return nil
}

// reconcileSubscription acts on a subscription Twitch lists as not enabled. Only our own
// (known in twitch_subscriptions) count: a stale entry Twitch still lists after the streamer
// reconnected must not touch the new grant (review L2). A revoked authorization is not
// taken on Twitch's word here: the current token is validated instead.
func (s *Service) reconcileSubscription(ctx context.Context, sub eventsub.Subscription) error {
	if sub.Type == eventsub.TypeAuthorizationRevoke {
		if s.ourCallback(sub.Transport.Callback) && s.jobs != nil {
			return s.enqueue(ctx, nil, AppSetupArgs{})
		}
		return nil
	}
	var connID string
	err := s.opts.Pool.QueryRow(ctx, `SELECT connection_id::text FROM twitch_subscriptions WHERE id = $1`, sub.ID).Scan(&connID)
	if isNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if _, err := s.opts.Pool.Exec(ctx, `DELETE FROM twitch_subscriptions WHERE id = $1`, sub.ID); err != nil {
		return err
	}
	switch sub.Status {
	case eventsub.StatusVerificationFailed:
		return s.setStatus(ctx, connID, StatusError, codeCallbackUnreachable)
	case eventsub.StatusAuthorizationRevoked, eventsub.StatusUserRemoved:
		if err := s.validateOne(ctx, connID); err != nil {
			s.opts.Logger.WarnContext(ctx, "twitch reconcile: validate", "connection_id", connID, "err", err)
		}
		// The subscription is gone either way: a live grant gets it back.
		if c, err := s.connByID(ctx, s.opts.Pool, connID); err == nil && c.hasTokens() {
			return s.resubscribe(ctx, connID, sub.Status)
		}
		return nil
	default:
		return s.resubscribe(ctx, connID, sub.Status)
	}
}

// resubscribe shows reconnecting and runs a setup with backfill now.
func (s *Service) resubscribe(ctx context.Context, connID, reason string) error {
	s.opts.Logger.InfoContext(ctx, "twitch subscription gone; resubscribing", "connection_id", connID, "reason", reason)
	if err := s.setStatus(ctx, connID, StatusReconnecting, ""); err != nil {
		return err
	}
	return s.enqueueSetupNow(ctx, nil, connID, true)
}

func (s *Service) refreshGauge(ctx context.Context) error {
	rows, err := s.opts.Pool.Query(ctx, `SELECT provider, status, count(*) FROM integration_connections GROUP BY 1, 2`)
	if err != nil {
		return err
	}
	defer rows.Close()
	s.gauge.Reset()
	for _, st := range []string{StatusActive, StatusPaused, StatusReconnecting, StatusError, StatusNeedsReauth} {
		s.gauge.WithLabelValues(ProviderTwitch, st).Set(0)
	}
	for rows.Next() {
		var p, st string
		var n int64
		if err := rows.Scan(&p, &st, &n); err != nil {
			return err
		}
		s.gauge.WithLabelValues(p, st).Set(float64(n))
	}
	return rows.Err()
}

func (s *Service) cleanup(ctx context.Context, subIDs []string) error {
	for _, id := range subIDs {
		if err := s.client.DeleteSubscription(ctx, id); err != nil {
			return fmt.Errorf("delete subscription: %w", err)
		}
	}
	return nil
}

func isNoRows(err error) bool { return db.IsNoRows(err) }
