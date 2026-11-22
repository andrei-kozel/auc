package integrations

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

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
// serialised per connection across instances by a session advisory lock
// (auc/twitch-token:<id>); no row lock or transaction is held across the Twitch call.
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

// refresh refreshes the connection's token pair, serialised per connection across
// instances by an advisory lock (no transaction or row lock is held across the Twitch call).
// With stale != "" the caller saw that token rejected: if the stored token differs, another
// caller already refreshed and that token is returned. With stale == "" the stored token is
// refreshed only when it expires within minValidity.
//
// The Twitch call and the write run on a context detached from the caller's: a refresh token
// may rotate, so a pair Twitch has issued must be stored even if the caller gives up.
func (t *tokenStore) refresh(ctx context.Context, connID, stale string) (string, error) {
	work, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	var out string
	var outErr error
	ok, err := t.s.withLock(ctx, "auc/twitch-token:"+connID, 15*time.Second, func(q querier) error {
		out, outErr = t.refreshLocked(work, q, connID, stale)
		return nil
	})
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w: token refresh busy", twitch.ErrUnavailable)
	}
	return out, outErr
}

// refreshLocked runs under the token lock; q is the lock's own connection, so a refresh holds
// one pooled connection besides whatever its caller holds.
func (t *tokenStore) refreshLocked(ctx context.Context, q querier, connID, stale string) (string, error) {
	row, err := t.s.connByID(ctx, q, connID)
	if errors.Is(err, errNoConnection) {
		return "", twitch.ErrNeedsReauth
	}
	if err != nil {
		return "", err
	}
	if !row.hasTokens() {
		return "", twitch.ErrNeedsReauth
	}
	access, err := t.s.opts.Keyring.Open(row.AccessToken, tokenAAD(connID, "access"))
	if err != nil {
		return "", fmt.Errorf("integrations: open access token: %w", err)
	}
	fresh := row.AccessExpires != nil && row.AccessExpires.Sub(t.s.now()) > minValidity
	if fresh && (stale == "" || string(access) != stale) {
		t.remember(connID, cachedToken{token: string(access), broadcaster: row.BroadcasterID, expires: *row.AccessExpires})
		return string(access), nil // valid, or someone else refreshed meanwhile
	}
	refresh, err := t.s.opts.Keyring.Open(row.RefreshToken, tokenAAD(connID, "refresh"))
	if err != nil {
		return "", fmt.Errorf("integrations: open refresh token: %w", err)
	}
	tok, err := t.s.client.Refresh(ctx, string(refresh))
	if errors.Is(err, twitch.ErrNeedsReauth) {
		// Only if the grant we refreshed is still the stored one: a reconnect may have
		// replaced it meanwhile.
		if err := t.s.needsReauthOn(ctx, q, connID, codeTokenRevoked, row.RefreshToken); err != nil {
			return "", err // not marked: the caller retries, and the next refresh finds the grant dead again
		}
		return "", twitch.ErrNeedsReauth
	}
	if err != nil {
		t.s.opts.Logger.WarnContext(ctx, "integrations: token refresh failed", "connection_id", connID, "err", err)
		return "", err
	}
	expires := t.s.now().Add(time.Duration(tok.ExpiresIn) * time.Second)
	tag, err := q.Exec(ctx, `UPDATE integration_connections
		SET access_token = $2, refresh_token = $3, access_expires_at = $4, scopes = $5, updated_at = now()
		WHERE id = $1 AND refresh_token = $6`, connID,
		t.s.opts.Keyring.Seal([]byte(tok.AccessToken), tokenAAD(connID, "access")),
		t.s.opts.Keyring.Seal([]byte(tok.RefreshToken), tokenAAD(connID, "refresh")),
		expires, scopesOr(tok.Scope, row.Scopes), row.RefreshToken)
	if err != nil {
		return "", err
	}
	if tag.RowsAffected() == 0 {
		// A reconnect stored another grant meanwhile: use that one (it is fresh).
		t.forget(connID)
		cur, err := t.s.connByID(ctx, q, connID)
		if errors.Is(err, errNoConnection) {
			return "", twitch.ErrNeedsReauth // disconnected meanwhile
		}
		if err != nil {
			return "", err // a database error says nothing about the grant
		}
		if !cur.hasTokens() {
			return "", twitch.ErrNeedsReauth
		}
		a, err := t.s.opts.Keyring.Open(cur.AccessToken, tokenAAD(connID, "access"))
		if err != nil {
			return "", fmt.Errorf("integrations: open access token: %w", err)
		}
		return string(a), nil
	}
	t.remember(connID, cachedToken{token: tok.AccessToken, broadcaster: row.BroadcasterID, expires: expires})
	return tok.AccessToken, nil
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
