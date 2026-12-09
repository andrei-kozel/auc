package moderators

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"

	"auc/backend/internal/auction"
	"auc/backend/internal/platform/db"
)

// grantColumns are the columns scanGrant reads, from moderator_grants g. A pending row is
// blocked when its person already has a Twitch login here: ActivatePending ran at their
// login and the limit kept the row pending.
var grantColumns = `g.id::text, COALESCE(g.user_id::text, ''),
	COALESCE(CASE WHEN g.status = 'active' THEN ` + nameOf("g.user_id") + ` END, g.pending_name, ''),
	g.status, g.source, g.preset, g.permissions, g.version, g.expires_at, g.created_at,
	g.status = 'pending' AND EXISTS (SELECT 1 FROM user_logins l WHERE l.provider = 'twitch' AND l.provider_user_id = g.twitch_user_id)`

// visible is the condition for grants that exist for the streamer at $2: expired pending
// imports are gone even before the cleanup job deletes them.
const visible = `(g.status = 'active' OR g.expires_at > $2)`

func scanGrant(row pgx.Row) (Moderator, error) {
	var (
		m               Moderator
		status, source  string
		preset          string
		perms           int64
		blocked         bool
		expires, create *time.Time
	)
	if err := row.Scan(&m.ID, &m.UserID, &m.Name, &status, &source, &preset, &perms, &m.Version, &expires, &create, &blocked); err != nil {
		return Moderator{}, err
	}
	m.Status, m.Source, m.Preset, m.Permissions = Status(status), Source(source), auction.Preset(preset), auction.Permission(perms)
	if m.Status == StatusPending && expires != nil {
		t := expires.UTC()
		m.ExpiresAt = &t
	}
	if create != nil {
		m.CreatedAt = create.UTC()
	}
	if blocked {
		m.Blocked = BlockedLimit
	}
	return m, nil
}

// List returns the streamer's grants (active, and pending imports that have not expired;
// oldest first) and invites (newest first, every state until the cleanup job deletes them).
func (s *Store) List(ctx context.Context, streamerID string) ([]Moderator, []Invite, error) {
	grants, invites := []Moderator{}, []Invite{}
	if !validID(streamerID) {
		return grants, invites, nil
	}
	now := s.now()
	rows, err := s.pool.Query(ctx, `SELECT `+grantColumns+` FROM moderator_grants g
		WHERE g.streamer_id = $1 AND `+visible+` ORDER BY g.created_at, g.id`, streamerID, now)
	if err != nil {
		return nil, nil, fmt.Errorf("moderators: list grants: %w", err)
	}
	for rows.Next() {
		m, err := scanGrant(rows)
		if err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("moderators: list grants: %w", err)
		}
		grants = append(grants, m)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("moderators: list grants: %w", err)
	}

	rows, err = s.pool.Query(ctx, `
		SELECT id::text, preset, permissions, created_at, expires_at, used_at, revoked_at, COALESCE(used_by::text, '')
		  FROM moderator_invites WHERE streamer_id = $1 ORDER BY created_at DESC, id DESC`, streamerID)
	if err != nil {
		return nil, nil, fmt.Errorf("moderators: list invites: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			inv             Invite
			preset          string
			perms           int64
			usedAt, revoked *time.Time
		)
		if err := rows.Scan(&inv.ID, &preset, &perms, &inv.CreatedAt, &inv.ExpiresAt, &usedAt, &revoked, &inv.UsedBy); err != nil {
			return nil, nil, fmt.Errorf("moderators: list invites: %w", err)
		}
		inv.StreamerID, inv.Preset, inv.Permissions = streamerID, auction.Preset(preset), auction.Permission(perms)
		inv.CreatedAt, inv.ExpiresAt = inv.CreatedAt.UTC(), inv.ExpiresAt.UTC()
		inv.State = inviteState(usedAt, revoked, inv.ExpiresAt, now)
		invites = append(invites, inv)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, fmt.Errorf("moderators: list invites: %w", err)
	}
	return grants, invites, nil
}

