package enrich

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/option"
	"github.com/openai/openai-go/v4/responses"
	"github.com/openai/openai-go/v4/shared"
)

// OpenAI.
const (
	ProviderOpenAI     = "openai"
	DefaultOpenAIModel = "gpt-6-luna"
	openAIURL          = "https://api.openai.com/v1/"
)

type openAICompleter struct {
	responses responses.ResponseService
	model     string
}

// NewOpenAI returns OpenAI as a Model.
func NewOpenAI(o ProviderOptions) Model {
	// Built directly, as in NewAnthropic: nothing comes from the environment.
	opts := []option.RequestOption{
		option.WithHTTPClient(cmp.Or(o.HTTP, http.DefaultClient)),
		option.WithBaseURL(cmp.Or(o.BaseURL, openAIURL)),
		option.WithAPIKey(o.APIKey),
		option.WithMaxRetries(0),
	}
	if strings.HasPrefix(o.BaseURL, "http://127.0.0.1:") { // a fake server on this machine
		opts = append(opts, option.WithUnsafeAllowHTTP())
	}
	return adapter{openAICompleter{responses.NewResponseService(opts...), cmp.Or(o.Model, DefaultOpenAIModel)}}
}

func (c openAICompleter) complete(ctx context.Context, p prompt) (string, Usage, error) {
	resp, err := c.responses.New(ctx, responses.ResponseNewParams{
		Model:           c.model,
		Store:           openai.Bool(false), // else OpenAI keeps the message for 30 days as state
		MaxOutputTokens: openai.Int(maxOutputTokens),
		Instructions:    openai.String(p.system),
		Input:           responses.ResponseNewParamsInputUnion{OfString: openai.String(p.input)},
		Reasoning:       shared.ReasoningParam{Effort: shared.ReasoningEffortLow},
		Text: responses.ResponseTextConfigParam{Format: responses.ResponseFormatTextConfigUnionParam{
			OfJSONSchema: &responses.ResponseFormatTextJSONSchemaConfigParam{
				Name: p.name, Schema: p.schema, Strict: openai.Bool(true),
			},
		}},
	})
	if err != nil {
		status := 0
		var oe *openai.Error
		if errors.As(err, &oe) {
			status = oe.StatusCode
		}
		return "", Usage{}, failure(ctx, ProviderOpenAI, status, err)
	}
	u := Usage{Provider: ProviderOpenAI, Model: c.model, InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}
	u.CostMicros = costMicros(c.model, u.InputTokens, u.OutputTokens)
	if resp.IncompleteDetails.Reason == "content_filter" {
		return "", u, ErrRefused
	}
	for _, item := range resp.Output {
		for _, part := range item.Content {
			if part.Type == "refusal" {
				return "", u, ErrRefused
			}
		}
	}
	if resp.Status != responses.ResponseStatusCompleted {
		return "", u, ErrInvalidOutput
	}
	return resp.OutputText(), u, nil
}
