package moderators

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"auc/backend/internal/realtime"
)

// loginActivateBudget bounds the activation work that runs before the login redirect.
const loginActivateBudget = 3 * time.Second

// LoginActivator returns the auth.Handler.OnLogin hook that activates the pending Twitch
// imports of the person who just logged in (m4-design §2.3): ActivatePending with the limit
// (0 = unlimited) on every login, so a row the limit blocked activates once a slot is free.
// For each streamer whose grant became active the engine is told, the streamer's connections
// get a moderators message (their list changed, m4-design §7.3) and the user's connections
// get access with the grant as stored (the streamer may have edited the pending row).
// The activation runs under loginActivateBudget (and ActivatePending handles at most
// MaxActivationsPerLogin streamers), so a slow database cannot hold the login redirect;
// what it activated before running out is still announced. Errors are logged with the user
// id (never the provider's subject) and never fail the login.
func LoginActivator(store *Store, notifier Notifier, publish func(userID string, msg realtime.ServerMessage),
	limit int, logger *slog.Logger) func(ctx context.Context, userID, provider, subject string) {
	return func(ctx context.Context, userID, provider, subject string) {
		actx, cancelActivate := context.WithTimeout(ctx, loginActivateBudget)
		activated, blocked, err := store.activatePending(actx, userID, provider, subject, limit)
		cancelActivate()
		if err != nil {
			// Rows activated before the error are committed: they are still announced below.
			logger.ErrorContext(ctx, "login: activate imported moderator grants", "user_id", userID, "err", err)
		}
		for _, streamerID := range blocked {
			// The row stayed pending, but its visible blocked state is now "limit".
			listChanged(publish, streamerID)
		}
		if len(activated) == 0 {
			return
		}
		// The grants are active now: announce them even if the login request goes away.
		nctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), importNotifyBudget)
		defer cancel()
		for _, streamerID := range activated {
			notifier.GrantsChanged(streamerID)
			listChanged(publish, streamerID)
			m, err := store.GrantOf(nctx, streamerID, userID)
			if errors.Is(err, ErrNotFound) {
				continue // removed meanwhile; Remove sent role none
			}
			if err != nil {
				logger.ErrorContext(ctx, "login: access message", "user_id", userID, "streamer_id", streamerID, "err", err)
				continue
			}
			publish(userID, realtime.ServerMessage{
				Type: realtime.MsgAccess, StreamerID: streamerID, Role: realtime.AccessRoleModerator,
				Permissions: m.Permissions.Names(), Preset: string(m.Preset),
			})
		}
	}
}
