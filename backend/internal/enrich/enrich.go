// Package enrich asks an AI model which title a bid message means and whether the title meets
// the streamer's rules (docs/architecture/m6-design.md §5, §6).
//
// Only a message's text ever reaches a provider: no function here takes a nickname, user,
// streamer, auction, bid or amount (rule A2). Messages, model output and API keys never appear in
// the errors of this package, so callers may log them.
package enrich

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"auc/backend/internal/catalog"
)

// Limits of what a model may return and a streamer may write.
const (
	MaxCandidates    = 3
	MaxTitleLength   = 200
	MaxValueLength   = 40
	MaxRules         = 20
	MaxRuleLength    = 200
	MaxWeight        = 10
	maxMessageLength = 500
)

// Candidate is one title the message may mean.
type Candidate struct {
	Title         string
	OriginalTitle string
	Kind          catalog.Kind
	Year          int // 0 = unknown
	Confidence    float64
}

// Identification is the answer to "what does this message ask for?", best candidate first.
// Without candidates nothing was recognised.
type Identification struct {
	Candidates []Candidate
}

// Rule is one rule of the streamer in plain language.
type Rule struct {
	ID     string
	Text   string
	Hard   bool
	Weight int // 1..10, soft rules only
}

// Result says whether a title meets a rule.
type Result string

// Results.
const (
	ResultPass    Result = "pass"
	ResultPartly  Result = "partly"
	ResultFail    Result = "fail"
	ResultUnknown Result = "unknown"
)

// Verdict is the model's answer for one rule. FactKey names the catalogue fact it rests on; an
// empty one means the verdict is the model's own estimate.
type Verdict struct {
	RuleID  string
	Result  Result
	FactKey string
	Value   string // what it saw, e.g. "about 40 h"
}

// Usage is what one or more calls consumed.
type Usage struct {
	Provider     string
	Model        string
	InputTokens  int64
	OutputTokens int64
	CostMicros   int64 // millionths of a US dollar, rounded up
}

// Model is an AI provider. Usage is also returned with an error when the provider charged for
// the call.
type Model interface {
	Identify(ctx context.Context, message string, kind catalog.Kind) (Identification, Usage, error)
	// Judge returns one verdict per rule, in the order of rules.
	Judge(ctx context.Context, rules []Rule, item catalog.Item) ([]Verdict, Usage, error)
}

var (
	// ErrRefused: the provider's safety rules declined the request. Not passed to the backup.
	ErrRefused = errors.New("enrich: the provider refused the request")
	// ErrInvalidOutput: the answer was cut off or does not match the schema.
	ErrInvalidOutput = errors.New("enrich: the provider's answer is not usable")
)

// ProviderError is a call without an answer. It deliberately leaves out the SDK's error, whose
// text can quote the request.
type ProviderError struct {
	Provider string
	Status   int   // HTTP status; 0 = no response
	Err      error // context.DeadlineExceeded or context.Canceled, else nil
}

func (e *ProviderError) Error() string {
	switch {
	case e.Status != 0:
		return fmt.Sprintf("enrich: %s answered HTTP %d", e.Provider, e.Status)
	case e.Err != nil:
		return fmt.Sprintf("enrich: no answer from %s: %v", e.Provider, e.Err)
	}
	return fmt.Sprintf("enrich: %s cannot be reached", e.Provider)
}

func (e *ProviderError) Unwrap() error { return e.Err }

// ProviderOptions configure one provider.
type ProviderOptions struct {
	APIKey  string
	Model   string       // "" = the provider's default model
	BaseURL string       // "" = the provider's API
	HTTP    *http.Client // nil = http.DefaultClient
}

// failure turns an SDK error into a ProviderError.
func failure(ctx context.Context, provider string, status int, err error) error {
	pe := &ProviderError{Provider: provider, Status: status}
	if status == 0 {
		for _, c := range []error{context.DeadlineExceeded, context.Canceled} {
			if errors.Is(err, c) || errors.Is(ctx.Err(), c) {
				pe.Err = c
				break
			}
		}
	}
	return pe
}

// completer sends one prompt to a provider and returns the text of its answer.
type completer interface {
	complete(ctx context.Context, p prompt) (string, Usage, error)
}

// adapter implements Model over a completer; prompts, schemas and checks are the same for
// every provider.
type adapter struct{ c completer }

func (a adapter) Identify(ctx context.Context, message string, kind catalog.Kind) (Identification, Usage, error) {
	message = CleanMessage(message)
	if message == "" {
		return Identification{}, Usage{}, nil
	}
	text, usage, err := a.c.complete(ctx, identifyPrompt(message, kind))
	if err != nil {
		return Identification{}, usage, err
	}
	id, err := parseIdentification(text)
	return id, usage, err
}

func (a adapter) Judge(ctx context.Context, rules []Rule, item catalog.Item) ([]Verdict, Usage, error) {
	if len(rules) == 0 {
		return nil, Usage{}, nil
	}
	text, usage, err := a.c.complete(ctx, judgePrompt(rules, item))
	if err != nil {
		return nil, usage, err
	}
	v, err := parseVerdicts(text, rules, item.Facts)
	return v, usage, err
}

// price is US dollars per million tokens, which equals micro-dollars per token.
type price struct{ in, out float64 }

// prices of the models we may use (2026-12-31).
var prices = map[string]price{
	"claude-haiku-5-5":  {0.10, 0.50},
	"claude-sonnet-5-6": {2, 10},
	"claude-opus-5-6":   {4, 20},
	"gpt-6-luna":        {0.10, 0.50},
	"gpt-5.4-nano":      {0.20, 1.25},
	"gpt-5.4-mini":      {0.75, 4.50},
}

// costMicros prices one call. A model we have no price for counts as expensive, so the daily
// cap errs on the safe side.
func costMicros(model string, in, out int64) int64 {
	p, ok := prices[model]
	if !ok {
		p = price{10, 50}
	}
	// Whole hundredths of a micro-dollar, so 0.1 + 0.2 style rounding cannot add one.
	hundredths := in*int64(p.in*100+0.5) + out*int64(p.out*100+0.5)
	return (hundredths + 99) / 100
}
