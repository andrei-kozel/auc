package publicpage

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/cdn"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// Errors of the Store.
var (
	ErrHandleRequired = errors.New("publicpage: the user has no handle")
	ErrAuctionMissing = errors.New("publicpage: no such auction of this streamer")
	ErrRedactMissing  = errors.New("publicpage: no such redaction or participant of this streamer")
	ErrRedactExists   = errors.New("publicpage: the nickname is hidden already")
	ErrByAdmin        = errors.New("publicpage: an admin made this redaction")
)

// ConflictError: PUT public-settings with a version that is not the stored one.
type ConflictError struct{ Current int }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("publicpage: settings version conflict (current %d)", e.Current)
}

// Store is the SQL behind public_settings, auctions.public_hidden and public_redactions.
type Store struct {
	pool  *pgxpool.Pool
	newID func() string
}

// NewStore returns a Store on pool. newID makes row ids (UUIDv7 when nil).
func NewStore(pool *pgxpool.Pool, newID func() string) *Store {
	if newID == nil {
		newID = func() string { return uuid.Must(uuid.NewV7()).String() }
	}
	return &Store{pool: pool, newID: newID}
}

// handle returns the streamer's handle inside tx, or ErrHandleRequired.
func handle(ctx context.Context, q pgx.Tx, streamerID string) (string, error) {
	var h string
	err := q.QueryRow(ctx, `SELECT handle FROM streamers WHERE user_id = $1`, streamerID).Scan(&h)
	if db.IsNoRows(err) {
		return "", ErrHandleRequired
	}
	if err != nil {
		return "", fmt.Errorf("publicpage: load handle: %w", err)
	}
	return h, nil
}

// Settings returns the streamer's public settings, the defaults with version 0 when none are
// stored, and the handle. ErrHandleRequired for a user without a handle.
func (s *Store) Settings(ctx context.Context, streamerID string) (dto.PublicSettings, error) {
	out := dto.DefaultPublicSettings()
	var (
		h       string
		version *int
		p, n    *bool
		lt, ht  *bool
		prof    *bool
	)
	err := s.pool.QueryRow(ctx, `
		SELECT s.handle, ps.version, ps.private, ps.show_nicknames, ps.show_live_totals, ps.show_history_totals, ps.profanity_filter
		  FROM streamers s LEFT JOIN public_settings ps ON ps.streamer_id = s.user_id
		 WHERE s.user_id = $1`, streamerID).Scan(&h, &version, &p, &n, &lt, &ht, &prof)
	if db.IsNoRows(err) {
		return dto.PublicSettings{}, ErrHandleRequired
	}
	if err != nil {
		return dto.PublicSettings{}, fmt.Errorf("publicpage: load settings: %w", err)
	}
	if version != nil {
		out = dto.PublicSettings{Version: *version, Private: *p, ShowNicknames: *n, ShowLiveTotals: *lt,
			ShowHistoryTotals: *ht, ProfanityFilter: *prof}
	}
	return out, nil
}

// PutSettings stores in if in.Version is the stored version (0: none stored yet) and returns
// the stored settings with the next version and the handle. Errors: *ConflictError,
// ErrHandleRequired.
func (s *Store) PutSettings(ctx context.Context, streamerID string, in dto.PublicSettings) (dto.PublicSettings, string, error) {
	var h string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if h, err = handle(ctx, tx, streamerID); err != nil {
			return err
		}
		var version int
		if in.Version == 0 {
			err = tx.QueryRow(ctx, `
				INSERT INTO public_settings (streamer_id, version, private, show_nicknames, show_live_totals,
				                             show_history_totals, profanity_filter, updated_at)
				VALUES ($1, 1, $2, $3, $4, $5, $6, now())
				ON CONFLICT (streamer_id) DO NOTHING
				RETURNING version`, streamerID, in.Private, in.ShowNicknames, in.ShowLiveTotals,
				in.ShowHistoryTotals, in.ProfanityFilter).Scan(&version)
		} else {
			err = tx.QueryRow(ctx, `
				UPDATE public_settings SET version = version + 1, private = $3, show_nicknames = $4,
				       show_live_totals = $5, show_history_totals = $6, profanity_filter = $7, updated_at = now()
				 WHERE streamer_id = $1 AND version = $2
				RETURNING version`, streamerID, in.Version, in.Private, in.ShowNicknames, in.ShowLiveTotals,
				in.ShowHistoryTotals, in.ProfanityFilter).Scan(&version)
		}
		if db.IsNoRows(err) {
			var cur int
			if err := tx.QueryRow(ctx, `SELECT COALESCE((SELECT version FROM public_settings WHERE streamer_id = $1), 0)`,
				streamerID).Scan(&cur); err != nil {
				return fmt.Errorf("publicpage: current settings version: %w", err)
			}
			return &ConflictError{Current: cur}
		}
		if err != nil {
			return fmt.Errorf("publicpage: store settings: %w", err)
		}
		in.Version = version
		return cdn.Queue(ctx, tx, cdn.StreamerTag(h))
	})
	if err != nil {
		return dto.PublicSettings{}, "", err
	}
	return in, h, nil
}

// AuctionHidden reports whether the auction is hidden from the public page; false for an
// unknown auction. The caller has checked the user's access already.
func (s *Store) AuctionHidden(ctx context.Context, auctionID string) (bool, error) {
	var hidden bool
	err := s.pool.QueryRow(ctx, `SELECT public_hidden FROM auctions WHERE id = $1`, auctionID).Scan(&hidden)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("publicpage: auction hidden: %w", err)
	}
	return hidden, nil
}

