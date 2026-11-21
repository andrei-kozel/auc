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

// CleanName collapses whitespace and validates a save name with the auction's text rules
// (no NUL, C0/C1 controls or bidi overrides, not invisible-only; m1-design §12).
func CleanName(raw string) (string, error) {
	name, err := auction.CleanText("save name", strings.Join(strings.Fields(raw), " "), MaxNameLength)
	if err != nil {
		return "", invalid("%s", domainMessage(err))
	}
	return name, nil
}

// maxTypeLength bounds SavedLot.Type, which a load ignores but the save stores.
const maxTypeLength = 50

// ValidateLots checks a table with exactly the rules lots.replace applies when it is loaded
// into an empty auction (auction.ValidateSavedLots), so a save that is accepted can be
// loaded: names and links by the domain's text and link rules, amounts up to MaxBids ×
// MaxBidAmount (a lot above MaxBidAmount loads as several bids). It returns the cleaned
// lots. Errors: *InvalidError, or the domain's *auction.Error (CodeInvalid, CodeLimit).
func ValidateLots(lots []auction.SavedLot, ent auction.Entitlements) ([]auction.SavedLot, error) {
	for i, l := range lots {
		// Type is stored, not loaded: it only has to be storable text.
		if l.Type != "" {
			if _, err := auction.CleanText(fmt.Sprintf("lot %d type", i+1), l.Type, maxTypeLength); err != nil {
				return nil, invalid("%s", domainMessage(err))
			}
		}
	}
	return auction.ValidateSavedLots(lots, ent)
}

func domainMessage(err error) string {
	var de *auction.Error
	if errors.As(err, &de) {
		return de.Msg
	}
	return err.Error()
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

// querier is a pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Get returns one of the streamer's saves with its lots.
func (s *Store) Get(ctx context.Context, streamerID, id string) (dto.Save, error) {
	if !validID(id) {
		return dto.Save{}, ErrNotFound
	}
	out, err := get(ctx, s.pool, streamerID, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return dto.Save{}, fmt.Errorf("saves: get: %w", err)
	}
	return out, err
}

func get(ctx context.Context, q querier, streamerID, id string) (dto.Save, error) {
	var raw []byte
	sum, err := scanSummary(q.QueryRow(ctx, `SELECT `+columns+`, lots FROM saves WHERE id = $1 AND streamer_id = $2`, id, streamerID), &raw)
	if db.IsNoRows(err) {
		return dto.Save{}, ErrNotFound
	}
	if err != nil {
		return dto.Save{}, err
	}
	out := dto.Save{SaveSummary: sum}
	if err := json.Unmarshal(raw, &out.Lots); err != nil {
		return dto.Save{}, fmt.Errorf("decode lots: %w", err)
	}
	if out.Lots == nil {
		out.Lots = []auction.SavedLot{}
	}
	return out, nil
}

// Create stores a new named save and returns it as written: it is read back inside the
// transaction, so a concurrent delete or overwrite cannot change the answer (M1 review L16).
func (s *Store) Create(ctx context.Context, streamerID, name string, c Content) (dto.Save, error) {
	newID := s.newID()
	var out dto.Save
	err := s.tx(ctx, streamerID, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM saves WHERE streamer_id = $1 AND kind = 'named'`, streamerID).Scan(&n); err != nil {
			return err
		}
		if n >= dto.MaxNamedSaves {
			return ErrLimit
		}
		lots, total := encode(c.Lots)
		if _, err := tx.Exec(ctx, `
			INSERT INTO saves (id, streamer_id, kind, name, auction_type, type_label, lots, lot_count, total)
			VALUES ($1, $2, 'named', $3, $4, $5, $6, $7, $8)`,
			newID, streamerID, name, c.AuctionType, c.TypeLabel, lots, len(c.Lots), total); err != nil {
			return err
		}
		var err error
		out, err = get(ctx, tx, streamerID, newID)
		return err
	})
	return out, err
}

// Overwrite replaces a named save's name and content; the old content goes to the safety
// slot in the same transaction, which also reads the result back (L16).
func (s *Store) Overwrite(ctx context.Context, streamerID, id, name string, c Content) (dto.Save, error) {
	if !validID(id) {
		return dto.Save{}, ErrNotFound
	}
	var out dto.Save
	err := s.tx(ctx, streamerID, func(tx pgx.Tx) error {
		if err := toSafety(ctx, tx, s.newID(), streamerID, id); err != nil {
			return err
		}
		lots, total := encode(c.Lots)
		if _, err := tx.Exec(ctx, `
			UPDATE saves SET name = $3, auction_type = $4, type_label = $5, lots = $6, lot_count = $7, total = $8, updated_at = now()
			 WHERE id = $1 AND streamer_id = $2`, id, streamerID, name, c.AuctionType, c.TypeLabel, lots, len(c.Lots), total); err != nil {
			return err
		}
		var err error
		out, err = get(ctx, tx, streamerID, id)
		return err
	})
	return out, err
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
