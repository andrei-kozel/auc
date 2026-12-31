package dashboard

import (
	"context"

	"auc/backend/internal/config"
)

// Plans says whether a streamer's plan includes the dashboard and viewer profiles
// (m5-design §5.1, §5.4: Entitlements(streamer).Dashboard). The handlers depend on this
// narrow interface only; app.go passes the entitlements of internal/billing/plan.
type Plans interface {
	Dashboard(ctx context.Context, streamerID string) (bool, error)
}

// PlansFunc adapts a function to Plans.
type PlansFunc func(ctx context.Context, streamerID string) (bool, error)

// Dashboard calls f.
func (f PlansFunc) Dashboard(ctx context.Context, streamerID string) (bool, error) {
	return f(ctx, streamerID)
}

// DefaultPlan gives every streamer the same plan, without admin overrides (tests). Pro
// includes the dashboard (PD5-5).
type DefaultPlan string

// Dashboard reports whether the default plan is pro.
func (p DefaultPlan) Dashboard(context.Context, string) (bool, error) {
	return string(p) == config.PlanPro, nil
}
