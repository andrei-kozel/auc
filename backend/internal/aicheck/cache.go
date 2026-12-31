package aicheck

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"auc/backend/internal/catalog"
	"auc/backend/internal/enrich"
	"auc/backend/internal/platform/db"
)

const (
	cacheTTL = 30 * 24 * time.Hour
	// nothingTTL: a message in which the model recognised nothing. Short, because the next
	// answer may be better.
	nothingTTL = time.Hour
)

// messageHash is the key of a cleaned message. The message itself is never stored.
func messageHash(clean string) []byte {
	sum := sha256.Sum256([]byte(strings.ToLower(clean)))
	return sum[:]
}

// identified returns the titles an earlier check found for the message.
func (s *Store) identified(ctx context.Context, hash []byte, kind catalog.Kind) (ids []string, sure, ok bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT item_ids, sure FROM ai_identify_cache WHERE hash = $1 AND kind = $2 AND expires_at > now()`,
		hash, string(kind)).Scan(&ids, &sure)
	if db.IsNoRows(err) {
		return nil, false, false, nil
	}
	if err != nil {
		return nil, false, false, fmt.Errorf("aicheck: identify cache: %w", err)
	}
	return ids, sure, true, nil
}

func (s *Store) saveIdentified(ctx context.Context, hash []byte, kind catalog.Kind, ids []string, sure bool) error {
	ttl := cacheTTL
	if len(ids) == 0 {
		ids, ttl = []string{}, nothingTTL
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ai_identify_cache (hash, kind, item_ids, sure, expires_at) VALUES ($1, $2, $3, $4, now() + $5::interval)
		ON CONFLICT (hash, kind) DO UPDATE SET item_ids = excluded.item_ids, sure = excluded.sure, expires_at = excluded.expires_at`,
		hash, string(kind), ids, sure, ttl)
	if err != nil {
		return fmt.Errorf("aicheck: identify cache: %w", err)
	}
	return nil
}

// storedVerdict is a verdict in ai_score_cache.verdicts.
type storedVerdict struct {
	RuleID  string        `json:"ruleId"`
	Result  enrich.Result `json:"result"`
	FactKey string        `json:"factKey,omitempty"`
	Value   string        `json:"value,omitempty"`
}

// verdicts returns the cached verdicts of the rules about item, unless the item changed.
func (s *Store) verdicts(ctx context.Context, rulesHash string, item catalog.Item) ([]enrich.Verdict, bool, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT verdicts FROM ai_score_cache
		WHERE rules_hash = $1 AND item_id = $2 AND item_updated_at = $3 AND expires_at > now()`, rulesHash, item.ID, item.UpdatedAt).Scan(&raw)
	if db.IsNoRows(err) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("aicheck: score cache: %w", err)
	}
	var stored []storedVerdict
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, false, fmt.Errorf("aicheck: score cache: %w", err)
	}
	out := make([]enrich.Verdict, len(stored))
	for i, v := range stored {
		out[i] = enrich.Verdict(v)
	}
	return out, true, nil
}

func (s *Store) saveVerdicts(ctx context.Context, rulesHash string, item catalog.Item, verdicts []enrich.Verdict) error {
	stored := make([]storedVerdict, len(verdicts))
	for i, v := range verdicts {
		stored[i] = storedVerdict(v)
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	// The title can have left the catalogue meanwhile: then there is nothing to keep.
	_, err = s.pool.Exec(ctx, `
		INSERT INTO ai_score_cache (rules_hash, item_id, item_updated_at, verdicts, expires_at)
		SELECT $1, id, $3, $4, now() + $5::interval FROM catalog_items WHERE id = $2
		ON CONFLICT (rules_hash, item_id) DO UPDATE SET item_updated_at = excluded.item_updated_at,
			verdicts = excluded.verdicts, expires_at = excluded.expires_at`,
		rulesHash, item.ID, item.UpdatedAt, raw, cacheTTL)
	if err != nil {
		return fmt.Errorf("aicheck: score cache: %w", err)
	}
	return nil
}
