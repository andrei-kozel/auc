package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"auc/backend/internal/platform/db"
)

// Reward set config (integration_connections.config, m3-design §5.4).
type rewardConfig struct {
	Prefix        string `json:"prefix"`
	InputRequired bool   `json:"inputRequired"`
	Prompt        string `json:"prompt"`
	BindToTimer   bool   `json:"bindToTimer"`
}

// Defaults (decided, m3-design §11 item 6).
var (
	defaultConfig = rewardConfig{Prefix: "Auction", InputRequired: true, Prompt: "Write the lot name", BindToTimer: true}
	defaultCosts  = []int64{100, 500, 1000, 5000}
)

const defaultColor = "#9147FF"

// Reward states (twitch_rewards.state).
const (
	rewardPending  = "pending"
	rewardOK       = "ok"
	rewardError    = "error"
	rewardMissing  = "missing"
	rewardRetiring = "retiring"
)

// Connection error codes (integration_connections.error_code, m3-design §5.3).
const (
	codeSubscriptionFailed  = "subscription_failed"
	codeCallbackUnreachable = "callback_unreachable"
	codeTwitchUnavailable   = "twitch_unavailable"
	codeTokenRevoked        = "token_revoked"
	codeMissingScopes       = "missing_scopes"
)

// Reward error codes (twitch_rewards.error_code, m3-design §5.4).
const (
	rewardTitleTooLong    = "title_too_long"
	rewardTitleTaken      = "title_taken"
	rewardLimit           = "rewards_limit"
	rewardCostInvalid     = "cost_invalid"
	rewardNotManageable   = "not_manageable"
	rewardDeletedOnTwitch = "deleted_on_twitch"
	rewardRejected        = "rejected_by_twitch"
	rewardUnavailable     = "twitch_unavailable"
)

var errNoConnection = errors.New("integrations: not connected")

// conn is an integration_connections row (tokens still sealed).
type conn struct {
	ID            string
	StreamerID    string
	BroadcasterID string
	Login         string
	Scopes        []string
	AccessToken   []byte
	RefreshToken  []byte
	AccessExpires *time.Time
	ValidatedAt   *time.Time
	Status        string
	ErrorCode     string
	Listening     bool
	Open          bool
	Config        rewardConfig
	ConfigVersion int
	Version       int
	StatusSince   time.Time
	CreatedAt     time.Time
}

func (c conn) public() Connection {
	return Connection{ID: c.ID, StreamerID: c.StreamerID, BroadcasterID: c.BroadcasterID, Status: c.Status, Listening: c.Listening}
}

func (c conn) hasTokens() bool { return c.AccessToken != nil && c.RefreshToken != nil }

const connColumns = `id::text, streamer_id::text, provider_user_id, provider_login, scopes, access_token,
	refresh_token, access_expires_at, validated_at, status, COALESCE(error_code, ''), listening, open, config,
	config_version, version, status_since, created_at`

func scanConn(row pgx.Row) (conn, error) {
	var c conn
	var cfg []byte
	err := row.Scan(&c.ID, &c.StreamerID, &c.BroadcasterID, &c.Login, &c.Scopes, &c.AccessToken, &c.RefreshToken,
		&c.AccessExpires, &c.ValidatedAt, &c.Status, &c.ErrorCode, &c.Listening, &c.Open, &cfg, &c.ConfigVersion,
		&c.Version, &c.StatusSince, &c.CreatedAt)
	if err != nil {
		if db.IsNoRows(err) {
			return conn{}, errNoConnection
		}
		return conn{}, err
	}
	c.Config = defaultConfig
	if err := json.Unmarshal(cfg, &c.Config); err != nil {
		return conn{}, fmt.Errorf("integrations: decode config: %w", err)
	}
	return c, nil
}

// querier is a pool, a transaction or one pooled connection.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func (s *Service) connByID(ctx context.Context, q querier, id string) (conn, error) {
	return scanConn(q.QueryRow(ctx, `SELECT `+connColumns+` FROM integration_connections WHERE id = $1`, id))
}

func (s *Service) connByStreamer(ctx context.Context, q querier, streamerID string) (conn, error) {
	return scanConn(q.QueryRow(ctx, `SELECT `+connColumns+` FROM integration_connections
		WHERE streamer_id = $1 AND provider = 'twitch'`, streamerID))
}

func (s *Service) connByBroadcaster(ctx context.Context, q querier, broadcasterID string) (conn, error) {
	return scanConn(q.QueryRow(ctx, `SELECT `+connColumns+` FROM integration_connections
		WHERE provider = 'twitch' AND provider_user_id = $1`, broadcasterID))
}

// reward is a twitch_rewards row.
type reward struct {
	ID        string
	Cost      int64
	Color     string
	Title     string
	Position  int
	TwitchID  string
	State     string
	ErrorCode string
	Enabled   *bool
	Paused    *bool
}

