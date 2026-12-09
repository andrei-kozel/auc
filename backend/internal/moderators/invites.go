package moderators

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db"
)

// tokenBytes is the invite token's entropy: 32 bytes from crypto/rand, 43 base64url
// characters (m4-design §2.2).
const tokenBytes = 32

var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// newToken returns a fresh invite token and its stored hash.
func newToken() (token string, hash []byte) {
	b := make([]byte, tokenBytes)
	_, _ = rand.Read(b) // never fails (crypto/rand)
	token = base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(token))
	return token, h[:]
}

// hashToken returns the stored hash of a well-formed token; false for anything that cannot
// be one of ours.
func hashToken(token string) ([]byte, bool) {
	if !tokenPattern.MatchString(token) {
		return nil, false
	}
	h := sha256.Sum256([]byte(token))
	return h[:], true
}

// InviteURL is the link the streamer shares: the token is in the fragment, which browsers
// never send to a server, so it reaches no proxy or access log and no Referer
// (m4-design §2.2).
func InviteURL(publicBase *url.URL, token string) string {
	return publicBase.String() + "/invite#t=" + token
}

// lockStreamer takes the streamer row lock that serialises every grant change of one
// streamer (limit checks, single use). FOR NO KEY UPDATE conflicts with itself like FOR
// UPDATE but not with the key-share locks of foreign-key checks, so inserts of the
// streamer's participants or inbox rows do not wait for it.
func lockStreamer(ctx context.Context, tx pgx.Tx, streamerID string) error {
	if !validID(streamerID) {
		return ErrNotStreamer
	}
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM streamers WHERE user_id = $1 FOR NO KEY UPDATE`, streamerID).Scan(&one)
	if db.IsNoRows(err) {
		return ErrNotStreamer
	}
	if err != nil {
		return fmt.Errorf("moderators: lock streamer: %w", err)
	}
	return nil
}

// RequireStreamer returns ErrNotStreamer unless the user has a handle (a streamers row), the
// check the streamer-only routes make before anything else.
func (s *Store) RequireStreamer(ctx context.Context, userID string) error {
	if !validID(userID) {
		return ErrNotStreamer
	}
	var ok bool
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)`, userID).Scan(&ok); err != nil {
		return fmt.Errorf("moderators: find streamer: %w", err)
	}
	if !ok {
		return ErrNotStreamer
	}
	return nil
}

// countActive counts the streamer's active grants (the plan limit counts only these, PD-12).
func countActive(ctx context.Context, tx pgx.Tx, streamerID string) (int, error) {
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM moderator_grants WHERE streamer_id = $1 AND status = 'active'`, streamerID).Scan(&n); err != nil {
		return 0, fmt.Errorf("moderators: count active: %w", err)
	}
	return n, nil
}

// inviteState is the state of an invite row at now.
func inviteState(usedAt, revokedAt *time.Time, expiresAt, now time.Time) InviteState {
	switch {
	case usedAt != nil:
		return InviteUsed
	case revokedAt != nil:
		return InviteRevoked
	case !expiresAt.After(now):
		return InviteExpired
	}
	return InviteOpen
}

// CreateInvite creates a single-use invite of the streamer and returns it with its token,
// which is not stored and cannot be read again. Errors: ErrBadRequest, ErrNotStreamer,
// *LimitError (LimitInvites: MaxOpenInvites open invites), ErrTooManyInvites.
func (s *Store) CreateInvite(ctx context.Context, streamerID string, preset auction.Preset, perms auction.Permission) (Invite, string, error) {
	if err := checkGrant(preset, perms); err != nil {
		return Invite{}, "", err
	}
	token, hash := newToken()
	now := s.now()
	inv := Invite{
		ID: s.opts.NewID(), StreamerID: streamerID, Preset: preset, Permissions: perms,
		CreatedAt: now, ExpiresAt: now.Add(s.opts.InviteTTL), State: InviteOpen,
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockStreamer(ctx, tx, streamerID); err != nil {
			return err
		}
		var open, today int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE used_at IS NULL AND revoked_at IS NULL AND expires_at > $2),
			       count(*) FILTER (WHERE created_at > $3)
			  FROM moderator_invites WHERE streamer_id = $1`, streamerID, now, now.Add(-24*time.Hour)).Scan(&open, &today); err != nil {
			return fmt.Errorf("moderators: count invites: %w", err)
		}
		if open >= MaxOpenInvites {
			return &LimitError{Limit: LimitInvites, Max: MaxOpenInvites}
		}
		if today >= MaxInvitesPerDay {
			return ErrTooManyInvites
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO moderator_invites (id, streamer_id, token_hash, preset, permissions, created_at, expires_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			inv.ID, streamerID, hash, string(preset), int64(perms), now, inv.ExpiresAt); err != nil {
			return fmt.Errorf("moderators: create invite: %w", err)
		}
		return nil
	})
	if err != nil {
		return Invite{}, "", err
	}
	return inv, token, nil
}

