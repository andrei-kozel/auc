package enrich

import (
	"context"
	"errors"
	"sync"
	"time"

	"auc/backend/internal/catalog"
)

// DefaultCallTimeout is how long one provider gets for one call. Main and backup together fit
// into the 20 s a check may take (m6-design §5).
const DefaultCallTimeout = 7 * time.Second

// Every rule adds to the answer: 20 rules took up to 11 s (measured 2026-12-31).
const (
	freeRules = 4
	perRule   = 300 * time.Millisecond
)

// ErrUnavailable: every configured provider is skipped after too many failures.
var ErrUnavailable = errors.New("enrich: no AI provider is available")

// RouterOptions configure a Router.
type RouterOptions struct {
	Primary     Model
	Backup      Model         // nil = none
	CallTimeout time.Duration // 0 = DefaultCallTimeout
	Metrics     *Metrics      // nil = not recorded
}

// Router is a Model over a main and a backup provider. When the main one gives no usable
// answer, the backup gets the same call once. A refusal is an answer and is not passed on.
type Router struct {
	targets []*target
	timeout time.Duration
	metrics *Metrics
}

type target struct {
	role    string // main | backup
	model   Model
	breaker breaker
}

// NewRouter returns a Router; o.Primary is required.
func NewRouter(o RouterOptions) *Router {
	r := &Router{timeout: o.CallTimeout, metrics: o.Metrics}
	if r.timeout <= 0 {
		r.timeout = DefaultCallTimeout
	}
	if r.metrics == nil {
		r.metrics = NewMetrics()
	}
	r.targets = append(r.targets, &target{role: "main", model: o.Primary})
	if o.Backup != nil {
		r.targets = append(r.targets, &target{role: "backup", model: o.Backup})
	}
	return r
}

// Identify implements Model.
func (r *Router) Identify(ctx context.Context, message string, kind catalog.Kind) (Identification, Usage, error) {
	return route(ctx, r, "identify", r.timeout, func(ctx context.Context, m Model) (Identification, Usage, error) {
		return m.Identify(ctx, message, kind)
	})
}

// Judge implements Model.
func (r *Router) Judge(ctx context.Context, rules []Rule, item catalog.Item) ([]Verdict, Usage, error) {
	return route(ctx, r, "judge", r.timeout+time.Duration(max(0, len(rules)-freeRules))*perRule, func(ctx context.Context, m Model) ([]Verdict, Usage, error) {
		return m.Judge(ctx, rules, item)
	})
}

// route tries the providers in order. The usage names the last provider asked and holds the
// tokens and cost of every call made.
func route[T any](ctx context.Context, r *Router, op string, timeout time.Duration, call func(context.Context, Model) (T, Usage, error)) (T, Usage, error) {
	var (
		zero  T
		total Usage
	)
	err := ErrUnavailable
	for _, t := range r.targets {
		if !t.breaker.allow(time.Now()) {
			r.metrics.calls.WithLabelValues(t.role, op, "skipped").Inc()
			continue
		}
		callCtx, cancel := context.WithTimeout(ctx, timeout)
		start := time.Now()
		out, usage, callErr := call(callCtx, t.model)
		cancel()
		if usage.Provider != "" {
			total.Provider, total.Model = usage.Provider, usage.Model
		}
		total.InputTokens += usage.InputTokens
		total.OutputTokens += usage.OutputTokens
		total.CostMicros += usage.CostMicros
		r.metrics.observe(t.role, op, time.Since(start), usage, callErr)

		if callErr != nil && !errors.Is(callErr, ErrRefused) && ctx.Err() != nil {
			// The caller ran out of time or gave up: no reason to blame the provider.
			return zero, total, callErr
		}
		failed := callErr != nil && !errors.Is(callErr, ErrRefused)
		t.breaker.record(time.Now(), failed)
		if !failed {
			if callErr != nil {
				return zero, total, callErr
			}
			return out, total, nil
		}
		err = callErr
	}
	return zero, total, err
}

// Limits of the breaker.
const (
	breakerWindow   = time.Minute
	breakerMinCalls = 10
	breakerPause    = 2 * time.Minute
)

// breaker skips a provider for breakerPause when at least half of its calls in the last minute
// failed, counting from breakerMinCalls. Each replica keeps its own.
type breaker struct {
	mu        sync.Mutex
	calls     []breakerCall // within the window, oldest first
	openUntil time.Time
}

type breakerCall struct {
	at     time.Time
	failed bool
}

func (b *breaker) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return !now.Before(b.openUntil)
}

func (b *breaker) record(now time.Time, failed bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if now.Before(b.openUntil) {
		return // a call that started before it opened
	}
	old := 0
	for old < len(b.calls) && now.Sub(b.calls[old].at) >= breakerWindow {
		old++
	}
	b.calls = append(b.calls[old:], breakerCall{now, failed})
	failures := 0
	for _, c := range b.calls {
		if c.failed {
			failures++
		}
	}
	if len(b.calls) >= breakerMinCalls && failures*2 >= len(b.calls) {
		b.openUntil = now.Add(breakerPause)
		b.calls = nil
	}
}
