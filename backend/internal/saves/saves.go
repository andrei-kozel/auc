// Package saves stores lot tables: named saves the streamer manages, the autosave slot the
// engine writes, and the safety slot that keeps the previous content of an overwritten or
// deleted named save (docs/architecture/m1-design.md §8.2). A save holds names and totals
// only — no bid records and no nicknames — so it holds no viewer data.
package saves

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db"
)

// MaxNameLength is the longest save name, in characters.
const MaxNameLength = 100

// Errors returned by the store.
var (
	ErrNotFound       = errors.New("saves: not found")
	ErrNameTaken      = errors.New("saves: name taken")
	ErrReadonly       = errors.New("saves: autosave and safety slots are read-only")
	ErrLimit          = errors.New("saves: too many named saves")
	ErrHandleRequired = errors.New("saves: the user has no handle yet")
)

// InvalidError is a rejected save; Msg says why.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return "saves: " + e.Msg }

func invalid(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// Content is what a save holds besides its name.
type Content struct {
	AuctionType, TypeLabel string
	Lots                   []auction.SavedLot
}

// CleanName trims and validates a save name.
func CleanName(raw string) (string, error) {
	name := strings.Join(strings.Fields(raw), " ")
	if n := utf8.RuneCountInString(name); n == 0 || n > MaxNameLength || !utf8.ValidString(name) {
		return "", invalid("name must be 1 to %d characters", MaxNameLength)
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", invalid("name contains control characters")
	}
	return name, nil
}

// ValidateLots checks an imported table against the bounds lots.replace applies on load, so
// a save that is accepted can be loaded (m1-design §2.5). Names are trimmed in place.
func ValidateLots(lots []auction.SavedLot, maxLots int) error {
	if len(lots) == 0 {
		return invalid("a save needs at least one lot")
	}
	if len(lots) > maxLots {
		return invalid("a save holds at most %d lots", maxLots)
	}
	var lockSum int
	for i := range lots {
		l := &lots[i]
		l.Name = strings.TrimSpace(l.Name)
		if n := utf8.RuneCountInString(l.Name); n == 0 || n > auction.MaxLotNameLength || !utf8.ValidString(l.Name) {
			return invalid("lots[%d].name must be 1 to %d characters", i, auction.MaxLotNameLength)
		}
		if l.Amount < 0 || l.Amount > auction.MaxBidAmount {
			return invalid("lots[%d].amount must be between 0 and %d", i, auction.MaxBidAmount)
		}
		if len(l.Type) > 50 {
			return invalid("lots[%d].type is too long", i)
		}
		if len(l.Links) > auction.MaxLinksPerLot {
			return invalid("lots[%d] has more than %d links", i, auction.MaxLinksPerLot)
		}
		for j, link := range l.Links {
			if link.Kind == "" || link.URL == "" || len(link.URL) > auction.MaxLinkURLLen || len(link.Kind) > 50 {
				return invalid("lots[%d].links[%d] is invalid", i, j)
			}
		}
		if l.LockedBP != nil {
			if *l.LockedBP < 1 || *l.LockedBP >= auction.MaxBP {
				return invalid("lots[%d].lockedBp must be between 1 and %d", i, auction.MaxBP-1)
			}
			lockSum += *l.LockedBP
		}
	}
	if lockSum >= auction.MaxBP {
		return invalid("locked lots add up to 100 %% or more")
	}
	return nil
}

// Store is the SQL behind saves.
type Store struct {
	pool  *pgxpool.Pool
	newID func() string
}

// NewStore returns a Store on pool; newID makes row ids (UUIDv7).
func NewStore(pool *pgxpool.Pool, newID func() string) *Store {
	return &Store{pool: pool, newID: newID}
}

const columns = `id::text, kind, name, auction_type, type_label, lot_count, total, created_at, updated_at`

func scanSummary(row pgx.Row, extra ...any) (dto.SaveSummary, error) {
	var s dto.SaveSummary
	dest := append([]any{&s.ID, &s.Kind, &s.Name, &s.AuctionType, &s.TypeLabel, &s.LotCount, &s.Total, &s.CreatedAt, &s.UpdatedAt}, extra...)
	err := row.Scan(dest...)
	return s, err
}

// List returns every save of the streamer: named saves by name, then the slots.
func (s *Store) List(ctx context.Context, streamerID string) (dto.SaveList, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+columns+` FROM saves WHERE streamer_id = $1
		ORDER BY kind <> 'named', lower(name), kind`, streamerID)
	if err != nil {
		return dto.SaveList{}, fmt.Errorf("saves: list: %w", err)
	}
	defer rows.Close()
	out := dto.SaveList{Items: []dto.SaveSummary{}}
	for rows.Next() {
		sum, err := scanSummary(rows)
		if err != nil {
			return dto.SaveList{}, fmt.Errorf("saves: list: %w", err)
		}
		out.Items = append(out.Items, sum)
	}
	if err := rows.Err(); err != nil {
		return dto.SaveList{}, fmt.Errorf("saves: list: %w", err)
	}
	return out, nil
}

