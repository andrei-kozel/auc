package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/platform/db"
)

// Store is the SQL behind accounts, logins, handles and sessions.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore returns a Store on pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Errors returned by the store.
var (
	ErrNotFound    = errors.New("auth: not found")
	ErrHandleTaken = errors.New("auth: handle taken")
	ErrHasHandle   = errors.New("auth: user already has a handle")
)

// Identity is what we keep from an external login. Deliberately no email (ADR-0011).
type Identity struct {
	Provider    string
	Subject     string // provider user id
	DisplayName string
}

// Account is a user as the API sees it.
type Account struct {
	UserID      string
	Role        string
	DisplayName string
	Handle      string // "" until claimed
}

// UpsertLogin returns the user behind an external login, creating the user on first login.
// Concurrent first logins of the same identity end with one user.
func (s *Store) UpsertLogin(ctx context.Context, id Identity) (userID string, created bool, err error) {
	for range 3 {
		// Update the display name and, when it actually changed for a streamer, queue their
		// public-page purge tag in the same statement (m5-design V3).
		err = s.pool.QueryRow(ctx, `
			WITH prev AS (
				SELECT user_id, display_name FROM user_logins
				 WHERE provider = $1 AND provider_user_id = $2 FOR UPDATE
			), upd AS (
				UPDATE user_logins u SET display_name = $3, last_login_at = now()
				  FROM prev WHERE u.provider = $1 AND u.provider_user_id = $2
				RETURNING u.user_id, (prev.display_name IS DISTINCT FROM $3) AS changed
			), purge AS (
				INSERT INTO cdn_purges (tag)
				SELECT 's:' || s.handle FROM upd JOIN streamers s ON s.user_id = upd.user_id WHERE upd.changed
				ON CONFLICT (tag) DO UPDATE SET queued_at = now(), claim_id = NULL, claimed_at = NULL
			)
			SELECT user_id::text FROM upd`, id.Provider, id.Subject, id.DisplayName).Scan(&userID)
		if err == nil {
			return userID, false, nil
		}
		if !db.IsNoRows(err) {
			return "", false, fmt.Errorf("auth: find login: %w", err)
		}

		newID := uuid.Must(uuid.NewV7()).String()
		err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, newID); err != nil {
				return err
			}
			tag, err := tx.Exec(ctx, `
				INSERT INTO user_logins (provider, provider_user_id, user_id, display_name)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (provider, provider_user_id) DO NOTHING`,
				id.Provider, id.Subject, newID, id.DisplayName)
			if err != nil {
				return err
			}
			if tag.RowsAffected() == 0 {
				return errRaceLost // another request created it; roll back our user row
			}
			return nil
		})
		// err includes the commit: the user exists only if the whole transaction committed.
		switch {
		case err == nil:
			return newID, true, nil
		case errors.Is(err, errRaceLost):
			continue // the other login committed; the UPDATE above finds it
		default:
			return "", false, fmt.Errorf("auth: create user: %w", err)
		}
	}
	return "", false, errors.New("auth: could not create or find the login")
}

var errRaceLost = errors.New("race lost")

// Account loads a user with their latest display name and handle.
func (s *Store) Account(ctx context.Context, userID string) (Account, error) {
	var a Account
	err := s.pool.QueryRow(ctx, `
		SELECT u.id::text, u.role,
		       COALESCE((SELECT display_name FROM user_logins l WHERE l.user_id = u.id ORDER BY last_login_at DESC LIMIT 1), ''),
		       COALESCE(st.handle, '')
		FROM users u LEFT JOIN streamers st ON st.user_id = u.id
		WHERE u.id = $1`, userID).Scan(&a.UserID, &a.Role, &a.DisplayName, &a.Handle)
	if db.IsNoRows(err) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("auth: load account: %w", err)
	}
	return a, nil
}

