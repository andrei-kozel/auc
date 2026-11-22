package integrations

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/platform/db"
	"auc/backend/internal/twitch"
)

// Tokens are sealed with AAD "auc/integration-token/v1:<connection id>:access|refresh"
// (m3-design §5.2), so a value copied to another row or column does not open.
func tokenAAD(connID, kind string) []byte {
	return []byte("auc/integration-token/v1:" + connID + ":" + kind)
}

// minValidity: a token with less left is refreshed before use (m3-design §5.3).
const minValidity = 5 * time.Minute

// tokenStore implements twitch.UserTokens over integration_connections. Refreshes are
// serialised per connection across instances by SELECT … FOR UPDATE on the row.
type tokenStore struct {
	s *Service

	mu    sync.Mutex
	cache map[string]cachedToken // connection id → open access token
}

type cachedToken struct {
	token, broadcaster string
	expires            time.Time
}

var _ twitch.UserTokens = (*tokenStore)(nil)

func (t *tokenStore) forget(connID string) {
	t.mu.Lock()
	delete(t.cache, connID)
	t.mu.Unlock()
}

func (t *tokenStore) remember(connID string, c cachedToken) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.cache) > 10000 {
		clear(t.cache)
	}
	t.cache[connID] = c
}

// AccessToken implements twitch.UserTokens.
func (t *tokenStore) AccessToken(ctx context.Context, connID string) (string, string, error) {
	now := t.s.now()
	t.mu.Lock()
	c, ok := t.cache[connID]
	t.mu.Unlock()
	if ok && c.expires.Sub(now) > minValidity {
		return c.token, c.broadcaster, nil
	}
	row, err := t.s.connByID(ctx, t.s.opts.Pool, connID)
	if errors.Is(err, errNoConnection) {
		return "", "", twitch.ErrNeedsReauth
	}
	if err != nil {
		return "", "", err
	}
	if !row.hasTokens() {
		return "", "", twitch.ErrNeedsReauth
	}
	if row.AccessExpires != nil && row.AccessExpires.Sub(now) > minValidity {
		tok, err := t.s.opts.Keyring.Open(row.AccessToken, tokenAAD(connID, "access"))
		if err != nil {
			return "", "", fmt.Errorf("integrations: open access token: %w", err)
		}
		t.remember(connID, cachedToken{token: string(tok), broadcaster: row.BroadcasterID, expires: *row.AccessExpires})
		return string(tok), row.BroadcasterID, nil
	}
	tok, err := t.refresh(ctx, connID, "")
	if err != nil {
		return "", "", err
	}
	return tok, row.BroadcasterID, nil
}

// ForceRefresh implements twitch.UserTokens.
func (t *tokenStore) ForceRefresh(ctx context.Context, connID, stale string) (string, error) {
	t.forget(connID)
	return t.refresh(ctx, connID, stale)
}

// refresh refreshes the connection's token pair under the row lock. With stale != "" the
// caller saw that token rejected: if the stored token differs, another caller already
// refreshed and that token is returned. With stale == "" the stored token is refreshed only
// when it expires within minValidity.
func (t *tokenStore) refresh(ctx context.Context, connID, stale string) (string, error) {
	var out string
	revoked := false
	err := db.InTx(ctx, t.s.opts.Pool, func(tx pgx.Tx) error {
		row, err := scanConn(tx.QueryRow(ctx, `SELECT `+connColumns+` FROM integration_connections WHERE id = $1 FOR UPDATE`, connID))
		if errors.Is(err, errNoConnection) {
			return twitch.ErrNeedsReauth
		}
		if err != nil {
			return err
		}
		if !row.hasTokens() {
			return twitch.ErrNeedsReauth
		}
		access, err := t.s.opts.Keyring.Open(row.AccessToken, tokenAAD(connID, "access"))
		if err != nil {
			return fmt.Errorf("integrations: open access token: %w", err)
		}
		fresh := row.AccessExpires != nil && row.AccessExpires.Sub(t.s.now()) > minValidity
		if (stale != "" && string(access) != stale && fresh) || (stale == "" && fresh) {
			out = string(access) // someone else refreshed meanwhile
			t.remember(connID, cachedToken{token: out, broadcaster: row.BroadcasterID, expires: *row.AccessExpires})
			return nil
		}
		refresh, err := t.s.opts.Keyring.Open(row.RefreshToken, tokenAAD(connID, "refresh"))
		if err != nil {
			return fmt.Errorf("integrations: open refresh token: %w", err)
		}
		tok, err := t.s.client.Refresh(ctx, string(refresh))
		if errors.Is(err, twitch.ErrNeedsReauth) {
			revoked = true
			return err
		}
		if err != nil {
			return err
		}
		expires := t.s.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
		if _, err := tx.Exec(ctx, `UPDATE integration_connections
			SET access_token = $2, refresh_token = $3, access_expires_at = $4, scopes = $5, updated_at = now()
			WHERE id = $1`, connID,
			t.s.opts.Keyring.Seal([]byte(tok.AccessToken), tokenAAD(connID, "access")),
			t.s.opts.Keyring.Seal([]byte(tok.RefreshToken), tokenAAD(connID, "refresh")),
			expires, scopesOr(tok.Scope, row.Scopes)); err != nil {
			return err
		}
		out = tok.AccessToken
		t.remember(connID, cachedToken{token: out, broadcaster: row.BroadcasterID, expires: expires})
		return nil
	})
	if revoked {
		if err := t.s.needsReauth(ctx, connID, codeTokenRevoked); err != nil {
			t.s.opts.Logger.ErrorContext(ctx, "integrations: mark needs_reauth", "err", err)
		}
		return "", twitch.ErrNeedsReauth
	}
	return out, err
}

func scopesOr(s, fallback []string) []string {
	if len(s) > 0 {
		return s
	}
	if fallback == nil {
		return []string{}
	}
	return fallback
}
