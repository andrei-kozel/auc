package plan

import (
	"testing"
	"time"
)

func TestCompute(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	at := func(d time.Duration) time.Time { return now.Add(d) }
	ptr := func(t time.Time) *time.Time { return &t }
	o := func(id, kind string, p Plan, created, starts time.Time, expires, revoked *time.Time) Override {
		return Override{ID: id, Kind: kind, Plan: p, CreatedAt: created, StartsAt: starts, ExpiresAt: expires, RevokedAt: revoked}
	}
	tests := []struct {
		name       string
		def        Plan
		overrides  []Override
		wantPlan   Plan
		wantSource string
		wantUntil  *time.Time
	}{
		{"default pro", Pro, nil, Pro, SourceDefault, nil},
		{"default free", Free, nil, Free, SourceDefault, nil},
		{"unset default is free", "", nil, Free, SourceDefault, nil},
		{"open grant", Free, []Override{o("a", KindGrant, Pro, at(-time.Hour), at(-time.Hour), nil, nil)}, Pro, SourceGrant, nil},
		{"trial until", Free, []Override{o("a", KindTrial, Pro, at(-time.Hour), at(-time.Hour), ptr(at(time.Hour)), nil)}, Pro, SourceTrial, ptr(at(time.Hour))},
		{"expired trial", Free, []Override{o("a", KindTrial, Pro, at(-2*time.Hour), at(-2*time.Hour), ptr(at(-time.Hour)), nil)}, Free, SourceDefault, nil},
		{"expires exactly now", Free, []Override{o("a", KindTrial, Pro, at(-2*time.Hour), at(-2*time.Hour), ptr(now), nil)}, Free, SourceDefault, nil},
		{"starts exactly now", Free, []Override{o("a", KindGrant, Pro, now, now, nil, nil)}, Pro, SourceGrant, nil},
		{"not started", Free, []Override{o("a", KindGrant, Pro, at(-time.Hour), at(time.Hour), nil, nil)}, Free, SourceDefault, nil},
		{"revoked", Free, []Override{o("a", KindGrant, Pro, at(-time.Hour), at(-time.Hour), nil, ptr(at(-time.Minute)))}, Free, SourceDefault, nil},
		{"grant free beats default pro", Pro, []Override{o("a", KindGrant, Free, at(-time.Hour), at(-time.Hour), nil, nil)}, Free, SourceGrant, nil},
		{"newest wins", Free, []Override{
			o("a", KindGrant, Pro, at(-2*time.Hour), at(-2*time.Hour), nil, nil),
			o("b", KindGrant, Free, at(-time.Hour), at(-time.Hour), nil, nil),
		}, Free, SourceGrant, nil},
		{"newest wins whatever the order", Free, []Override{
			o("b", KindTrial, Pro, at(-time.Hour), at(-time.Hour), ptr(at(48*time.Hour)), nil),
			o("a", KindTrial, Pro, at(-2*time.Hour), at(-2*time.Hour), ptr(at(24*time.Hour)), nil),
		}, Pro, SourceTrial, ptr(at(48 * time.Hour))},
		{"newest inactive falls back to older", Free, []Override{
			o("a", KindGrant, Pro, at(-2*time.Hour), at(-2*time.Hour), nil, nil),
			o("b", KindTrial, Pro, at(-time.Hour), at(-time.Hour), ptr(at(-time.Minute)), nil),
		}, Pro, SourceGrant, nil},
		{"same instant: higher id", Free, []Override{
			o("b", KindGrant, Free, now, now, nil, nil),
			o("c", KindGrant, Pro, now, now, nil, nil),
			o("a", KindGrant, Free, now, now, nil, nil),
		}, Pro, SourceGrant, nil},
		{"unknown plan ignored", Pro, []Override{o("a", KindGrant, "gold", at(-time.Hour), at(-time.Hour), nil, nil)}, Pro, SourceDefault, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := Compute(Input{Default: tt.def, Overrides: tt.overrides, Now: now, MaxModerators: 7})
			if e.Plan != tt.wantPlan || e.Source != tt.wantSource {
				t.Fatalf("got %s/%s, want %s/%s", e.Plan, e.Source, tt.wantPlan, tt.wantSource)
			}
			if (e.Until == nil) != (tt.wantUntil == nil) || (e.Until != nil && !e.Until.Equal(*tt.wantUntil)) {
				t.Fatalf("until %v, want %v", e.Until, tt.wantUntil)
			}
			if e.Dashboard != (e.Plan == Pro) {
				t.Fatalf("dashboard %v for %s", e.Dashboard, e.Plan)
			}
			if e.MaxModerators != 7 {
				t.Fatalf("max moderators %d", e.MaxModerators)
			}
		})
	}
}

func TestNewOverrideValidate(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Hour), now.Add(-time.Hour)
	long := make([]rune, 501)
	for i := range long {
		long[i] = 'я'
	}
	tests := []struct {
		name string
		n    NewOverride
		ok   bool
	}{
		{"grant open", NewOverride{Kind: KindGrant, Plan: Pro, Reason: "qa"}, true},
		{"grant free with end", NewOverride{Kind: KindGrant, Plan: Free, ExpiresAt: &future, Reason: "qa"}, true},
		{"trial", NewOverride{Kind: KindTrial, Plan: Pro, ExpiresAt: &future, Reason: "qa"}, true},
		{"trial without end", NewOverride{Kind: KindTrial, Plan: Pro, Reason: "qa"}, false},
		{"trial of free", NewOverride{Kind: KindTrial, Plan: Free, ExpiresAt: &future, Reason: "qa"}, false},
		{"end in the past", NewOverride{Kind: KindGrant, Plan: Pro, ExpiresAt: &past, Reason: "qa"}, false},
		{"end now", NewOverride{Kind: KindGrant, Plan: Pro, ExpiresAt: &now, Reason: "qa"}, false},
		{"bad kind", NewOverride{Kind: "gift", Plan: Pro, Reason: "qa"}, false},
		{"bad plan", NewOverride{Kind: KindGrant, Plan: "gold", Reason: "qa"}, false},
		{"no reason", NewOverride{Kind: KindGrant, Plan: Pro}, false},
		{"reason 500", NewOverride{Kind: KindGrant, Plan: Pro, Reason: string(long[:500])}, true},
		{"reason 501", NewOverride{Kind: KindGrant, Plan: Pro, Reason: string(long)}, false},
		{"reason invalid utf8", NewOverride{Kind: KindGrant, Plan: Pro, Reason: "\xff"}, false},
	}
	for _, tt := range tests {
		if err := tt.n.Validate(now); (err == nil) != tt.ok {
			t.Errorf("%s: err %v, want ok=%v", tt.name, err, tt.ok)
		}
	}
}
