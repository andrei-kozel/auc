// Package plan computes a user's entitlements (docs/architecture/m5-design.md §5.4, ADR-0012
// revised M5). Until billing arrives (M9) a plan comes from PLAN_DEFAULT and the admin's
// overrides (plan_overrides: grants and trials); M9 adds subscriptions to Input.
package plan

import (
	"cmp"
	"time"
)

// Plan is a plan name.
type Plan string

// Plans.
const (
	Free Plan = "free"
	Pro  Plan = "pro"
)

// Valid reports whether p is a known plan.
func (p Plan) Valid() bool { return p == Free || p == Pro }

// Override kinds (plan_overrides.kind) and entitlement sources.
const (
	KindGrant = "grant"
	KindTrial = "trial"

	SourceDefault = "default"
	SourceGrant   = KindGrant
	SourceTrial   = KindTrial
)

// Override is one plan_overrides row.
type Override struct {
	ID        string
	UserID    string
	Kind      string // grant | trial
	Plan      Plan
	StartsAt  time.Time
	ExpiresAt *time.Time // nil = no end
	Reason    string
	CreatedBy string // "" when the admin account is gone
	CreatedAt time.Time
	RevokedAt *time.Time
	RevokedBy string
}

// ActiveAt reports whether the override applies at now: not revoked, started, not expired.
func (o Override) ActiveAt(now time.Time) bool {
	return o.RevokedAt == nil && !o.StartsAt.After(now) && (o.ExpiresAt == nil || now.Before(*o.ExpiresAt))
}

// Entitlements are what a user's plan allows.
type Entitlements struct {
	Plan   Plan
	Source string     // default | grant | trial
	Until  *time.Time // the override's end; nil for the default or an open-ended override
	Since  *time.Time // the override's start; nil for the default
	// Dashboard: the streamer dashboard and viewer profiles (M5-05, M5-06).
	Dashboard bool
	// MaxModerators stays MAX_MODERATORS for every plan until M9 (m5-design §5.4).
	MaxModerators int
	// AI: AI checks of bids (M6), at most AIChecks of them per calendar month (UTC), or in
	// all during a trial.
	AI       bool
	AIChecks int
}

// Input is everything Compute needs. M9 adds the subscription.
type Input struct {
	Default       Plan
	Overrides     []Override
	Now           time.Time
	MaxModerators int // MAX_MODERATORS until M9
	AIChecksPro   int // AI_CHECKS_PRO
	AIChecksTrial int // AI_CHECKS_TRIAL
}

// Compute returns the entitlements: the newest active override wins (by created_at, then
// id); with none, the default plan. Pure.
func Compute(in Input) Entitlements {
	e := Entitlements{Plan: in.Default, Source: SourceDefault}
	var newest *Override
	for i := range in.Overrides {
		o := &in.Overrides[i]
		if !o.ActiveAt(in.Now) || !o.Plan.Valid() {
			continue
		}
		if newest == nil || cmp.Or(o.CreatedAt.Compare(newest.CreatedAt), cmp.Compare(o.ID, newest.ID)) > 0 {
			newest = o
		}
	}
	if newest != nil {
		e.Plan, e.Source = newest.Plan, newest.Kind
		since := newest.StartsAt
		e.Since = &since
		if newest.ExpiresAt != nil {
			until := *newest.ExpiresAt
			e.Until = &until
		}
	}
	if !e.Plan.Valid() {
		e.Plan = Free // an unset default never grants anything
	}
	e.Dashboard = e.Plan == Pro
	if e.Plan == Pro {
		e.AI, e.AIChecks = true, in.AIChecksPro
		if e.Source == SourceTrial {
			e.AIChecks = in.AIChecksTrial
		}
	}
	e.MaxModerators = in.MaxModerators
	return e
}