// RevokeInvite revokes an unused invite of the streamer. Revoking a revoked invite is a
// no-op. Errors: ErrNotFound, ErrInviteUsed.
func (s *Store) RevokeInvite(ctx context.Context, streamerID, inviteID string) error {
	if !validID(streamerID) || !validID(inviteID) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE moderator_invites SET revoked_at = $3
		 WHERE id = $1 AND streamer_id = $2 AND used_at IS NULL AND revoked_at IS NULL`, inviteID, streamerID, s.now())
	if err != nil {
		return fmt.Errorf("moderators: revoke invite: %w", err)
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var used bool
	err = s.pool.QueryRow(ctx, `SELECT used_at IS NOT NULL FROM moderator_invites WHERE id = $1 AND streamer_id = $2`,
		inviteID, streamerID).Scan(&used)
	switch {
	case db.IsNoRows(err):
		return ErrNotFound
	case err != nil:
		return fmt.Errorf("moderators: revoke invite: %w", err)
	case used:
		return ErrInviteUsed
	}
	return nil // already revoked
}

// PreviewInvite returns what accepting the invite behind token would grant. Unknown,
// malformed, used, revoked and expired tokens are all ErrInviteInvalid.
func (s *Store) PreviewInvite(ctx context.Context, token string) (InvitePreview, error) {
	hash, ok := hashToken(token)
	if !ok {
		return InvitePreview{}, ErrInviteInvalid
	}
	var (
		p      InvitePreview
		preset string
		perms  int64
	)
	err := s.pool.QueryRow(ctx, `
		SELECT i.streamer_id::text, st.handle, COALESCE(`+nameOf("st.user_id")+`, st.handle),
		       i.preset, i.permissions, i.expires_at
		  FROM moderator_invites i JOIN streamers st ON st.user_id = i.streamer_id
		 WHERE i.token_hash = $1 AND i.used_at IS NULL AND i.revoked_at IS NULL AND i.expires_at > $2`,
		hash, s.now()).Scan(&p.StreamerID, &p.StreamerHandle, &p.StreamerName, &preset, &perms, &p.ExpiresAt)
	if db.IsNoRows(err) {
		return InvitePreview{}, ErrInviteInvalid
	}
	if err != nil {
		return InvitePreview{}, fmt.Errorf("moderators: preview invite: %w", err)
	}
	p.Preset, p.Permissions, p.ExpiresAt = auction.Preset(preset), auction.Permission(perms), p.ExpiresAt.UTC()
	return p, nil
}

// AcceptInvite makes userID a moderator of the invite's streamer with the invite's preset
// and permissions, in one transaction under the streamer row lock (m4-design §2.2): the
// invite is used at most once however many acceptances race, and the active grants never
// exceed limit (0 = unlimited). A pending import of the same person (by their Twitch login)
// is replaced. A refused acceptance rolls back and leaves the invite usable.
// Errors: ErrInviteInvalid, ErrOwnInvite, ErrAlreadyModerator, *LimitError (LimitModerators).
func (s *Store) AcceptInvite(ctx context.Context, token, userID string, limit int) (Moderating, error) {
	hash, ok := hashToken(token)
	if !ok || !validID(userID) {
		return Moderating{}, ErrInviteInvalid
	}
	// Only a usable invite gets past here, so an ended own invite is invalid, not own_invite.
	// The transaction below checks usability again under the lock.
	var streamerID string
	err := s.pool.QueryRow(ctx, `
		SELECT streamer_id::text FROM moderator_invites
		 WHERE token_hash = $1 AND used_at IS NULL AND revoked_at IS NULL AND expires_at > $2`,
		hash, s.now()).Scan(&streamerID)
	if db.IsNoRows(err) {
		return Moderating{}, ErrInviteInvalid
	}
	if err != nil {
		return Moderating{}, fmt.Errorf("moderators: find invite: %w", err)
	}
	if streamerID == userID {
		return Moderating{}, ErrOwnInvite
	}
	var out Moderating
	err = db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		now := s.now()
		if err := lockStreamer(ctx, tx, streamerID); err != nil {
			if errors.Is(err, ErrNotStreamer) {
				return ErrInviteInvalid // deleted meanwhile; its invites went with it
			}
			return err
		}
		var (
			preset string
			perms  int64
		)
		err := tx.QueryRow(ctx, `
			UPDATE moderator_invites SET used_at = $3, used_by = $4
			 WHERE token_hash = $1 AND streamer_id = $2
			   AND used_at IS NULL AND revoked_at IS NULL AND expires_at > $3
			RETURNING preset, permissions`, hash, streamerID, now, userID).Scan(&preset, &perms)
		if db.IsNoRows(err) {
			return ErrInviteInvalid
		}
		if err != nil {
			return fmt.Errorf("moderators: use invite: %w", err)
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM moderator_grants WHERE streamer_id = $1 AND user_id = $2)`,
			streamerID, userID).Scan(&exists); err != nil {
			return fmt.Errorf("moderators: find grant: %w", err)
		}
		if exists {
			return ErrAlreadyModerator
		}
		if limit > 0 {
			n, err := countActive(ctx, tx, streamerID)
			if err != nil {
				return err
			}
			if n >= limit {
				return &LimitError{Limit: LimitModerators, Max: limit}
			}
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM moderator_grants
			 WHERE streamer_id = $1 AND status = 'pending'
			   AND twitch_user_id IN (SELECT provider_user_id FROM user_logins WHERE user_id = $2 AND provider = 'twitch')`,
			streamerID, userID); err != nil {
			return fmt.Errorf("moderators: drop pending import: %w", err)
		}
		out = Moderating{GrantID: s.opts.NewID(), StreamerID: streamerID, Preset: auction.Preset(preset),
			Permissions: auction.Permission(perms), Version: 1}
		if _, err := tx.Exec(ctx, `
			INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status, created_at, updated_at, activated_at)
			VALUES ($1, $2, $3, 'invite', $4, $5, 'active', $6, $6, $6)`,
			out.GrantID, streamerID, userID, preset, perms, now); err != nil {
			return fmt.Errorf("moderators: create grant: %w", err)
		}
		if err := tx.QueryRow(ctx, `SELECT st.handle, COALESCE(`+nameOf("st.user_id")+`, st.handle) FROM streamers st WHERE st.user_id = $1`,
			streamerID).Scan(&out.StreamerHandle, &out.StreamerName); err != nil {
			return fmt.Errorf("moderators: load streamer: %w", err)
		}
		return nil
	})
	if err != nil {
		return Moderating{}, err
	}
	return out, nil
}
