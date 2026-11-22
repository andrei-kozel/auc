package integrations

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/twitch"
)

// Disconnect removes the streamer's connection (m3-design §5.7). Without force, open
// redemptions (UNFULFILLED at Twitch) refuse it with *errUnsettled and their count. Under
// the connection lock: every reward is hidden, our EventSub subscriptions are deleted,
// rewards that neither our inbox nor Twitch shows with an UNFULFILLED redemption are deleted
// (the rest stay hidden: deleting them would fulfil those redemptions), both tokens are
// revoked (best effort), and the row is deleted (inbox rows keep connection_id NULL).
// Subscriptions that could not be deleted are left to twitch.cleanup; rewards left on
// Twitch are adopted by title on the next connect. A busy lock returns errBusy and keeps
// everything.
func (s *Service) Disconnect(ctx context.Context, streamerID string, force bool) (int, error) {
	c, err := s.connByStreamer(ctx, s.opts.Pool, streamerID)
	if err != nil {
		return 0, err
	}
	if !force && s.ingest != nil {
		n, err := s.ingest.OpenCount(ctx, c.ID, "")
		if err != nil {
			return 0, err
		}
		if n > 0 {
			return n, &errUnsettled{n: n}
		}
	}
	// The Twitch calls and the delete must finish together once started.
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
	defer cancel()
	var leftSubs []string
	var version int
	gone := false
	ok, err := s.withConnLock(ctx, c.ID, 5*time.Second, func() error {
		cur, err := s.connByID(work, s.opts.Pool, c.ID) // tokens may have been refreshed
		if errors.Is(err, errNoConnection) {
			gone = true
			return nil
		}
		if err != nil {
			return err
		}
		leftSubs = s.disconnectTwitch(work, cur)
		version = cur.Version
		_, err = s.opts.Pool.Exec(work, `DELETE FROM integration_connections WHERE id = $1`, c.ID)
		return err
	})
	switch {
	case err != nil:
		return 0, err
	case !ok:
		return 0, errBusy
	case gone:
		return 0, errNoConnection
	}
	s.tokens.forget(c.ID)
	s.forgetBroadcaster(c.BroadcasterID)
	if len(leftSubs) > 0 && s.jobs != nil {
		if err := s.enqueue(work, nil, CleanupArgs{SubscriptionIDs: leftSubs}); err != nil {
			s.opts.Logger.WarnContext(ctx, "integrations: enqueue cleanup", "err", err)
		}
	}
	s.opts.Logger.InfoContext(ctx, "twitch disconnected", "connection_id", c.ID, "forced", force)
	s.notify(streamerID, version+1)
	return 0, nil
}

// errBusy: the connection is being set up or synced; try again in a few seconds.
var errBusy = errors.New("integrations: connection busy")

// disconnectTwitch does the Twitch side of a disconnect (or of replacing a connection's
// channel) and returns the subscriptions it could not delete. Order matters: rewards are
// hidden before the subscriptions go, so no redemption can happen unseen in between.
func (s *Service) disconnectTwitch(ctx context.Context, c conn) []string {
	var u *twitch.User
	var rewards []reward
	if c.hasTokens() {
		u = s.client.ForConnection(c.ID)
		rows, err := s.rewards(ctx, s.opts.Pool, c.ID)
		if err != nil {
			s.opts.Logger.WarnContext(ctx, "integrations: disconnect rewards", "err", err)
		}
		for _, r := range rows {
			if r.TwitchID == "" {
				continue
			}
			rewards = append(rewards, r)
			if _, err := u.UpdateCustomReward(ctx, r.TwitchID, twitch.RewardFields{IsEnabled: twitch.Ptr(false)}); err != nil &&
				!errors.Is(err, twitch.ErrNotFound) {
				s.opts.Logger.WarnContext(ctx, "integrations: disconnect hide reward", "err", err)
			}
		}
	}

	var left []string
	seen := map[string]bool{}
	del := func(id string) {
		if seen[id] {
			return
		}
		seen[id] = true
		if err := s.client.DeleteSubscription(ctx, id); err != nil {
			left = append(left, id)
		}
	}
	if rows, err := s.opts.Pool.Query(ctx, `SELECT id FROM twitch_subscriptions WHERE connection_id = $1`, c.ID); err == nil {
		ids, _ := pgx.CollectRows(rows, pgx.RowTo[string])
		for _, id := range ids {
			del(id)
		}
	}
	// Subscriptions Twitch has but we lost track of.
	if subs, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{UserID: c.BroadcasterID}); err == nil {
		for _, sub := range subs {
			if s.ourCallback(sub.Transport.Callback) {
				del(sub.ID)
			}
		}
	}

	for _, r := range rewards {
		open := 1
		if s.ingest != nil {
			if n, err := s.ingest.OpenCount(ctx, c.ID, r.TwitchID); err == nil {
				open = n
			}
		}
		if open > 0 {
			continue // stays hidden; Twitch would fulfil its open redemptions on delete
		}
		settled, err := s.settledOnTwitch(ctx, c, u, r.TwitchID, false)
		if err != nil || !settled {
			continue
		}
		if err := u.DeleteCustomReward(ctx, r.TwitchID); err != nil && !errors.Is(err, twitch.ErrNotFound) {
			s.opts.Logger.WarnContext(ctx, "integrations: disconnect delete reward", "err", err)
		}
	}
	if c.hasTokens() {
		for _, kind := range []string{"refresh", "access"} {
			sealed := c.RefreshToken
			if kind == "access" {
				sealed = c.AccessToken
			}
			if tok, err := s.opts.Keyring.Open(sealed, tokenAAD(c.ID, kind)); err == nil {
				if err := s.client.Revoke(ctx, string(tok)); err != nil {
					s.opts.Logger.WarnContext(ctx, "integrations: revoke token", "err", err)
				}
			}
		}
	}
	return left
}
