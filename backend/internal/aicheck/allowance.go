package aicheck

import (
	"context"
	"fmt"
	"time"

	"auc/backend/internal/billing/plan"
	"auc/backend/internal/platform/db"
)

// period is what an allowance counts in: a calendar month (UTC), or a whole trial.
type period struct {
	start  time.Time
	resets *time.Time // nil: a trial's checks are for good
	day    time.Time  // today (UTC), for the daily cap
}

func periodOf(e plan.Entitlements, now time.Time) period {
	now = now.UTC()
	p := period{day: now.Truncate(24 * time.Hour)}
	if e.Source == plan.SourceTrial && e.Since != nil {
		p.start = e.Since.UTC()
		return p
	}
	p.start = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	next := p.start.AddDate(0, 1, 0)
	p.resets = &next
	return p
}

// used returns how many checks of the period are used.
func (s *Store) used(ctx context.Context, streamerID string, p period) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT checks FROM ai_usage WHERE streamer_id = $1 AND period_start = $2`, streamerID, p.start).Scan(&n)
	if err != nil && !db.IsNoRows(err) {
		return 0, fmt.Errorf("aicheck: read usage: %w", err)
	}
	return n, nil
}

// SpentToday returns what all checks cost today, in millionths of a US dollar.
func (s *Store) SpentToday(ctx context.Context, now time.Time) (int64, error) {
	var n int64
	err := s.pool.QueryRow(ctx, `SELECT cost_micros FROM ai_spend WHERE day = $1`, now.UTC().Truncate(24*time.Hour)).Scan(&n)
	if err != nil && !db.IsNoRows(err) {
		return 0, fmt.Errorf("aicheck: read spending: %w", err)
	}
	return n, nil
}

// reserve takes one check out of the allowance; false = none is left, or today's budget for
// everyone is spent. Checks that run at the same moment can pass the cap by what they cost.
func (s *Store) reserve(ctx context.Context, streamerID string, p period, limit int, capMicros int64) (bool, error) {
	if limit <= 0 {
		return false, nil
	}
	spent, err := s.SpentToday(ctx, p.day)
	if err != nil || spent >= capMicros {
		return false, err
	}
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO ai_usage AS u (streamer_id, period_start, checks) VALUES ($1, $2, 1)
		ON CONFLICT (streamer_id, period_start) DO UPDATE SET checks = u.checks + 1 WHERE u.checks < $3`,
		streamerID, p.start, limit)
	if err != nil {
		return false, fmt.Errorf("aicheck: reserve a check: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// release gives a reserved check back: no provider answered.
func (s *Store) release(ctx context.Context, streamerID string, p period) error {
	_, err := s.pool.Exec(ctx, `UPDATE ai_usage SET checks = checks - 1 WHERE streamer_id = $1 AND period_start = $2 AND checks > 0`,
		streamerID, p.start)
	if err != nil {
		return fmt.Errorf("aicheck: release a check: %w", err)
	}
	return nil
}
