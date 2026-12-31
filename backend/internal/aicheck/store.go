// Package aicheck runs the AI checks of paid bids (docs/architecture/m6-design.md): the
// streamers' settings and rules, the job that turns a message into a title and a score, its
// caches and allowance. Package enrich talks to the AI providers, package auction decides what
// a result does to the bid.
package aicheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auction"
	"auc/backend/internal/catalog"
	"auc/backend/internal/enrich"
	"auc/backend/internal/platform/db"
)

// maxMinAmount is the largest minimum of points (inbox.amount's limit).
const maxMinAmount = 1_000_000_000

// Settings are a streamer's AI settings. Version 0 = never saved.
type Settings struct {
	Version    int
	On         bool
	Thresholds enrich.Thresholds
	MinAmount  int64
	AutoRefund bool
}

// RuleSet are a streamer's rules for one type. Version 0 = never saved; Hash "" = no rules.
type RuleSet struct {
	Version int
	Rules   []enrich.Rule
	Hash    string
}

// Errors of the stores.
var (
	// ErrNoStreamer: the user has no handle yet.
	ErrNoStreamer = errors.New("aicheck: not a streamer")
	// errNotReviewer: the user may not edit the streamer's rules.
	errNotReviewer = errors.New("aicheck: not allowed")
)

// InvalidError is a value the streamer has to correct.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// ConflictError: saved elsewhere meanwhile; Current is the stored version.
type ConflictError struct{ Current int }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("aicheck: version %d is stored", e.Current)
}

// Store is the SQL behind ai_settings and ai_rules.
type Store struct{ pool *pgxpool.Pool }

// NewStore returns a Store on pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Settings returns the streamer's settings, or the defaults (off).
func (s *Store) Settings(ctx context.Context, streamerID string) (Settings, error) {
	out := Settings{Thresholds: enrich.DefaultThresholds}
	err := s.pool.QueryRow(ctx, `SELECT version, enabled, add_from, reject_up_to, min_amount, auto_refund
		FROM ai_settings WHERE streamer_id = $1`, streamerID).
		Scan(&out.Version, &out.On, &out.Thresholds.AddFrom, &out.Thresholds.RejectUpTo, &out.MinAmount, &out.AutoRefund)
	if err != nil && !db.IsNoRows(err) {
		return Settings{}, fmt.Errorf("aicheck: read settings: %w", err)
	}
	return out, nil
}

// PutSettings stores in if in.Version is the stored version, and returns it with the next one.
func (s *Store) PutSettings(ctx context.Context, streamerID string, in Settings) (Settings, error) {
	if !in.Thresholds.Valid() {
		return Settings{}, &InvalidError{"the scores must be 1 ≤ rejectUpTo < addFrom ≤ 10"}
	}
	if in.MinAmount < 0 || in.MinAmount > maxMinAmount {
		return Settings{}, &InvalidError{fmt.Sprintf("minAmount must be 0 to %d", maxMinAmount)}
	}
	args := []any{streamerID, in.On, in.Thresholds.AddFrom, in.Thresholds.RejectUpTo, in.MinAmount, in.AutoRefund}
	q := `INSERT INTO ai_settings (streamer_id, version, enabled, add_from, reject_up_to, min_amount, auto_refund)
		SELECT user_id, 1, $2, $3, $4, $5, $6 FROM streamers WHERE user_id = $1
		ON CONFLICT (streamer_id) DO NOTHING RETURNING version`
	if in.Version != 0 {
		q = `UPDATE ai_settings SET version = version + 1, enabled = $2, add_from = $3, reject_up_to = $4,
			min_amount = $5, auto_refund = $6, updated_at = now()
			WHERE streamer_id = $1 AND version = $7 RETURNING version`
		args = append(args, in.Version)
	}
	v, err := s.save(ctx, q, args, `SELECT version FROM ai_settings WHERE streamer_id = $1`, streamerID)
	in.Version = v
	return in, err
}

