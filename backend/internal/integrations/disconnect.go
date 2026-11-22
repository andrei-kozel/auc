package integrations

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/platform/db"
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
			return n, s.unsettledSplit(ctx, c.ID, n)
		}
	}
	var version int
	gone := false
	ok, err := s.withConnLock(ctx, c.ID, 5*time.Second, func() error {
		cur, err := s.connByID(ctx, s.opts.Pool, c.ID) // tokens may have been refreshed
		if errors.Is(err, errNoConnection) {
			gone = true
			return nil
		}
		if err != nil {
			return err
		}
		// Once started, the Twitch side and the delete finish even if the client gives up;
		// Twitch gets a bounded part, so a slow or failing Twitch never keeps the row
		// (review M12).
		tw, cancel := context.WithTimeout(context.WithoutCancel(ctx), disconnectBudget)
		left := s.disconnectTwitch(tw, cur)
		cancel()
		version = cur.Version
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer dcancel()
		// The row and the cleanup of what Twitch kept go together.
		return db.InTx(dctx, s.opts.Pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(dctx, `DELETE FROM integration_connections WHERE id = $1`, c.ID); err != nil {
				return err
			}
			return s.enqueueCleanup(dctx, tx, left)
		})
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
	s.opts.Logger.InfoContext(ctx, "twitch disconnected", "connection_id", c.ID, "forced", force)
	s.notify(streamerID, version+1)
	return 0, nil
}

// unsettledSplit splits the n open redemptions that refuse a disconnect (review M22): those
// delivered to an ended auction with nothing requested (what the redemptions page settles),
// those in the live auction, and the rest, in progress. The rest is n minus the first two, so
// the three always add up to n. If the split cannot be read, all n count as in progress.
func (s *Service) unsettledSplit(ctx context.Context, connID string, n int) *errUnsettled {
	out := &errUnsettled{n: n}
	err := s.opts.Pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE a.status = 'ended'), count(*) FILTER (WHERE a.status = 'live')
		FROM inbox i JOIN auctions a ON a.id = i.auction_id
		WHERE i.connection_id = $1 AND i.state = 'delivered' AND i.redemption_status = 'unfulfilled'
		  AND i.status_wanted IS NULL`, connID).Scan(&out.ended, &out.live)
	if err != nil {
		s.opts.Logger.WarnContext(ctx, "integrations: unsettled split", "err", err)
		out.ended, out.live = 0, 0
	}
	out.ended = min(out.ended, n)
	out.live = min(out.live, n-out.ended)
	out.inProgress = n - out.ended - out.live
	return out
}

// errBusy: the connection is being set up or synced; try again in a few seconds.
var errBusy = errors.New("integrations: connection busy")

// disconnectBudget bounds the Twitch side of a disconnect or channel switch (several calls of
// up to 10 s each when Twitch is slow). A variable for tests.
var disconnectBudget = 15 * time.Second

// disconnectReadTimeout bounds each of a disconnect's own database reads, which run however
// much of disconnectBudget the Twitch calls before them used. A variable for tests.
var disconnectReadTimeout = 5 * time.Second

// enqueueCleanup inserts twitch.cleanup for subscriptions a disconnect could not delete.
func (s *Service) enqueueCleanup(ctx context.Context, tx pgx.Tx, ids []string) error {
	if len(ids) == 0 || s.jobs == nil {
		return nil
	}
	return s.enqueue(ctx, tx, CleanupArgs{SubscriptionIDs: ids})
}

// disconnectTwitch does the Twitch side of a disconnect (or of replacing a connection's
// channel) and returns the subscriptions it could not delete. Order matters: rewards are
// hidden before the subscriptions go, so no redemption can happen unseen in between. Once
// Twitch is found unavailable the optional reward deletes are skipped (the rewards stay
// hidden and are adopted on the next connect).
func (s *Service) disconnectTwitch(ctx context.Context, c conn) []string {
	// ctx bounds the Twitch calls; our own reads must not fail with it, nor with a deadline
	// shared across the calls: after slow Twitch calls they still run (review follow-up 11).
	dctx := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.WithoutCancel(ctx), disconnectReadTimeout)
	}
	var u *twitch.User
	var rewards []reward
	down := false
	if c.hasTokens() {
		u = s.client.ForConnection(c.ID)
		rctx, cancel := dctx()
		rows, err := s.rewards(rctx, s.opts.Pool, c.ID)
		cancel()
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
				down = down || errors.Is(err, twitch.ErrUnavailable) || ctx.Err() != nil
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
			down = down || errors.Is(err, twitch.ErrUnavailable) || ctx.Err() != nil
			left = append(left, id)
		}
	}
	rctx, cancel := dctx()
	var ids []string
	rows, err := s.opts.Pool.Query(rctx, `SELECT id FROM twitch_subscriptions WHERE connection_id = $1`, c.ID)
	if err == nil {
		ids, err = pgx.CollectRows(rows, pgx.RowTo[string])
	}
	cancel()
	if err != nil {
		s.opts.Logger.WarnContext(ctx, "integrations: disconnect subscriptions", "err", err)
	}
	for _, id := range ids {
		del(id)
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
		if down {
			break
		}
		open := 1
		if s.ingest != nil {
			rctx, cancel := dctx()
			if n, err := s.ingest.OpenCount(rctx, c.ID, r.TwitchID); err == nil {
				open = n
			}
			cancel()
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
		// The pair as stored now: a refresh during the calls above may have rotated it (review
		// L17).
		rctx, cancel := dctx()
		if cur, err := s.connByID(rctx, s.opts.Pool, c.ID); err == nil && cur.hasTokens() {
			c = cur
		}
		cancel()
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
