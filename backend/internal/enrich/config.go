package enrich

import "auc/backend/internal/config"

// FromConfig returns the configured providers as one Model; false = AI is off or has no key.
func FromConfig(c config.Config, m *Metrics) (Model, bool) {
	provider := func(name string) Model {
		switch name {
		case ProviderAnthropic:
			return NewAnthropic(ProviderOptions{APIKey: c.AnthropicAPIKey, Model: c.AIAnthropicModel})
		case ProviderOpenAI:
			return NewOpenAI(ProviderOptions{APIKey: c.OpenAIAPIKey, Model: c.AIOpenAIModel})
		}
		return nil
	}
	primary := provider(c.AIProvider)
	if primary == nil {
		return nil, false
	}
	return NewRouter(RouterOptions{Primary: primary, Backup: provider(c.AIBackupProvider), Metrics: m}), true
}
