// Package moderators stores who may help run a streamer's live auction
// (docs/architecture/m4-design.md §2, §5, §6.1; ADR-0011): grants (active moderators and
// pending Twitch imports), single-use invite links and the Twitch import.
//
// A grant is streamer ↔ user with a preset, permission bits, a status and a version. Pending
// grants are imported Twitch moderators who have not used auc yet: keyed by their Twitch user
// id, they activate when that person logs in (ActivatePending) and are forgotten after 30
// days (PD-9). Invite tokens are stored as SHA-256 only and are never logged.
//
// Every change that can add an active grant (accepting an invite, activating a pending grant,
// an import) runs in one transaction that first locks the streamer's row, so concurrent
// changes cannot exceed the moderator limit (0 = unlimited; PD-11, PD-12: active grants only)
// and a token is used at most once. A refused change rolls back and leaves the invite usable.
//
// The store only touches the database. Callers tell the engine (GrantsChanged) and the
// realtime hub about committed changes (§6.2).
package moderators

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
)

// Limits and lifetimes (m4-design §2.2, §2.3; security.md).
const (
	// DefaultInviteTTL is how long an invite link is valid (SPEC: 24 hours).
	DefaultInviteTTL = 24 * time.Hour
	// MaxOpenInvites is how many unused, unrevoked, unexpired invites a streamer may hold.
	MaxOpenInvites = 10
	// MaxInvitesPerDay is how many invites a streamer may create in 24 hours.
	MaxInvitesPerDay = 20
	// PendingTTL is how long a pending import waits for its person's first login (PD-9).
	PendingTTL = 30 * 24 * time.Hour
	// EndedInviteRetention is how long used, revoked and expired invites are kept.
	EndedInviteRetention = 30 * 24 * time.Hour
	// MaxImport is the most Twitch moderators one import takes (m4-design §2.3 step 3).
	MaxImport = 1000
	// MaxActivationsPerLogin is the most streamers whose pending imports one login activates
	// (ActivatePending runs before the login redirect, so its work is bounded); the oldest go
	// first and the rest activate at later logins.
	MaxActivationsPerLogin = 20
)

// ImportPreset is the preset of moderators imported from Twitch (PD-7).
const ImportPreset = auction.PresetHelper

// Status is a grant's status.
type Status string

const (
	StatusPending Status = "pending" // imported, waiting for the person's first login; user id empty
	StatusActive  Status = "active"
)

// Source says how a grant came about.
type Source string

const (
	SourceInvite Source = "invite"
	SourceTwitch Source = "twitch"
)

// BlockedLimit is Moderator.Blocked for a pending grant whose person already uses auc but
// could not be activated because the limit was reached.
const BlockedLimit = "limit"

// InviteState is an invite's state as the streamer's list shows it.
type InviteState string

const (
	InviteOpen    InviteState = "open"
	InviteUsed    InviteState = "used"
	InviteRevoked InviteState = "revoked"
	InviteExpired InviteState = "expired"
)

// Errors returned by the store.
var (
	// ErrNotFound: no such grant or invite of this streamer (404).
	ErrNotFound = errors.New("moderators: not found")
	// ErrNotStreamer: the user has no handle yet, so has no moderators or invites (403
	// handle_required).
	ErrNotStreamer = errors.New("moderators: the user has no handle yet")
	// ErrBadRequest: a malformed argument (preset, permissions, version, Twitch id) (400).
	ErrBadRequest = errors.New("moderators: bad request")
	// ErrInviteInvalid: an unknown, malformed, used, revoked or expired token, all alike so
	// the answer is no oracle (404 invite_invalid).
	ErrInviteInvalid = errors.New("moderators: invalid invite")
	// ErrInviteUsed: revoking an invite that was accepted (409 invite_used).
	ErrInviteUsed = errors.New("moderators: invite already used")
	// ErrOwnInvite: a streamer accepting their own invite; it stays usable (409 own_invite).
	ErrOwnInvite = errors.New("moderators: own invite")
	// ErrAlreadyModerator: accepting an invite of a streamer one already moderates; the
	// invite stays usable (409 already_moderator, PD-19).
	ErrAlreadyModerator = errors.New("moderators: already a moderator")
	// ErrTooManyInvites: more than MaxInvitesPerDay invites in 24 hours (429).
	ErrTooManyInvites = errors.New("moderators: too many invites created today")
)

