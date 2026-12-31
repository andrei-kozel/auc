package enrich

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"auc/backend/internal/catalog"
)

// fakeModel answers with err after delay; every call costs 10.
type fakeModel struct {
	name  string
	err   error
	delay time.Duration
	calls int
}

func (f *fakeModel) wait(ctx context.Context) (Usage, error) {
	f.calls++
	select {
	case <-time.After(f.delay):
	case <-ctx.Done():
		return Usage{}, &ProviderError{Provider: f.name, Err: ctx.Err()}
	}
	return Usage{Provider: f.name, Model: f.name + "-model", InputTokens: 100, OutputTokens: 10, CostMicros: 10}, f.err
}

func (f *fakeModel) Identify(ctx context.Context, _ string, k catalog.Kind) (Identification, Usage, error) {
	u, err := f.wait(ctx)
	if err != nil {
		return Identification{}, u, err
	}
	return Identification{Candidates: []Candidate{{Title: f.name, Kind: k, Confidence: 1}}}, u, nil
}

func (f *fakeModel) Judge(ctx context.Context, rules []Rule, _ catalog.Item) ([]Verdict, Usage, error) {
	u, err := f.wait(ctx)
	if err != nil {
		return nil, u, err
	}
	return []Verdict{{RuleID: rules[0].ID, Result: ResultPass}}, u, nil
}

func status(n int) error { return &ProviderError{Provider: "main", Status: n} }

func identify(r *Router) (Identification, Usage, error) {
	return r.Identify(context.Background(), "hades", catalog.KindGames)
}

func TestRouterUsesMainOnly(t *testing.T) {
	main, backup := &fakeModel{name: "main"}, &fakeModel{name: "backup"}
	r := NewRouter(RouterOptions{Primary: main, Backup: backup})
	id, u, err := identify(r)
	if err != nil || id.Candidates[0].Title != "main" || u.CostMicros != 10 || backup.calls != 0 {
		t.Errorf("id = %+v, usage = %+v, err = %v, backup calls = %d", id, u, err, backup.calls)
	}
}

func TestRouterFailsOverOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		err   error
		delay time.Duration
	}{
		"timeout": {nil, time.Hour}, "no connection": {status(0), 0}, "invalid output": {ErrInvalidOutput, 0},
		// 400 is also what Claude answers when the account has no credit left.
		"400": {status(400), 0}, "401": {status(401), 0}, "403": {status(403), 0}, "404": {status(404), 0},
		"408": {status(408), 0}, "429": {status(429), 0}, "500": {status(500), 0}, "529": {status(529), 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				main, backup := &fakeModel{name: "main", err: tc.err, delay: tc.delay}, &fakeModel{name: "backup"}
				r := NewRouter(RouterOptions{Primary: main, Backup: backup})
				start := time.Now()
				id, u, err := identify(r)
				if err != nil || len(id.Candidates) != 1 || id.Candidates[0].Title != "backup" || u.Provider != "backup" {
					t.Fatalf("id = %+v, usage = %+v, err = %v", id, u, err)
				}
				if main.calls != 1 || backup.calls != 1 {
					t.Errorf("calls = %d and %d", main.calls, backup.calls)
				}
				if tc.delay > 0 && time.Since(start) != DefaultCallTimeout {
					t.Errorf("switched after %v, want %v", time.Since(start), DefaultCallTimeout)
				}
				v, _, err := r.Judge(context.Background(), []Rule{{ID: "a"}}, catalog.Item{})
				if err != nil || len(v) != 1 || backup.calls != 2 {
					t.Errorf("judge: %+v, %v, backup calls = %d", v, err, backup.calls)
				}
			})
		})
	}
}

func TestRouterSumsUsage(t *testing.T) {
	// An unusable answer is still paid for.
	r := NewRouter(RouterOptions{Primary: &fakeModel{name: "main", err: ErrInvalidOutput}, Backup: &fakeModel{name: "backup"}})
	_, u, err := identify(r)
	if want := (Usage{Provider: "backup", Model: "backup-model", InputTokens: 200, OutputTokens: 20, CostMicros: 20}); err != nil || u != want {
		t.Errorf("usage = %+v, %v, want %+v", u, err, want)
	}
}

func TestRouterKeepsRefusal(t *testing.T) {
	backup := &fakeModel{name: "backup"}
	r := NewRouter(RouterOptions{Primary: &fakeModel{name: "main", err: ErrRefused}, Backup: backup})
	for range 20 { // and a refusal does not open the breaker
		if _, _, err := identify(r); !errors.Is(err, ErrRefused) {
			t.Fatalf("err = %v", err)
		}
	}
	if backup.calls != 0 {
		t.Errorf("backup calls = %d", backup.calls)
	}
}

func TestRouterStopsWithCallerDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		main, backup := &fakeModel{name: "main", delay: time.Hour}, &fakeModel{name: "backup"}
		r := NewRouter(RouterOptions{Primary: main, Backup: backup})
		for range 20 { // the caller's own short deadline is not the provider's fault
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			_, _, err := r.Identify(ctx, "hades", catalog.KindGames)
			cancel()
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("err = %v", err)
			}
		}
		if main.calls != 20 || backup.calls != 0 {
			t.Errorf("calls = %d and %d", main.calls, backup.calls)
		}
	})
}

func TestRouterWithoutBackup(t *testing.T) {
	r := NewRouter(RouterOptions{Primary: &fakeModel{name: "main", err: status(500)}})
	_, _, err := identify(r)
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Status != 500 {
		t.Errorf("err = %v", err)
	}
}

func TestBreakerOpensAtHalfOfTen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		main, backup := &fakeModel{name: "main"}, &fakeModel{name: "backup"}
		r := NewRouter(RouterOptions{Primary: main, Backup: backup})
		call := func(err error, n int) {
			main.err = err
			for range n {
				if _, _, err := identify(r); err != nil {
					t.Fatal(err)
				}
			}
		}
		call(nil, 5)
		call(status(500), 4)
		call(nil, 1) // 10 calls, 4 failed: stays closed
		call(status(500), 1)
		if main.calls != 11 {
			t.Fatalf("main calls = %d, want 11", main.calls)
		}
		call(status(500), 1) // 12 calls, 6 failed: opens
		call(nil, 5)
		if main.calls != 12 {
			t.Errorf("main calls = %d, want 12: the breaker did not open", main.calls)
		}
		time.Sleep(2*time.Minute - time.Second)
		call(nil, 1)
		if main.calls != 12 {
			t.Error("the breaker closed too early")
		}
	})
}

func TestBreakerClosesAfterTwoMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		main := &fakeModel{name: "main", err: status(500)}
		r := NewRouter(RouterOptions{Primary: main})
		for range 10 {
			_, _, _ = identify(r)
		}
		if _, _, err := identify(r); !errors.Is(err, ErrUnavailable) || main.calls != 10 {
			t.Fatalf("err = %v after %d calls, want ErrUnavailable", err, main.calls)
		}
		time.Sleep(2 * time.Minute)
		main.err = nil
		if _, _, err := identify(r); err != nil || main.calls != 11 {
			t.Errorf("after two minutes: %v, %d calls", err, main.calls)
		}
	})
}

func TestBreakerForgetsOldCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		main := &fakeModel{name: "main", err: status(500)}
		r := NewRouter(RouterOptions{Primary: main})
		for range 12 { // never ten calls within one minute
			_, _, _ = identify(r)
			time.Sleep(10 * time.Second)
		}
		if main.calls != 12 {
			t.Errorf("main calls = %d, want 12", main.calls)
		}
	})
}