// save runs a versioned write that returns the new version. When it changed nothing, current
// (with its arguments, the streamer first) tells a conflict from a missing streamer.
func (s *Store) save(ctx context.Context, write string, args []any, current string, key ...any) (int, error) {
	var v int
	err := s.pool.QueryRow(ctx, write, args...).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !db.IsNoRows(err) {
		return 0, fmt.Errorf("aicheck: save: %w", err)
	}
	if err := s.pool.QueryRow(ctx, current, key...).Scan(&v); err != nil && !db.IsNoRows(err) {
		return 0, fmt.Errorf("aicheck: save: %w", err)
	}
	if v == 0 {
		var streamer bool
		if err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM streamers WHERE user_id = $1)`, key[0]).Scan(&streamer); err != nil {
			return 0, fmt.Errorf("aicheck: save: %w", err)
		}
		if !streamer {
			return 0, ErrNoStreamer
		}
	}
	return 0, &ConflictError{Current: v}
}

// storedRule is a rule in ai_rules.rules.
type storedRule struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Hard   bool   `json:"hard,omitempty"`
	Weight int    `json:"weight,omitempty"`
}

// Rules returns the streamer's rules for a type.
func (s *Store) Rules(ctx context.Context, streamerID string, kind catalog.Kind) (RuleSet, error) {
	var (
		out RuleSet
		raw []byte
	)
	err := s.pool.QueryRow(ctx, `SELECT version, rules, hash FROM ai_rules WHERE streamer_id = $1 AND kind = $2`,
		streamerID, string(kind)).Scan(&out.Version, &raw, &out.Hash)
	if db.IsNoRows(err) {
		return RuleSet{}, nil
	}
	if err != nil {
		return RuleSet{}, fmt.Errorf("aicheck: read rules: %w", err)
	}
	var stored []storedRule
	if err := json.Unmarshal(raw, &stored); err != nil {
		return RuleSet{}, fmt.Errorf("aicheck: read rules: %w", err)
	}
	for _, r := range stored {
		out.Rules = append(out.Rules, enrich.Rule(r))
	}
	return out, nil
}

var ruleIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)

// PutRules stores the rules for a type if in.Version is the stored version, and returns them
// with the next version and their hash.
func (s *Store) PutRules(ctx context.Context, streamerID string, kind catalog.Kind, in RuleSet) (RuleSet, error) {
	stored := make([]storedRule, len(in.Rules))
	rules := make([]enrich.Rule, len(in.Rules))
	for i, r := range in.Rules {
		if !ruleIDPattern.MatchString(r.ID) {
			return RuleSet{}, &InvalidError{fmt.Sprintf("rule %d has no usable id", i+1)}
		}
		text, err := auction.CleanText(fmt.Sprintf("rule %d", i+1), r.Text, enrich.MaxRuleLength)
		if err != nil {
			var de *auction.Error
			if errors.As(err, &de) {
				return RuleSet{}, &InvalidError{de.Msg}
			}
			return RuleSet{}, err
		}
		r.Text = text
		if r.Hard {
			r.Weight = 0
		}
		rules[i], stored[i] = r, storedRule(r)
	}
	if err := enrich.ValidateRules(rules); err != nil {
		return RuleSet{}, &InvalidError{err.Error()}
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		return RuleSet{}, err
	}
	hash := hashRules(kind, stored)
	args := []any{streamerID, string(kind), raw, hash}
	q := `INSERT INTO ai_rules (streamer_id, kind, version, rules, hash)
		SELECT user_id, $2, 1, $3, $4 FROM streamers WHERE user_id = $1
		ON CONFLICT (streamer_id, kind) DO NOTHING RETURNING version`
	if in.Version != 0 {
		q = `UPDATE ai_rules SET version = version + 1, rules = $3, hash = $4, updated_at = now()
			WHERE streamer_id = $1 AND kind = $2 AND version = $5 RETURNING version`
		args = append(args, in.Version)
	}
	v, err := s.save(ctx, q, args, `SELECT version FROM ai_rules WHERE streamer_id = $1 AND kind = $2`, streamerID, string(kind))
	if err != nil {
		return RuleSet{}, err
	}
	return RuleSet{Version: v, Rules: rules, Hash: hash}, nil
}

// hashRules names a set of rules by its content, so equal rules of two streamers share the
// cached verdicts. "" = no rules.
func hashRules(kind catalog.Kind, rules []storedRule) string {
	if len(rules) == 0 {
		return ""
	}
	raw, err := json.Marshal(rules)
	if err != nil {
		panic(err) // plain strings and numbers
	}
	sum := sha256.Sum256(append([]byte(string(kind)+"\x00"), raw...))
	return hex.EncodeToString(sum[:16])
}

// addSpend books the cost of a provider call for the day, the streamer's period and the check.
func (s *Store) addSpend(ctx context.Context, c checkRow, p period, u enrich.Usage) error {
	return db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		b := &pgx.Batch{}
		b.Queue(`INSERT INTO ai_spend AS s (day, cost_micros) VALUES ($1, $2)
			ON CONFLICT (day) DO UPDATE SET cost_micros = s.cost_micros + excluded.cost_micros`, p.day, u.CostMicros)
		b.Queue(`INSERT INTO ai_usage AS u (streamer_id, period_start, cost_micros) VALUES ($1, $2, $3)
			ON CONFLICT (streamer_id, period_start) DO UPDATE SET cost_micros = u.cost_micros + excluded.cost_micros`,
			c.streamerID, p.start, u.CostMicros)
		b.Queue(`UPDATE ai_checks SET provider = $3, model = $4, input_tokens = input_tokens + $5,
			output_tokens = output_tokens + $6, cost_micros = cost_micros + $7 WHERE inbox_id = $1 AND run = $2`,
			c.inboxID, c.run, u.Provider, u.Model, u.InputTokens, u.OutputTokens, u.CostMicros)
		return tx.SendBatch(ctx, b).Close()
	})
}
