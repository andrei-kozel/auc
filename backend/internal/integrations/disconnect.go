package integrations

import (
	"context"
	"errors"
	"time"

	"auc/backend/internal/twitch"
)

// Disconnect removes the streamer's connection (m3-design §5.7). Without force, open
// redemptions (UNFULFILLED at Twitch) refuse it with *errUnsettled and their count. Then:
// our EventSub subscriptions are deleted, rewards without open redemptions deleted and the
// rest disabled, both tokens revoked (best effort), and the row deleted (inbox rows keep
// connection_id NULL). Subscriptions that could not be deleted are left to twitch.cleanup;
// rewards that could not be deleted are adopted by title on the next connect.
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
	// Twitch calls are best effort and bounded; the row goes either way.
	tctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	var leftSubs []string
	_, lockErr := s.withConnLock(tctx, c.ID, 5*time.Second, func() error {
		leftSubs = s.disconnectTwitch(tctx, c)
		return nil
	})
	if lockErr != nil {
		s.opts.Logger.WarnContext(ctx, "integrations: disconnect lock", "err", lockErr)
	}

	tag, err := s.opts.Pool.Exec(ctx, `DELETE FROM integration_connections WHERE id = $1`, c.ID)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		return 0, errNoConnection
	}
	s.tokens.forget(c.ID)
	s.forgetBroadcaster(c.BroadcasterID)
	if len(leftSubs) > 0 && s.jobs != nil {
		if err := s.enqueue(ctx, nil, CleanupArgs{SubscriptionIDs: leftSubs}); err != nil {
			s.opts.Logger.WarnContext(ctx, "integrations: enqueue cleanup", "err", err)
		}
	}
	s.opts.Logger.InfoContext(ctx, "twitch disconnected", "connection_id", c.ID, "forced", force)
	s.notify(streamerID, c.Version+1)
	return 0, nil
}

// disconnectTwitch does the Twitch side of a disconnect and returns the subscriptions it
// could not delete.
func (s *Service) disconnectTwitch(ctx context.Context, c conn) []string {
	var left []string
	rows, err := s.opts.Pool.Query(ctx, `SELECT id FROM twitch_subscriptions WHERE connection_id = $1`, c.ID)
	if err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			if err := s.client.DeleteSubscription(ctx, id); err != nil {
				left = append(left, id)
			}
		}
	}
	// Subscriptions Twitch has but we lost track of.
	if subs, err := s.client.ListSubscriptions(ctx, twitch.SubscriptionFilter{UserID: c.BroadcasterID}); err == nil {
		for _, sub := range subs {
			if sub.Transport.Callback == s.opts.EventSubCallbackURL {
				if err := s.client.DeleteSubscription(ctx, sub.ID); err != nil {
					left = append(left, sub.ID)
				}
			}
		}
	}
	if !c.hasTokens() {
		return left
	}
	u := s.client.ForConnection(c.ID)
	rewards, err := s.rewards(ctx, s.opts.Pool, c.ID)
	if err == nil {
		for _, r := range rewards {
			if r.TwitchID == "" {
				continue
			}
			open := 1
			if s.ingest != nil {
				if n, err := s.ingest.OpenCount(ctx, c.ID, r.TwitchID); err == nil {
					open = n
				}
			}
			if open == 0 {
				err = u.DeleteCustomReward(ctx, r.TwitchID)
			} else {
				_, err = u.UpdateCustomReward(ctx, r.TwitchID, twitch.RewardFields{IsEnabled: twitch.Ptr(false)})
			}
			if err != nil && !errors.Is(err, twitch.ErrNotFound) {
				s.opts.Logger.WarnContext(ctx, "integrations: disconnect reward", "err", err)
			}
		}
	}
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
	return left
}