// Update sets the preset and permissions of one of the streamer's grants (active or
// pending) if version is its current version, and returns it with the next version. The
// stored preset is the one the streamer picked; the caller decides "custom" (§3.2).
// Errors: ErrBadRequest, ErrNotFound, *ConflictError.
func (s *Store) Update(ctx context.Context, streamerID, grantID string, version int, preset auction.Preset, perms auction.Permission) (Moderator, error) {
	if err := checkVersion(version); err != nil {
		return Moderator{}, err
	}
	if err := checkGrant(preset, perms); err != nil {
		return Moderator{}, err
	}
	if !validID(streamerID) || !validID(grantID) {
		return Moderator{}, ErrNotFound
	}
	var out Moderator
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		now := s.now()
		var current int
		err := tx.QueryRow(ctx, `SELECT g.version FROM moderator_grants g WHERE g.id = $3 AND g.streamer_id = $1 AND `+visible+` FOR UPDATE`,
			streamerID, now, grantID).Scan(&current)
		if db.IsNoRows(err) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("moderators: load grant: %w", err)
		}
		if current != version {
			return &ConflictError{Current: current}
		}
		if _, err := tx.Exec(ctx, `UPDATE moderator_grants SET preset = $2, permissions = $3, version = version + 1, updated_at = $4 WHERE id = $1`,
			grantID, string(preset), int64(perms), now); err != nil {
			return fmt.Errorf("moderators: update grant: %w", err)
		}
		out, err = scanGrant(tx.QueryRow(ctx, `SELECT `+grantColumns+` FROM moderator_grants g WHERE g.id = $1`, grantID))
		if err != nil {
			return fmt.Errorf("moderators: load grant: %w", err)
		}
		return nil
	})
	if err != nil {
		return Moderator{}, err
	}
	return out, nil
}

// Remove deletes one of the streamer's grants (active or pending) and returns the user it
// belonged to ("" for a pending import). Errors: ErrNotFound.
func (s *Store) Remove(ctx context.Context, streamerID, grantID string) (userID string, err error) {
	if !validID(streamerID) || !validID(grantID) {
		return "", ErrNotFound
	}
	err = s.pool.QueryRow(ctx, `
		DELETE FROM moderator_grants g WHERE g.id = $3 AND g.streamer_id = $1 AND `+visible+`
		RETURNING COALESCE(g.user_id::text, '')`, streamerID, s.now(), grantID).Scan(&userID)
	if db.IsNoRows(err) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("moderators: remove grant: %w", err)
	}
	return userID, nil
}

// Leave deletes the user's grant from the streamer (PD-23). Errors: ErrNotFound.
func (s *Store) Leave(ctx context.Context, userID, streamerID string) error {
	if !validID(userID) || !validID(streamerID) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM moderator_grants WHERE streamer_id = $1 AND user_id = $2`, streamerID, userID)
	if err != nil {
		return fmt.Errorf("moderators: leave: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Moderating lists the streamers the user is an active moderator of, by handle.
func (s *Store) Moderating(ctx context.Context, userID string) ([]Moderating, error) {
	out := []Moderating{}
	if !validID(userID) {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT g.id::text, g.streamer_id::text, st.handle, COALESCE(`+nameOf("st.user_id")+`, st.handle),
		       g.preset, g.permissions, g.version
		  FROM moderator_grants g JOIN streamers st ON st.user_id = g.streamer_id
		 WHERE g.user_id = $1 AND g.status = 'active'
		 ORDER BY st.handle`, userID)
	if err != nil {
		return nil, fmt.Errorf("moderators: list moderating: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			m      Moderating
			preset string
			perms  int64
		)
		if err := rows.Scan(&m.GrantID, &m.StreamerID, &m.StreamerHandle, &m.StreamerName, &preset, &perms, &m.Version); err != nil {
			return nil, fmt.Errorf("moderators: list moderating: %w", err)
		}
		m.Preset, m.Permissions = auction.Preset(preset), auction.Permission(perms)
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("moderators: list moderating: %w", err)
	}
	return out, nil
}