// SetHidden hides or shows one of the streamer's auctions (live or ended) on the public page
// and returns the handle. ErrAuctionMissing when it is not the streamer's.
func (s *Store) SetHidden(ctx context.Context, streamerID, auctionID string, hidden bool) (string, error) {
	if _, err := uuid.Parse(auctionID); err != nil {
		return "", ErrAuctionMissing
	}
	var h string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if h, err = handle(ctx, tx, streamerID); err != nil {
			if errors.Is(err, ErrHandleRequired) {
				return ErrAuctionMissing // a user without a handle has no auctions
			}
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE auctions SET public_hidden = $3 WHERE id = $1 AND streamer_id = $2`,
			auctionID, streamerID, hidden)
		if err != nil {
			return fmt.Errorf("publicpage: set hidden: %w", err)
		}
		if tag.RowsAffected() == 0 {
			return ErrAuctionMissing
		}
		return cdn.Queue(ctx, tx, cdn.StreamerTag(h))
	})
	return h, err
}

// Redactions lists the streamer's hidden nicknames and lot names, newest first.
func (s *Store) Redactions(ctx context.Context, streamerID string) ([]dto.PublicRedaction, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id::text, r.kind, COALESCE(r.participant_id::text, ''), COALESCE(p.nickname, ''),
		       COALESCE(r.auction_id::text, ''), COALESCE(a.name, ''), COALESCE(hl.name, ''),
		       r.by_admin, r.created_at
		  FROM public_redactions r
		  LEFT JOIN participants p ON p.id = r.participant_id
		  LEFT JOIN auctions a ON a.id = r.auction_id
		  LEFT JOIN history_lots hl ON hl.auction_id = r.auction_id AND hl.lot_id = r.lot_id
		 WHERE r.streamer_id = $1
		 ORDER BY r.created_at DESC, r.id DESC
		 LIMIT 1000`, streamerID)
	if err != nil {
		return nil, fmt.Errorf("publicpage: list redactions: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (dto.PublicRedaction, error) {
		var r dto.PublicRedaction
		err := row.Scan(&r.ID, &r.Kind, &r.ParticipantID, &r.Nickname, &r.AuctionID, &r.AuctionName, &r.LotName,
			&r.ByAdmin, &r.CreatedAt)
		return r, err
	})
	if err != nil {
		return nil, fmt.Errorf("publicpage: list redactions: %w", err)
	}
	return out, nil
}

// HideParticipant hides a participant's nickname from every public page of the streamer.
// Errors: ErrHandleRequired, ErrRedactMissing (not a participant of this streamer),
// ErrRedactExists.
func (s *Store) HideParticipant(ctx context.Context, streamerID, userID, participantID string) (dto.PublicRedaction, string, error) {
	if _, err := uuid.Parse(participantID); err != nil {
		return dto.PublicRedaction{}, "", ErrRedactMissing
	}
	out := dto.PublicRedaction{ID: s.newID(), Kind: dto.RedactionParticipant, ParticipantID: participantID}
	var h string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if h, err = handle(ctx, tx, streamerID); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `
			INSERT INTO public_redactions (id, streamer_id, kind, participant_id, by_admin, created_by)
			SELECT $1, p.streamer_id, 'participant', p.id, false, $4
			  FROM participants p WHERE p.id = $3 AND p.streamer_id = $2
			RETURNING created_at, (SELECT nickname FROM participants WHERE id = $3)`,
			out.ID, streamerID, participantID, userID).Scan(&out.CreatedAt, &out.Nickname)
		switch {
		case db.IsNoRows(err):
			return ErrRedactMissing
		case db.IsUniqueViolation(err, "public_redactions_participant_key"):
			return ErrRedactExists
		case err != nil:
			return fmt.Errorf("publicpage: hide participant: %w", err)
		}
		return cdn.Queue(ctx, tx, cdn.StreamerTag(h))
	})
	if err != nil {
		return dto.PublicRedaction{}, "", err
	}
	return out, h, nil
}

// DeleteRedaction lifts one of the streamer's own redactions. Errors: ErrRedactMissing,
// ErrByAdmin (only an admin can lift it).
func (s *Store) DeleteRedaction(ctx context.Context, streamerID, id string) (string, error) {
	if _, err := uuid.Parse(id); err != nil {
		return "", ErrRedactMissing
	}
	var h string
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if h, err = handle(ctx, tx, streamerID); err != nil {
			if errors.Is(err, ErrHandleRequired) {
				return ErrRedactMissing
			}
			return err
		}
		var byAdmin bool
		err = tx.QueryRow(ctx, `SELECT by_admin FROM public_redactions WHERE id = $1 AND streamer_id = $2 FOR UPDATE`,
			id, streamerID).Scan(&byAdmin)
		if db.IsNoRows(err) {
			return ErrRedactMissing
		}
		if err != nil {
			return fmt.Errorf("publicpage: load redaction: %w", err)
		}
		if byAdmin {
			return ErrByAdmin
		}
		if _, err := tx.Exec(ctx, `DELETE FROM public_redactions WHERE id = $1`, id); err != nil {
			return fmt.Errorf("publicpage: delete redaction: %w", err)
		}
		return cdn.Queue(ctx, tx, cdn.StreamerTag(h))
	})
	return h, err
}