// LimitError: a limit was reached (409 limit). Limit is "moderators" (accepting an invite)
// or "invites" (creating one), the dto.Limit* names.
type LimitError struct {
	Limit string
	Max   int
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("moderators: %s limit of %d reached", e.Limit, e.Max)
}

// Limit names in LimitError.
const (
	LimitModerators = "moderators"
	LimitInvites    = "invites"
)

// ConflictError: an update named an old version of the grant (409 conflict, Seq = Current).
type ConflictError struct{ Current int }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("moderators: version conflict (current %d)", e.Current)
}

// Moderator is one grant in the streamer's list.
type Moderator struct {
	ID          string
	UserID      string // "" while pending
	Name        string // the login's display name, or the pending Twitch name
	Status      Status
	Source      Source
	Preset      auction.Preset
	Permissions auction.Permission
	Version     int
	ExpiresAt   *time.Time // pending only
	Blocked     string     // BlockedLimit or ""
	CreatedAt   time.Time
}

// Invite is one invite link of a streamer, without its token.
type Invite struct {
	ID          string
	StreamerID  string
	Preset      auction.Preset
	Permissions auction.Permission
	CreatedAt   time.Time
	ExpiresAt   time.Time
	State       InviteState
	UsedBy      string // user id; "" unless used (and the user still exists)
}

// InvitePreview is what accepting an invite would grant.
type InvitePreview struct {
	StreamerID     string
	StreamerHandle string
	StreamerName   string
	Preset         auction.Preset
	Permissions    auction.Permission
	ExpiresAt      time.Time
}

// Moderating is one streamer a user moderates.
type Moderating struct {
	GrantID        string
	StreamerID     string
	StreamerHandle string
	StreamerName   string
	Preset         auction.Preset
	Permissions    auction.Permission
	Version        int
}

// Grant is what the engine needs of an active grant to build a moderator's Actor and the
// team (m4-design §6.1).
type Grant struct {
	UserID      string
	Name        string
	Permissions auction.Permission
	Version     int
}

// Options configure a Store. Zero values get production defaults.
type Options struct {
	Now       func() time.Time // default time.Now
	NewID     func() string    // grant and invite ids; default UUIDv7
	InviteTTL time.Duration    // default DefaultInviteTTL
}

// Store is the SQL behind moderator_grants and moderator_invites.
type Store struct {
	pool *pgxpool.Pool
	opts Options
	// beforeImportCommit, when set (tests only), runs inside Import's transaction after the
	// grants are written and before the commit.
	beforeImportCommit func()
}

// NewStore returns a Store on pool.
func NewStore(pool *pgxpool.Pool, opts Options) *Store {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.NewID == nil {
		opts.NewID = func() string { return uuid.Must(uuid.NewV7()).String() }
	}
	if opts.InviteTTL <= 0 {
		opts.InviteTTL = DefaultInviteTTL
	}
	return &Store{pool: pool, opts: opts}
}

// now is the store clock in UTC with microsecond precision, as PostgreSQL stores it.
func (s *Store) now() time.Time { return s.opts.Now().UTC().Truncate(time.Microsecond) }

// checkGrant validates a preset and permission bits before they are stored.
func checkGrant(preset auction.Preset, perms auction.Permission) error {
	switch preset {
	case auction.PresetHelper, auction.PresetModerator, auction.PresetCohost, auction.PresetCustom:
	default:
		return fmt.Errorf("%w: unknown preset %q", ErrBadRequest, preset)
	}
	if perms&^auction.ModeratorGrantable != 0 {
		return fmt.Errorf("%w: permissions outside the grantable set", ErrBadRequest)
	}
	return nil
}

// checkVersion refuses versions the integer column cannot hold, with room for the +1.
func checkVersion(v int) error {
	if v < 1 || v > math.MaxInt32-1 {
		return fmt.Errorf("%w: version must be between 1 and %d", ErrBadRequest, math.MaxInt32-1)
	}
	return nil
}

// validID reports whether id can be a uuid column value; other ids match no row.
func validID(id string) bool { return uuid.Validate(id) == nil }

// nameOf is the SQL for the display name of the user in column col (table-qualified: an
// unqualified name would bind to user_logins inside the subquery): the Twitch login's,
// else any login's, newest first; NULL for a user without logins (deleted).
func nameOf(col string) string {
	return `(SELECT l.display_name FROM user_logins l WHERE l.user_id = ` + col +
		` ORDER BY (l.provider = 'twitch') DESC, l.last_login_at DESC LIMIT 1)`
}
