package enrich

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Anthropic (Claude).
const (
	ProviderAnthropic     = "anthropic"
	DefaultAnthropicModel = "claude-haiku-5-5"
	anthropicURL          = "https://api.anthropic.com/"
)

type anthropicCompleter struct {
	messages anthropic.MessageService
	model    string
}

// NewAnthropic returns Claude as a Model.
func NewAnthropic(o ProviderOptions) Model {
	return adapter{anthropicCompleter{
		// The service is built directly: anthropic.NewClient would also read keys, headers and
		// the address from the environment.
		messages: anthropic.NewMessageService(
			option.WithHTTPClient(cmp.Or(o.HTTP, http.DefaultClient)),
			option.WithBaseURL(cmp.Or(o.BaseURL, anthropicURL)),
			option.WithAPIKey(o.APIKey),
			option.WithMaxRetries(0), // the backup provider is the retry
		),
		model: cmp.Or(o.Model, DefaultAnthropicModel),
	}}
}

func (c anthropicCompleter) complete(ctx context.Context, p prompt) (string, Usage, error) {
	resp, err := c.messages.New(ctx, anthropic.MessageNewParams{
		Model:     c.model,
		MaxTokens: maxOutputTokens,
		System:    []anthropic.TextBlockParam{{Text: p.system}},
		OutputConfig: anthropic.OutputConfigParam{
			Effort: anthropic.OutputConfigEffortLow,
			Format: anthropic.JSONOutputFormatParam{Schema: p.schema},
		},
		Messages: []anthropic.MessageParam{anthropic.NewUserMessage(anthropic.NewTextBlock(p.input))},
	})
	if err != nil {
		status := 0
		var ae *anthropic.Error
		if errors.As(err, &ae) {
			status = ae.StatusCode
		}
		return "", Usage{}, failure(ctx, ProviderAnthropic, status, err)
	}
	u := Usage{Provider: ProviderAnthropic, Model: c.model, OutputTokens: resp.Usage.OutputTokens,
		InputTokens: resp.Usage.InputTokens + resp.Usage.CacheCreationInputTokens + resp.Usage.CacheReadInputTokens}
	u.CostMicros = costMicros(c.model, u.InputTokens, u.OutputTokens)
	switch resp.StopReason {
	case anthropic.StopReasonEndTurn:
	case anthropic.StopReasonRefusal:
		return "", u, ErrRefused
	default: // cut off, or schema_enforcement_failed
		return "", u, ErrInvalidOutput
	}
	var text strings.Builder
	for _, block := range resp.Content { // the first block can be a thinking block
		if t, ok := block.AsAny().(anthropic.TextBlock); ok {
			text.WriteString(t.Text)
		}
	}
	return text.String(), u, nil
}