// Active returns the streamer's active grants keyed by user id, for the engine's access
// checks, actors and team (m4-design §6.1). The map also holds the streamer, keyed by
// streamerID, with their own name, AllPermissions and Version 0; callers tell the two apart
// by the key. A user without a handle gets an empty map. Names are "" for an account
// without logins.
func (s *Store) Active(ctx context.Context, streamerID string) (map[string]Grant, error) {
	out := map[string]Grant{}
	if !validID(streamerID) {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT g.user_id::text, COALESCE(`+nameOf("g.user_id")+`, ''), g.permissions, g.version
		  FROM moderator_grants g WHERE g.streamer_id = $1 AND g.status = 'active'
		UNION ALL
		SELECT st.user_id::text, COALESCE(`+nameOf("st.user_id")+`, st.handle), $2, 0
		  FROM streamers st WHERE st.user_id = $1`, streamerID, int64(auction.AllPermissions))
	if err != nil {
		return nil, fmt.Errorf("moderators: load active grants: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			g     Grant
			perms int64
		)
		if err := rows.Scan(&g.UserID, &g.Name, &perms, &g.Version); err != nil {
			return nil, fmt.Errorf("moderators: load active grants: %w", err)
		}
		g.Permissions = auction.Permission(perms)
		out[g.UserID] = g
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("moderators: load active grants: %w", err)
	}
	return out, nil
}

// GrantOf returns the streamer's active grant of userID, for the access message after a
// grant became active (an import, a login that activated a pending import). ErrNotFound
// when there is none.
func (s *Store) GrantOf(ctx context.Context, streamerID, userID string) (Moderator, error) {
	if !validID(streamerID) || !validID(userID) {
		return Moderator{}, ErrNotFound
	}
	m, err := scanGrant(s.pool.QueryRow(ctx, `SELECT `+grantColumns+` FROM moderator_grants g
		WHERE g.streamer_id = $1 AND g.user_id = $2 AND g.status = 'active'`, streamerID, userID))
	if db.IsNoRows(err) {
		return Moderator{}, ErrNotFound
	}
	if err != nil {
		return Moderator{}, fmt.Errorf("moderators: find grant: %w", err)
	}
	return m, nil
}

// HasTwitchLogin reports whether twitchID is one of the Twitch accounts the user logs in
// with (the import's consent must come from the streamer's own channel, m4-design §2.3).
func (s *Store) HasTwitchLogin(ctx context.Context, userID, twitchID string) (bool, error) {
	if !validID(userID) || !twitchIDPattern.MatchString(twitchID) {
		return false, nil
	}
	var ok bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_logins
		WHERE user_id = $1 AND provider = 'twitch' AND provider_user_id = $2)`, userID, twitchID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("moderators: find twitch login: %w", err)
	}
	return ok, nil
}

// ProviderTwitch is the login provider whose user ids pending imports are keyed by.
const ProviderTwitch = "twitch"

// ActivatePending activates the pending imports of the person who just logged in with
// provider/providerUserID as userID (m4-design §2.3; called after every login, so a row the
// limit blocked activates once a slot is free). Each streamer is one transaction under its
// row lock with the limit check of AcceptInvite (0 = unlimited); a row over the limit stays
// pending. A pending row of a streamer the user already moderates is dropped. One call
// handles at most MaxActivationsPerLogin streamers, oldest import first; the rest activate
// at later logins. It returns the streamers whose grant became active (with an error, those
// activated before it).
func (s *Store) ActivatePending(ctx context.Context, userID, provider, providerUserID string, limit int) ([]string, error) {
	activated, _, err := s.activatePending(ctx, userID, provider, providerUserID, limit)
	return activated, err
}