// Get returns one of the streamer's saves with its lots.
func (s *Store) Get(ctx context.Context, streamerID, id string) (dto.Save, error) {
	if !validID(id) {
		return dto.Save{}, ErrNotFound
	}
	var raw []byte
	sum, err := scanSummary(s.pool.QueryRow(ctx, `SELECT `+columns+`, lots FROM saves WHERE id = $1 AND streamer_id = $2`, id, streamerID), &raw)
	if db.IsNoRows(err) {
		return dto.Save{}, ErrNotFound
	}
	if err != nil {
		return dto.Save{}, fmt.Errorf("saves: get: %w", err)
	}
	out := dto.Save{SaveSummary: sum}
	if err := json.Unmarshal(raw, &out.Lots); err != nil {
		return dto.Save{}, fmt.Errorf("saves: decode lots: %w", err)
	}
	if out.Lots == nil {
		out.Lots = []auction.SavedLot{}
	}
	return out, nil
}

// Create stores a new named save.
func (s *Store) Create(ctx context.Context, streamerID, name string, c Content) (dto.Save, error) {
	newID := s.newID()
	var id string
	err := s.tx(ctx, streamerID, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM saves WHERE streamer_id = $1 AND kind = 'named'`, streamerID).Scan(&n); err != nil {
			return err
		}
		if n >= dto.MaxNamedSaves {
			return ErrLimit
		}
		lots, total := encode(c.Lots)
		return tx.QueryRow(ctx, `
			INSERT INTO saves (id, streamer_id, kind, name, auction_type, type_label, lots, lot_count, total)
			VALUES ($1, $2, 'named', $3, $4, $5, $6, $7, $8) RETURNING id::text`,
			newID, streamerID, name, c.AuctionType, c.TypeLabel, lots, len(c.Lots), total).Scan(&id)
	})
	if err != nil {
		return dto.Save{}, err
	}
	return s.Get(ctx, streamerID, id)
}

// Overwrite replaces a named save's name and content; the old content goes to the safety
// slot in the same transaction.
func (s *Store) Overwrite(ctx context.Context, streamerID, id, name string, c Content) (dto.Save, error) {
	if !validID(id) {
		return dto.Save{}, ErrNotFound
	}
	err := s.tx(ctx, streamerID, func(tx pgx.Tx) error {
		if err := toSafety(ctx, tx, s.newID(), streamerID, id); err != nil {
			return err
		}
		lots, total := encode(c.Lots)
		_, err := tx.Exec(ctx, `
			UPDATE saves SET name = $3, auction_type = $4, type_label = $5, lots = $6, lot_count = $7, total = $8, updated_at = now()
			 WHERE id = $1 AND streamer_id = $2`, id, streamerID, name, c.AuctionType, c.TypeLabel, lots, len(c.Lots), total)
		return err
	})
	if err != nil {
		return dto.Save{}, err
	}
	return s.Get(ctx, streamerID, id)
}

// Delete removes a named save; its content goes to the safety slot.
func (s *Store) Delete(ctx context.Context, streamerID, id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	return s.tx(ctx, streamerID, func(tx pgx.Tx) error {
		if err := toSafety(ctx, tx, s.newID(), streamerID, id); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM saves WHERE id = $1 AND streamer_id = $2`, id, streamerID)
		return err
	})
}

// toSafety copies a named save into the safety slot; ErrNotFound / ErrReadonly otherwise.
func toSafety(ctx context.Context, tx pgx.Tx, safetyID, streamerID, id string) error {
	var kind string
	err := tx.QueryRow(ctx, `SELECT kind FROM saves WHERE id = $1 AND streamer_id = $2 FOR UPDATE`, id, streamerID).Scan(&kind)
	if db.IsNoRows(err) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if kind != dto.SaveKindNamed {
		return ErrReadonly
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO saves (id, streamer_id, kind, name, auction_type, type_label, lots, lot_count, total)
		SELECT $2, streamer_id, 'safety', name, auction_type, type_label, lots, lot_count, total
		  FROM saves WHERE id = $1
		ON CONFLICT (streamer_id, kind) WHERE kind <> 'named' DO UPDATE
		   SET name = EXCLUDED.name, auction_type = EXCLUDED.auction_type, type_label = EXCLUDED.type_label,
		       lots = EXCLUDED.lots, lot_count = EXCLUDED.lot_count, total = EXCLUDED.total, updated_at = now()`, id, safetyID)
	return err
}

// tx runs fn serialised per streamer, and maps constraint errors.
func (s *Store) tx(ctx context.Context, streamerID string, fn func(pgx.Tx) error) error {
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var ok bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)`, streamerID).Scan(&ok); err != nil {
			return err
		}
		if !ok {
			return ErrHandleRequired
		}
		// One writer per streamer at a time, so the named-save count cannot race.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('saves:' || $1::text, 0))`, streamerID); err != nil {
			return err
		}
		return fn(tx)
	})
	switch {
	case db.IsUniqueViolation(err, "saves_named_name_key"):
		return ErrNameTaken
	case err == nil, errors.Is(err, ErrNotFound), errors.Is(err, ErrReadonly), errors.Is(err, ErrLimit), errors.Is(err, ErrHandleRequired):
		return err
	}
	return fmt.Errorf("saves: write: %w", err)
}

func encode(lots []auction.SavedLot) ([]byte, int64) {
	var total int64
	for _, l := range lots {
		total += l.Amount
	}
	raw, err := json.Marshal(lots)
	if err != nil {
		panic(err) // plain structs always marshal
	}
	return raw, total
}

func validID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i, c := range id {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case !strings.ContainsRune("0123456789abcdefABCDEF", c):
			return false
		}
	}
	return true
}
