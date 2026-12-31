package enrich

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"auc/backend/internal/catalog"
)

const (
	testKey     = "test-key-secret"
	testMessage = "сталкер 2 давай"
	goodIDs     = `{"candidates":[{"title":"S.T.A.L.K.E.R. 2","originalTitle":"","kind":"games","year":2024,"confidence":0.95}]}`
)

// provider describes one adapter for the shared tests.
type provider struct {
	name  string
	model string
	new   func(ProviderOptions) Model
	path  string
	keys  []string // the only top-level request keys
	// answer wraps a model text in the provider's response format.
	answer func(text string) string
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

var providers = []provider{
	{
		name: ProviderAnthropic, model: DefaultAnthropicModel, new: NewAnthropic, path: "/v1/messages",
		keys: []string{"max_tokens", "messages", "model", "output_config", "system"},
		answer: func(text string) string {
			return `{"id":"m","type":"message","role":"assistant","model":"claude-haiku-5-5","stop_reason":"end_turn",
				"content":[{"type":"thinking","thinking":"","signature":"s"},{"type":"text","text":` + quote(text) + `}],
				"usage":{"input_tokens":1000,"output_tokens":200}}`
		},
	},
	{
		name: ProviderOpenAI, model: DefaultOpenAIModel, new: NewOpenAI, path: "/responses",
		keys: []string{"input", "instructions", "max_output_tokens", "model", "reasoning", "store", "text"},
		answer: func(text string) string {
			return `{"id":"r","object":"response","status":"completed","model":"gpt-6-luna",
				"output":[{"type":"reasoning","id":"x","summary":[]},{"type":"message","id":"y","role":"assistant","status":"completed",
				"content":[{"type":"output_text","text":` + quote(text) + `,"annotations":[]}]}],
				"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}}`
		},
	},
}

func each(t *testing.T, f func(*testing.T, provider)) {
	for _, p := range providers {
		t.Run(p.name, func(t *testing.T) { f(t, p) })
	}
}

// serve returns a model talking to a server that always answers status and body.
func (p provider) serve(t *testing.T, status int, body string, seen func(*http.Request, []byte)) (Model, *atomic.Int64) {
	t.Helper()
	var calls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		raw, _ := io.ReadAll(r.Body)
		if seen != nil {
			seen(r, raw)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return p.new(ProviderOptions{APIKey: testKey, BaseURL: srv.URL}), &calls
}

func TestIdentifyRequest(t *testing.T) {
	// The server's environment must not change where a message goes or who pays.
	for _, k := range []string{"ANTHROPIC_BASE_URL", "OPENAI_BASE_URL"} {
		t.Setenv(k, "http://127.0.0.1:1")
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "OPENAI_API_KEY", "OPENAI_ORG_ID"} {
		t.Setenv(k, "from-environment")
	}
	each(t, func(t *testing.T, p provider) {
		var body map[string]any
		var raw string
		m, calls := p.serve(t, 200, p.answer(goodIDs), func(r *http.Request, b []byte) {
			raw = string(b)
			if r.URL.Path != p.path {
				t.Errorf("path = %s", r.URL.Path)
			}
			if r.Header.Get("Authorization") != "Bearer "+testKey {
				t.Error("the configured key was not used")
			}
			for k, v := range r.Header {
				if strings.Contains(strings.Join(v, " "), "from-environment") {
					t.Errorf("header %s comes from the environment", k)
				}
			}
			if err := json.Unmarshal(b, &body); err != nil {
				t.Error(err)
			}
		})
		got, usage, err := m.Identify(context.Background(), testMessage, catalog.KindGames)
		if err != nil {
			t.Fatal(err)
		}
		if len(got.Candidates) != 1 || got.Candidates[0].Title != "S.T.A.L.K.E.R. 2" {
			t.Errorf("candidates = %+v", got.Candidates)
		}
		if want := (Usage{Provider: p.name, Model: p.model, InputTokens: 1000, OutputTokens: 200, CostMicros: 200}); usage != want {
			t.Errorf("usage = %+v, want %+v", usage, want)
		}
		if calls.Load() != 1 {
			t.Errorf("calls = %d", calls.Load())
		}
		keys := make([]string, 0, len(body))
		for k := range body {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		if !slices.Equal(keys, p.keys) {
			t.Errorf("request keys = %v, want %v", keys, p.keys)
		}
		if body["model"] != p.model || !strings.Contains(raw, testMessage) || !strings.Contains(raw, `"effort":"low"`) {
			t.Errorf("request = %s", raw)
		}
		if p.name == ProviderOpenAI && (body["store"] != false || !strings.Contains(raw, `"strict":true`)) {
			t.Errorf("request = %s", raw)
		}
	})
}

func TestJudgeRequest(t *testing.T) {
	item := catalog.Item{ID: "Q1", Kind: catalog.KindGames, TitleEN: "Hades", Facts: catalog.Facts{Genres: []string{"roguelike"}, Year: 2020}}
	rules := []Rule{{ID: "r-secret-id", Text: "No horror games", Hard: true}}
	each(t, func(t *testing.T, p provider) {
		var raw string
		m, _ := p.serve(t, 200, p.answer(`{"r1":{"factKey":"genres","value":"roguelike","compare":"none","amount":0,"limit":0,"result":"pass"}}`),
			func(_ *http.Request, b []byte) { raw = string(b) })
		got, _, err := m.Judge(context.Background(), rules, item)
		if err != nil {
			t.Fatal(err)
		}
		if want := (Verdict{RuleID: "r-secret-id", Result: ResultPass, FactKey: "genres", Value: "roguelike"}); len(got) != 1 || got[0] != want {
			t.Errorf("verdicts = %+v", got)
		}
		for _, s := range []string{"No horror games", "Hades", "roguelike"} {
			if !strings.Contains(raw, s) {
				t.Errorf("the request lacks %q", s)
			}
		}
		if strings.Contains(raw, "r-secret-id") {
			t.Error("the request holds our rule id")
		}
	})
}

func TestProviderFailures(t *testing.T) {
	cut := map[string]string{
		ProviderAnthropic: `{"id":"m","type":"message","role":"assistant","stop_reason":"max_tokens","content":[{"type":"text","text":"{\"cand"}],"usage":{"input_tokens":1000,"output_tokens":200}}`,
		ProviderOpenAI:    `{"id":"r","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[],"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200}}`,
	}
	refused := map[string]string{
		ProviderAnthropic: `{"id":"m","type":"message","role":"assistant","stop_reason":"refusal","content":[],"usage":{"input_tokens":1000,"output_tokens":200}}`,
		ProviderOpenAI:    `{"id":"r","status":"completed","output":[{"type":"message","id":"y","role":"assistant","status":"completed","content":[{"type":"refusal","refusal":"no"}]}],"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200}}`,
	}
	schema := map[string]string{
		ProviderAnthropic: `{"id":"m","type":"message","role":"assistant","stop_reason":"schema_enforcement_failed","content":[{"type":"text","text":` + quote(goodIDs) + `}],"usage":{"input_tokens":1000,"output_tokens":200}}`,
		ProviderOpenAI:    `{"id":"r","status":"failed","output":[],"usage":{"input_tokens":1000,"output_tokens":200,"total_tokens":1200}}`,
	}
	each(t, func(t *testing.T, p provider) {
		for name, tc := range map[string]struct {
			body string
			want error
		}{
			"cut off": {cut[p.name], ErrInvalidOutput}, "refused": {refused[p.name], ErrRefused},
			"no valid output": {schema[p.name], ErrInvalidOutput}, "wrong json": {p.answer("hello " + testMessage), ErrInvalidOutput},
		} {
			m, calls := p.serve(t, 200, tc.body, nil)
			_, usage, err := m.Identify(context.Background(), testMessage, catalog.KindGames)
			if !errors.Is(err, tc.want) {
				t.Errorf("%s: err = %v, want %v", name, err, tc.want)
			}
			if usage.CostMicros != 200 { // paid for, so it counts towards the cap
				t.Errorf("%s: usage = %+v", name, usage)
			}
			if calls.Load() != 1 {
				t.Errorf("%s: %d calls", name, calls.Load())
			}
			assertSafe(t, name, err)
		}
		for _, status := range []int{400, 401, 429, 500, 529} {
			m, calls := p.serve(t, status, `{"type":"error","error":{"type":"x","message":"bad input: `+testMessage+` `+testKey+`"}}`, nil)
			_, _, err := m.Identify(context.Background(), testMessage, catalog.KindGames)
			var pe *ProviderError
			if !errors.As(err, &pe) || pe.Status != status || pe.Provider != p.name {
				t.Errorf("%d: err = %v", status, err)
			}
			if calls.Load() != 1 {
				t.Errorf("%d: %d calls, want 1 (the backup is the retry)", status, calls.Load())
			}
			assertSafe(t, "status", err)
		}
		m := p.new(ProviderOptions{APIKey: testKey, BaseURL: "http://127.0.0.1:1"})
		_, _, err := m.Identify(context.Background(), testMessage, catalog.KindGames)
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Status != 0 {
			t.Errorf("no connection: %v", err)
		}
		assertSafe(t, "no connection", err)
	})
}

func TestProviderDeadline(t *testing.T) {
	each(t, func(t *testing.T, p provider) {
		release := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
		defer srv.Close()
		defer close(release)
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		_, _, err := p.new(ProviderOptions{APIKey: testKey, BaseURL: srv.URL}).Identify(ctx, testMessage, catalog.KindGames)
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Status != 0 || !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("err = %v", err)
		}
	})
}

// assertSafe: errors reach logs, so they hold neither the key nor the viewer's message.
func assertSafe(t *testing.T, name string, err error) {
	t.Helper()
	if err == nil {
		return
	}
	if s := err.Error(); strings.Contains(s, testKey) || strings.Contains(s, "сталкер") {
		t.Errorf("%s: the error leaks: %s", name, s)
	}
}

func TestCostRoundsUpAndUnknownModelIsExpensive(t *testing.T) {
	if got := costMicros(DefaultAnthropicModel, 1, 1); got != 1 {
		t.Errorf("cost = %d, want 1", got)
	}
	if known, unknown := costMicros("claude-sonnet-5-6", 1000, 100), costMicros("new-model", 1000, 100); known != 3000 || unknown <= known {
		t.Errorf("known = %d, unknown = %d", known, unknown)
	}
}