// activatePending runs ActivatePending and also returns the streamers whose pending row
// stayed limit-blocked (their list's visible blocked state changed to "limit").
func (s *Store) activatePending(ctx context.Context, userID, provider, providerUserID string, limit int) (activated, blocked []string, err error) {
	if provider != ProviderTwitch || !twitchIDPattern.MatchString(providerUserID) || !validID(userID) {
		return nil, nil, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT streamer_id::text FROM moderator_grants
		 WHERE status = 'pending' AND twitch_user_id = $1 AND expires_at > $2 AND streamer_id <> $3
		 ORDER BY created_at, id LIMIT $4`, providerUserID, s.now(), userID, MaxActivationsPerLogin)
	if err != nil {
		return nil, nil, fmt.Errorf("moderators: find pending grants: %w", err)
	}
	streamers, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, nil, fmt.Errorf("moderators: find pending grants: %w", err)
	}
	for _, streamerID := range streamers {
		got, err := s.activate(ctx, streamerID, userID, providerUserID, limit)
		if err != nil {
			return activated, blocked, err
		}
		switch got {
		case activationDone:
			activated = append(activated, streamerID)
		case activationBlocked:
			blocked = append(blocked, streamerID)
		}
	}
	return activated, blocked, nil
}

// activation is the outcome of activate.
type activation int

const (
	activationGone    activation = iota // no pending row (removed, expired, activated), or dropped
	activationDone                      // the grant became active
	activationBlocked                   // the limit keeps the row pending
)

// activate activates the streamer's pending row of twitchID for userID, in one transaction
// under the streamer row lock; a pending row of a streamer the user already moderates is
// dropped.
func (s *Store) activate(ctx context.Context, streamerID, userID, twitchID string, limit int) (activation, error) {
	got := activationGone
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		now := s.now()
		if err := lockStreamer(ctx, tx, streamerID); err != nil {
			if errors.Is(err, ErrNotStreamer) {
				return nil // deleted meanwhile
			}
			return err
		}
		var grantID string
		err := tx.QueryRow(ctx, `
			SELECT id::text FROM moderator_grants
			 WHERE streamer_id = $1 AND status = 'pending' AND twitch_user_id = $2 AND expires_at > $3`,
			streamerID, twitchID, now).Scan(&grantID)
		if db.IsNoRows(err) {
			return nil // removed, expired or activated meanwhile
		}
		if err != nil {
			return fmt.Errorf("moderators: load pending grant: %w", err)
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM moderator_grants WHERE streamer_id = $1 AND user_id = $2)`,
			streamerID, userID).Scan(&exists); err != nil {
			return fmt.Errorf("moderators: find grant: %w", err)
		}
		if exists {
			if _, err := tx.Exec(ctx, `DELETE FROM moderator_grants WHERE id = $1`, grantID); err != nil {
				return fmt.Errorf("moderators: drop pending grant: %w", err)
			}
			return nil
		}
		if limit > 0 {
			n, err := countActive(ctx, tx, streamerID)
			if err != nil {
				return err
			}
			if n >= limit {
				got = activationBlocked // stays pending, shown as blocked by the limit
				return nil
			}
		}
		if _, err := tx.Exec(ctx, `
			UPDATE moderator_grants SET user_id = $2, status = 'active', activated_at = $3, updated_at = $3,
			       expires_at = NULL, pending_name = NULL, version = version + 1
			 WHERE id = $1`, grantID, userID, now); err != nil {
			return fmt.Errorf("moderators: activate grant: %w", err)
		}
		got = activationDone
		return nil
	})
	if err != nil {
		return activationGone, err
	}
	return got, nil
}

// TwitchModerator is one entry of Twitch's Get Moderators (user_id, user_login, user_name).
type TwitchModerator struct {
	UserID string
	Login  string
	Name   string
}

// ImportResult is the outcome of one import.
type ImportResult struct {
	// Active are grants that became active: the person already uses auc and the limit allowed
	// it (new, or their pending row the limit blocked earlier).
	Active int
	// Pending are new pending grants of people who had not logged in to auc by the end of
	// the import (those who logged in while it ran count as Active, Limited or Skipped).
	Pending int
	// Limited are people who already use auc whom the limit blocked: a new pending grant, or
	// their pending row from an earlier import, still blocked.
	Limited int
	// Skipped are people with an active grant or a pending row that waits for their first
	// login (never overwritten), the streamer, duplicates, and entries without a Twitch id.
	Skipped int
	// Renewed is the number of existing pending rows whose expires_at this import refreshed.
	Renewed int
	// Activated are the users whose grant became active, for the caller's notifications.
	Activated []string
	// NotModerators are the ids of the streamer's grants imported from Twitch earlier whose
	// person is not in this import (PD-10: listed, never removed).
	NotModerators []string
}

var twitchIDPattern = regexp.MustCompile(`^[0-9]{1,32}$`)