func (s *Service) rewards(ctx context.Context, q querier, connID string) ([]reward, error) {
	rows, err := q.Query(ctx, `SELECT id::text, cost, color, title, position, COALESCE(twitch_reward_id, ''), state,
		COALESCE(error_code, ''), is_enabled, is_paused
		FROM twitch_rewards WHERE connection_id = $1 ORDER BY state = 'retiring', position, cost`, connID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (reward, error) {
		var w reward
		err := r.Scan(&w.ID, &w.Cost, &w.Color, &w.Title, &w.Position, &w.TwitchID, &w.State, &w.ErrorCode, &w.Enabled, &w.Paused)
		return w, err
	})
}

// changed bumps a connection's version after a change the UI shows and calls OnChange.
func (s *Service) changed(ctx context.Context, connID string) {
	var streamerID string
	var version int
	err := s.opts.Pool.QueryRow(ctx, `UPDATE integration_connections SET version = version + 1, updated_at = now()
		WHERE id = $1 RETURNING streamer_id::text, version`, connID).Scan(&streamerID, &version)
	if err != nil {
		if !db.IsNoRows(err) {
			s.opts.Logger.WarnContext(ctx, "integrations: bump version", "err", err)
		}
		return
	}
	s.notify(streamerID, version)
}

func (s *Service) notify(streamerID string, version int) {
	if s.opts.OnChange != nil {
		s.opts.OnChange(streamerID, version)
	}
}

// setStatus changes a connection's status (and error code) and notifies. A status that is
// already set with the same code changes nothing, and neither does any status on a connection
// without tokens: that one is needs_reauth until the streamer reconnects (a late webhook or a
// job racing the token drop must not hide "Reconnect Twitch" behind a state no job retries).
func (s *Service) setStatus(ctx context.Context, connID, status, code string) error {
	var streamerID, broadcasterID string
	var version int
	err := s.opts.Pool.QueryRow(ctx, `UPDATE integration_connections
		SET status = $2, error_code = NULLIF($3, ''), version = version + 1, updated_at = now(),
		    status_since = CASE WHEN status = $2 THEN status_since ELSE now() END
		WHERE id = $1 AND access_token IS NOT NULL AND (status <> $2 OR COALESCE(error_code, '') <> $3)
		RETURNING streamer_id::text, provider_user_id, version`, connID, status, code).Scan(&streamerID, &broadcasterID, &version)
	if db.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("integrations: set status: %w", err)
	}
	s.forgetBroadcaster(broadcasterID)
	s.notify(streamerID, version)
	return nil
}

// needsReauthIf drops the tokens and marks the connection needs_reauth, guarded by the stored
// sealed refresh token: nothing changes if the row holds another grant (a reconnect replaced
// the one that failed). There is deliberately no unguarded form: every caller knows which
// grant it found dead, and a nil guard changes nothing.
func (s *Service) needsReauthIf(ctx context.Context, connID, code string, sealed []byte) error {
	return s.needsReauthOn(ctx, s.opts.Pool, connID, code, sealed)
}

// needsReauthOn is needsReauthIf on q (the token lock's own connection).
func (s *Service) needsReauthOn(ctx context.Context, q querier, connID, code string, sealed []byte) error {
	if sealed == nil {
		return nil
	}
	var streamerID, broadcasterID string
	var version int
	err := q.QueryRow(ctx, `UPDATE integration_connections
		SET access_token = NULL, refresh_token = NULL, access_expires_at = NULL, status = 'needs_reauth',
		    error_code = $2, version = version + 1, updated_at = now(),
		    status_since = CASE WHEN status = 'needs_reauth' THEN status_since ELSE now() END
		WHERE id = $1 AND refresh_token = $3
		RETURNING streamer_id::text, provider_user_id, version`, connID, code, sealed).Scan(&streamerID, &broadcasterID, &version)
	if db.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("integrations: needs_reauth: %w", err)
	}
	s.tokens.forget(connID)
	s.forgetBroadcaster(broadcasterID)
	s.opts.Logger.InfoContext(ctx, "twitch connection needs reauthorization", "connection_id", connID, "code", code)
	s.notify(streamerID, version)
	return nil
}

// repairTokenless shows needs_reauth on connections that lost their tokens but not that
// status (rows left by an older version, where a late status write could land after the
// token drop); connID "" repairs all. Only reconnecting helps such a connection.
func (s *Service) repairTokenless(ctx context.Context, connID string) error {
	rows, err := s.opts.Pool.Query(ctx, `UPDATE integration_connections
		SET status = 'needs_reauth', version = version + 1, updated_at = now(), status_since = now(),
		    error_code = CASE WHEN error_code IN ('token_revoked', 'missing_scopes') THEN error_code ELSE 'token_revoked' END
		WHERE provider = 'twitch' AND access_token IS NULL AND status <> 'needs_reauth' AND ($1 = '' OR id::text = $1)
		RETURNING streamer_id::text, provider_user_id, version`, connID)
	if err != nil {
		return fmt.Errorf("integrations: repair needs_reauth: %w", err)
	}
	type fixed struct {
		streamer, broadcaster string
		version               int
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (fixed, error) {
		var f fixed
		return f, r.Scan(&f.streamer, &f.broadcaster, &f.version)
	})
	if err != nil {
		return fmt.Errorf("integrations: repair needs_reauth: %w", err)
	}
	for _, f := range out {
		s.forgetBroadcaster(f.broadcaster)
		s.notify(f.streamer, f.version)
	}
	return nil
}