// HandleTaken reports whether a handle belongs to someone.
func (s *Store) HandleTaken(ctx context.Context, handle string) (bool, error) {
	var taken bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM streamers WHERE handle = $1)`, handle).Scan(&taken)
	if err != nil {
		return false, fmt.Errorf("auth: check handle: %w", err)
	}
	return taken, nil
}

// ClaimHandle makes the user a streamer with the given (validated, normalised) handle.
func (s *Store) ClaimHandle(ctx context.Context, userID, handle string) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, userID, handle)
	switch {
	case db.IsUniqueViolation(err, "streamers_handle_key"):
		return ErrHandleTaken
	case db.IsUniqueViolation(err, "streamers_pkey"):
		return ErrHasHandle
	case err != nil:
		return fmt.Errorf("auth: claim handle: %w", err)
	}
	return nil
}

// PublicStreamer loads the public profile behind a handle.
func (s *Store) PublicStreamer(ctx context.Context, handle string) (Account, error) {
	var a Account
	err := s.pool.QueryRow(ctx, `
		SELECT st.user_id::text, st.handle,
		       COALESCE((SELECT display_name FROM user_logins l WHERE l.user_id = st.user_id ORDER BY last_login_at DESC LIMIT 1), st.handle)
		FROM streamers st WHERE st.handle = $1`, handle).Scan(&a.UserID, &a.Handle, &a.DisplayName)
	if db.IsNoRows(err) {
		return Account{}, ErrNotFound
	}
	if err != nil {
		return Account{}, fmt.Errorf("auth: load streamer: %w", err)
	}
	return a, nil
}

// session is a stored session row.
type session struct {
	UserID     string
	Role       string
	ExpiresAt  time.Time
	LastSeenAt time.Time
}

func (s *Store) createSession(ctx context.Context, hash []byte, userID, ua string, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at, ua_summary) VALUES ($1, $2, $3, $4)`,
		hash, userID, expires, ua)
	if err != nil {
		return fmt.Errorf("auth: create session: %w", err)
	}
	return nil
}

func (s *Store) session(ctx context.Context, hash []byte) (session, error) {
	var ss session
	err := s.pool.QueryRow(ctx, `
		SELECT s.user_id::text, u.role, s.expires_at, s.last_seen_at
		FROM sessions s JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > now()`, hash).
		Scan(&ss.UserID, &ss.Role, &ss.ExpiresAt, &ss.LastSeenAt)
	if db.IsNoRows(err) {
		return session{}, ErrNotFound
	}
	if err != nil {
		return session{}, fmt.Errorf("auth: load session: %w", err)
	}
	return ss, nil
}

// touchSession extends a live session. It returns ErrNotFound when the session was deleted
// or has expired, so a revoked session is never brought back to life.
func (s *Store) touchSession(ctx context.Context, hash []byte, expires time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE sessions SET last_seen_at = now(), expires_at = $2
		WHERE token_hash = $1 AND expires_at > now()`, hash, expires)
	if err != nil {
		return fmt.Errorf("auth: extend session: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) deleteSession(ctx context.Context, hash []byte) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, hash)
	return err
}

func (s *Store) deleteUserSessions(ctx context.Context, userID string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	return err
}

// DeleteExpiredSessions removes expired sessions (daily retention job, ADR-0013 §3).
func (s *Store) DeleteExpiredSessions(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM sessions WHERE expires_at <= now()`)
	if err != nil {
		return 0, fmt.Errorf("auth: delete expired sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// GrantAdmin makes a user an admin, found by user id or @handle. Only the server CLI calls
// this; no API can (ADR-0011).
func (s *Store) GrantAdmin(ctx context.Context, who string) (string, error) {
	who = strings.TrimSpace(who)
	var userID string
	var err error
	if h := NormalizeHandle(who); strings.HasPrefix(who, "@") {
		err = s.pool.QueryRow(ctx, `UPDATE users SET role = 'admin' WHERE id = (SELECT user_id FROM streamers WHERE handle = $1) RETURNING id::text`, h).Scan(&userID)
	} else {
		if _, perr := uuid.Parse(who); perr != nil {
			return "", fmt.Errorf("auth: %q is neither a user id nor an @handle", who)
		}
		err = s.pool.QueryRow(ctx, `UPDATE users SET role = 'admin' WHERE id = $1 RETURNING id::text`, who).Scan(&userID)
	}
	if db.IsNoRows(err) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("auth: grant admin: %w", err)
	}
	return userID, nil
}
