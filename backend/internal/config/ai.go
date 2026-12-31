package config

import (
	"errors"
	"fmt"
	"math"
)

// AI providers (docs/architecture/m6-design.md §5). The names are those of package enrich.
const (
	aiAnthropic = "anthropic"
	aiOpenAI    = "openai"
	aiNone      = "none"
)

// AI holds the settings of the AI checks.
type AI struct {
	// AIProvider is asked first, AIBackupProvider when it fails. Both are empty when AI is
	// turned off or no key is set; the second also with one key.
	AIProvider       string
	AIBackupProvider string
	AnthropicAPIKey  string
	OpenAIAPIKey     string
	AIAnthropicModel string // empty = the default model
	AIOpenAIModel    string
	// AIDailyCapMicros is the most all checks may cost per UTC day, in millionths of a US
	// dollar.
	AIDailyCapMicros int64
	// AIChecksPro and AIChecksTrial are the bids AI checks per calendar month.
	AIChecksPro   int
	AIChecksTrial int
}

// loadAI reads the AI settings.
func (c *Config) loadAI(e *envReader) {
	c.AnthropicAPIKey = e.str("ANTHROPIC_API_KEY", "")
	c.OpenAIAPIKey = e.str("OPENAI_API_KEY", "")
	c.AIAnthropicModel = e.str("AI_ANTHROPIC_MODEL", "")
	c.AIOpenAIModel = e.str("AI_OPENAI_MODEL", "")
	for _, v := range []struct {
		key, val string
		max      int
	}{
		{"ANTHROPIC_API_KEY", c.AnthropicAPIKey, 512}, {"OPENAI_API_KEY", c.OpenAIAPIKey, 512},
		{"AI_ANTHROPIC_MODEL", c.AIAnthropicModel, 100}, {"AI_OPENAI_MODEL", c.AIOpenAIModel, 100},
	} {
		if v.val != "" && !printableToken(v.val, v.max) {
			e.fail(v.key, fmt.Errorf("must be printable ASCII without spaces, at most %d characters", v.max))
		}
	}

	dollars := e.float("AI_DAILY_CAP_USD", 5)
	if dollars > 10_000 {
		e.fail("AI_DAILY_CAP_USD", errors.New("must be at most 10000"))
		dollars = 5
	}
	c.AIDailyCapMicros = int64(math.Round(dollars * 1e6))
	c.AIChecksPro = e.checks("AI_CHECKS_PRO", 1000)
	c.AIChecksTrial = e.checks("AI_CHECKS_TRIAL", 100)

	if !e.bool("AI_ENABLED", true) {
		return
	}
	c.AIProvider, c.AIBackupProvider = c.aiProviders(e)
}

func (e *envReader) checks(key string, fallback int) int {
	v := e.int(key, fallback)
	if v < 0 || v > 1_000_000 {
		e.fail(key, errors.New("must be from 0 to 1000000"))
		return fallback
	}
	return v
}

// aiProviders picks the main and backup provider: those named, else the ones with a key,
// Anthropic first.
func (c *Config) aiProviders(e *envReader) (primary, backup string) {
	keys := map[string]string{aiAnthropic: c.AnthropicAPIKey, aiOpenAI: c.OpenAIAPIKey}
	names := map[string]string{aiAnthropic: "ANTHROPIC_API_KEY", aiOpenAI: "OPENAI_API_KEY"}
	other := map[string]string{aiAnthropic: aiOpenAI, aiOpenAI: aiAnthropic}
	valid := func(key, name string) bool {
		if _, ok := names[name]; !ok {
			e.fail(key, fmt.Errorf("must be anthropic or openai, got %q", name))
			return false
		}
		if keys[name] == "" {
			e.fail(key, fmt.Errorf("%s needs %s", name, names[name]))
			return false
		}
		return true
	}

	primary = e.str("AI_PROVIDER", "")
	switch {
	case primary != "":
		if !valid("AI_PROVIDER", primary) {
			return "", ""
		}
	case c.AnthropicAPIKey != "":
		primary = aiAnthropic
	case c.OpenAIAPIKey != "":
		primary = aiOpenAI
	}

	backup = e.str("AI_BACKUP_PROVIDER", "")
	switch {
	case backup == aiNone:
		return primary, ""
	case backup != "":
		if !valid("AI_BACKUP_PROVIDER", backup) {
			return primary, ""
		}
		if backup == primary {
			e.fail("AI_BACKUP_PROVIDER", errors.New("must differ from the main provider (none = no backup)"))
			return primary, ""
		}
	case primary != "" && keys[other[primary]] != "":
		backup = other[primary]
	}
	return primary, backup
}
