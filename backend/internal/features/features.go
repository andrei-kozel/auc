// Package features holds the operator's switches: parts of the product turned on or off for
// everyone from the admin area or the server CLI, without a deploy. A switch that was never
// changed is off.
package features

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Names (app_features.name; also dto.Feature*).
const (
	AI           = "ai"           // AI checks
	AIAutoRefund = "aiAutoRefund" // automatic refunds by AI
)

// Names lists every switch in the order the admin area shows them.
var Names = []string{AI, AIAutoRefund}

// ErrUnknown: no switch has that name.
var ErrUnknown = errors.New("features: unknown switch")

// Switch is the state of one switch.
type Switch struct {
	Name      string
	On        bool
	ChangedAt *time.Time // nil = never changed
	ChangedBy string     // user id; "" = never changed, or by the server CLI
}

// cacheTTL bounds how late a change made in another process is seen here. Forget makes a
// change of this process visible at once.
const cacheTTL = 5 * time.Second

// Store reads and writes the switches.
type Store struct {
	pool *pgxpool.Pool

	mu     sync.Mutex
	on     map[string]bool
	readAt time.Time
	gen    uint64 // bumped by Forget, so a racing read does not store the old state
}

// NewStore returns a Store on pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// On reports whether the switch is on. It fails closed: with an error the answer is false.
func (s *Store) On(ctx context.Context, name string) (bool, error) {
	s.mu.Lock()
	if s.on != nil && time.Since(s.readAt) < cacheTTL {
		defer s.mu.Unlock()
		return s.on[name], nil
	}
	gen, now := s.gen, time.Now()
	s.mu.Unlock()
	list, err := s.List(ctx)
	if err != nil {
		return false, err
	}
	on := make(map[string]bool, len(list))
	for _, f := range list {
		on[f.Name] = f.On
	}
	s.mu.Lock()
	if s.gen == gen {
		s.on, s.readAt = on, now
	}
	s.mu.Unlock()
	return on[name], nil
}

// List returns every switch, past the cache.
func (s *Store) List(ctx context.Context) ([]Switch, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, enabled, changed_at, coalesce(changed_by::text, '') FROM app_features`)
	if err != nil {
		return nil, fmt.Errorf("features: %w", err)
	}
	stored := map[string]Switch{}
	var f Switch
	if _, err := pgx.ForEachRow(rows, []any{&f.Name, &f.On, &f.ChangedAt, &f.ChangedBy}, func() error {
		stored[f.Name] = f
		f.ChangedAt = nil // the next row must not share the pointer
		return nil
	}); err != nil {
		return nil, fmt.Errorf("features: %w", err)
	}
	out := make([]Switch, len(Names))
	for i, name := range Names {
		out[i] = stored[name]
		out[i].Name = name
	}
	return out, nil
}

// Set stores a switch in tx and reports whether that changed it; userID "" is the server CLI.
// Call Forget after the commit.
func Set(ctx context.Context, tx pgx.Tx, name string, on bool, userID string) (changed bool, err error) {
	known := false
	for _, n := range Names {
		known = known || n == name
	}
	if !known {
		return false, ErrUnknown
	}
	var by *string
	if userID != "" {
		by = &userID
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO app_features AS f (name, enabled, changed_by) VALUES ($1, $2, $3)
		ON CONFLICT (name) DO UPDATE SET enabled = $2, changed_by = $3, changed_at = now() WHERE f.enabled <> $2`,
		name, on, by)
	if err != nil {
		return false, fmt.Errorf("features: set %s: %w", name, err)
	}
	return tag.RowsAffected() > 0, nil
}

// Forget drops the cached state after a change.
func (s *Store) Forget() {
	s.mu.Lock()
	s.on = nil
	s.gen++
	s.mu.Unlock()
}