// Import adds the streamer's Twitch moderators in Twitch's order, in one transaction under
// the streamer row lock (m4-design §2.3 step 5): a person with an active grant is skipped
// (permissions are never overwritten); a person who already uses auc becomes an active
// moderator with ImportPreset while the limit allows (0 = unlimited) — also from their
// pending row of an earlier import, which keeps what the streamer set on it; everyone else
// gets a pending grant that expires after PendingTTL, named by their Twitch display name
// (Limited when the limit blocked someone who uses auc). Expired pending rows are dropped
// first, and a pending row the import keeps gets its expiry restarted (PD-9). After the
// commit it reconciles the new pending rows with logins that committed while it ran
// (reconcileImport), so nobody who logged in meanwhile is left pending. At most MaxImport
// entries. Errors: ErrBadRequest, ErrNotStreamer.
func (s *Store) Import(ctx context.Context, streamerID string, mods []TwitchModerator, limit int) (ImportResult, error) {
	if len(mods) > MaxImport {
		return ImportResult{}, fmt.Errorf("%w: at most %d moderators per import", ErrBadRequest, MaxImport)
	}
	ids := make([]string, 0, len(mods))
	for _, m := range mods {
		if twitchIDPattern.MatchString(m.UserID) {
			ids = append(ids, m.UserID)
		}
	}
	perms := auction.Presets[ImportPreset]
	var res ImportResult
	var newPending []string // Twitch ids of the pending rows this import added for people with no login
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		res, newPending = ImportResult{}, nil
		now := s.now()
		if err := lockStreamer(ctx, tx, streamerID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM moderator_grants WHERE streamer_id = $1 AND status = 'pending' AND expires_at <= $2`,
			streamerID, now); err != nil {
			return fmt.Errorf("moderators: drop expired imports: %w", err)
		}
		// Who already has a grant: by user id, and by Twitch id with the row if it is pending.
		hasUser, hasTwitch := map[string]bool{}, map[string]bool{}
		pendingRow := map[string]string{} // Twitch id → id of its pending row
		rows, err := tx.Query(ctx, `
			SELECT id::text, COALESCE(user_id::text, ''), COALESCE(twitch_user_id, ''), status = 'pending'
			  FROM moderator_grants WHERE streamer_id = $1 FOR UPDATE`, streamerID)
		if err != nil {
			return fmt.Errorf("moderators: load grants: %w", err)
		}
		for rows.Next() {
			var id, u, tw string
			var pending bool
			if err := rows.Scan(&id, &u, &tw, &pending); err != nil {
				rows.Close()
				return fmt.Errorf("moderators: load grants: %w", err)
			}
			if u != "" {
				hasUser[u] = true
			}
			if tw != "" {
				hasTwitch[tw] = true
				if pending {
					pendingRow[tw] = id
				}
			}
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("moderators: load grants: %w", err)
		}
		// Which Twitch ids belong to auc users.
		userOf := map[string]string{}
		rows, err = tx.Query(ctx, `SELECT provider_user_id, user_id::text FROM user_logins WHERE provider = 'twitch' AND provider_user_id = ANY($1)`, ids)
		if err != nil {
			return fmt.Errorf("moderators: find users: %w", err)
		}
		for rows.Next() {
			var tw, u string
			if err := rows.Scan(&tw, &u); err != nil {
				rows.Close()
				return fmt.Errorf("moderators: find users: %w", err)
			}
			userOf[tw] = u
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("moderators: find users: %w", err)
		}
		active := 0
		if limit > 0 {
			if active, err = countActive(ctx, tx, streamerID); err != nil {
				return err
			}
		}

		batch := &pgx.Batch{}
		seen := map[string]bool{}
		for _, m := range mods {
			u := userOf[m.UserID]
			if !twitchIDPattern.MatchString(m.UserID) || seen[m.UserID] || u == streamerID {
				res.Skipped++
				continue
			}
			seen[m.UserID] = true
			if rowID, ok := pendingRow[m.UserID]; ok { // from an earlier import, not expired
				switch {
				case u != "" && !hasUser[u] && (limit <= 0 || active < limit):
					// They use auc and a slot is free (the limit blocked them, or they have not
					// logged in since): activate it as their login would, keeping what the
					// streamer set on the row.
					hasUser[u] = true
					active++
					res.Active++
					res.Activated = append(res.Activated, u)
					batch.Queue(`
						UPDATE moderator_grants SET user_id = $2, status = 'active', activated_at = $3, updated_at = $3,
						       expires_at = NULL, pending_name = NULL, version = version + 1
						 WHERE id = $1`, rowID, u, now)
				case u != "" && hasUser[u]:
					res.Skipped++ // they have another grant; their login drops this row
				default:
					// Still waiting for a first login or a free slot: the re-import restarts
					// its expiry (PD-9).
					if u != "" {
						res.Limited++
					} else {
						res.Skipped++
					}
					res.Renewed++
					batch.Queue(`UPDATE moderator_grants SET expires_at = $2 WHERE id = $1`, rowID, now.Add(PendingTTL))
				}
				continue
			}
			if hasTwitch[m.UserID] || u != "" && hasUser[u] {
				res.Skipped++
				continue
			}
			hasTwitch[m.UserID] = true
			if u != "" && (limit <= 0 || active < limit) {
				hasUser[u] = true
				active++
				res.Active++
				res.Activated = append(res.Activated, u)
				batch.Queue(`
					INSERT INTO moderator_grants (id, streamer_id, user_id, twitch_user_id, source, preset, permissions, status, created_at, updated_at, activated_at)
					VALUES ($1, $2, $3, $4, 'twitch', $5, $6, 'active', $7, $7, $7)`,
					s.opts.NewID(), streamerID, u, m.UserID, string(ImportPreset), int64(perms), now)
				continue
			}
			if u != "" {
				res.Limited++ // shown as blocked by the limit; activates at a login or re-import
			} else {
				res.Pending++
				newPending = append(newPending, m.UserID)
			}
			batch.Queue(`
				INSERT INTO moderator_grants (id, streamer_id, twitch_user_id, pending_name, source, preset, permissions, status, expires_at, created_at, updated_at)
				VALUES ($1, $2, $3, $4, 'twitch', $5, $6, 'pending', $7, $8, $8)`,
				s.opts.NewID(), streamerID, m.UserID, auction.CleanIncomingNickname(m.Name, m.Login),
				string(ImportPreset), int64(perms), now.Add(PendingTTL), now)
		}
		if batch.Len() > 0 {
			if err := tx.SendBatch(ctx, batch).Close(); err != nil {
				return fmt.Errorf("moderators: store imported grants: %w", err)
			}
		}

		rows, err = tx.Query(ctx, `
			SELECT id::text FROM moderator_grants
			 WHERE streamer_id = $1 AND source = 'twitch' AND twitch_user_id IS NOT NULL AND NOT (twitch_user_id = ANY($2))
			 ORDER BY created_at, id`, streamerID, ids)
		if err != nil {
			return fmt.Errorf("moderators: find former moderators: %w", err)
		}
		if res.NotModerators, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
			return fmt.Errorf("moderators: find former moderators: %w", err)
		}
		if s.beforeImportCommit != nil {
			s.beforeImportCommit()
		}
		return nil
	})
	if err != nil {
		return ImportResult{}, err
	}
	// The grants are committed: a failed reconcile does not fail the import. The people it
	// missed activate at their next login (ActivatePending), as before the reconcile existed.
	_ = s.reconcileImport(ctx, streamerID, newPending, limit, &res)
	return res, nil
}

// reconcileImport activates the pending rows Import added for people whose first login
// committed while the import ran: their ActivatePending did not see the uncommitted rows.
// A login that commits after the reconcile reads user_logins also commits after the import,
// so its ActivatePending sees the rows; activate re-checks each row under the streamer lock,
// so the two never both activate one. A person it activates moves from Pending to Active
// (and Activated); one the limit blocks moves to Limited; one whose row is gone meanwhile
// (activated by their login, or dropped because they moderate already) moves to Skipped.
func (s *Store) reconcileImport(ctx context.Context, streamerID string, twitchIDs []string, limit int, res *ImportResult) error {
	if len(twitchIDs) == 0 {
		return nil
	}
	rows, err := s.pool.Query(ctx, `SELECT provider_user_id, user_id::text FROM user_logins WHERE provider = 'twitch' AND provider_user_id = ANY($1)`, twitchIDs)
	if err != nil {
		return fmt.Errorf("moderators: find users: %w", err)
	}
	userOf := map[string]string{}
	for rows.Next() {
		var tw, u string
		if err := rows.Scan(&tw, &u); err != nil {
			rows.Close()
			return fmt.Errorf("moderators: find users: %w", err)
		}
		userOf[tw] = u
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("moderators: find users: %w", err)
	}
	for _, tw := range twitchIDs { // Twitch's order
		u := userOf[tw]
		if u == "" || u == streamerID {
			continue
		}
		got, err := s.activate(ctx, streamerID, u, tw, limit)
		if err != nil {
			return err
		}
		res.Pending--
		switch got {
		case activationDone:
			res.Active++
			res.Activated = append(res.Activated, u)
		case activationBlocked:
			res.Limited++
		default:
			res.Skipped++
		}
	}
	return nil
}

// Cleanup deletes invites that expired, were used or were revoked more than
// EndedInviteRetention ago, and pending imports past their expiry (the daily
// moderators.cleanup job, m4-design §2.2, PD-9). It returns how many of each it deleted.
func (s *Store) Cleanup(ctx context.Context) (invites, pending int64, err error) {
	now := s.now()
	before := now.Add(-EndedInviteRetention)
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM moderator_invites WHERE expires_at <= $1 OR used_at <= $1 OR revoked_at <= $1`, before)
	if err != nil {
		return 0, 0, fmt.Errorf("moderators: delete old invites: %w", err)
	}
	invites = tag.RowsAffected()
	tag, err = s.pool.Exec(ctx, `DELETE FROM moderator_grants WHERE status = 'pending' AND expires_at <= $1`, now)
	if err != nil {
		return invites, 0, fmt.Errorf("moderators: delete expired imports: %w", err)
	}
	return invites, tag.RowsAffected(), nil
}
