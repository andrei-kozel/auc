package config

import (
	"strings"
	"testing"
)

func TestLoadAI(t *testing.T) {
	for name, tc := range map[string]struct {
		env          map[string]string
		main, backup string
	}{
		"no keys":             {nil, "", ""},
		"Claude only":         {map[string]string{"ANTHROPIC_API_KEY": "a"}, "anthropic", ""},
		"OpenAI only":         {map[string]string{"OPENAI_API_KEY": "o"}, "openai", ""},
		"both":                {map[string]string{"ANTHROPIC_API_KEY": "a", "OPENAI_API_KEY": "o"}, "anthropic", "openai"},
		"both, OpenAI first":  {map[string]string{"ANTHROPIC_API_KEY": "a", "OPENAI_API_KEY": "o", "AI_PROVIDER": "openai"}, "openai", "anthropic"},
		"backup turned off":   {map[string]string{"ANTHROPIC_API_KEY": "a", "OPENAI_API_KEY": "o", "AI_BACKUP_PROVIDER": "none"}, "anthropic", ""},
		"AI off":              {map[string]string{"ANTHROPIC_API_KEY": "a", "OPENAI_API_KEY": "o", "AI_ENABLED": "false"}, "", ""},
		"AI off, no keys yet": {map[string]string{"AI_PROVIDER": "openai", "AI_ENABLED": "false"}, "", ""},
	} {
		cfg, err := load(lookupFrom(tc.env))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if cfg.AIProvider != tc.main || cfg.AIBackupProvider != tc.backup {
			t.Errorf("%s: %q with backup %q, want %q and %q", name, cfg.AIProvider, cfg.AIBackupProvider, tc.main, tc.backup)
		}
	}
	cfg, err := load(lookupFrom(nil))
	if err != nil || cfg.AIDailyCapMicros != 5_000_000 || cfg.AIChecksPro != 1000 || cfg.AIChecksTrial != 100 {
		t.Errorf("defaults: %d, %d, %d, %v", cfg.AIDailyCapMicros, cfg.AIChecksPro, cfg.AIChecksTrial, err)
	}
}

func TestLoadAIRejectsBadValues(t *testing.T) {
	both := map[string]string{"ANTHROPIC_API_KEY": "secret-a", "OPENAI_API_KEY": "secret-o"}
	for _, tc := range []struct{ key, val string }{
		{"AI_PROVIDER", "gemini"}, {"AI_PROVIDER", "none"}, {"AI_BACKUP_PROVIDER", "gemini"},
		{"AI_BACKUP_PROVIDER", "anthropic"}, // the same provider twice
		{"AI_DAILY_CAP_USD", "0"}, {"AI_DAILY_CAP_USD", "20000"}, {"AI_CHECKS_PRO", "-1"}, {"AI_CHECKS_TRIAL", "x"},
		{"ANTHROPIC_API_KEY", "two words"}, {"OPENAI_API_KEY", "ключ"}, {"AI_OPENAI_MODEL", "a b"}, {"AI_ANTHROPIC_MODEL", strings.Repeat("a", 101)},
	} {
		env := map[string]string{tc.key: tc.val}
		for k, v := range both {
			if _, ok := env[k]; !ok {
				env[k] = v
			}
		}
		_, err := load(lookupFrom(env))
		if err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s=%q: err = %v", tc.key, tc.val, err)
		}
		if err != nil && (strings.Contains(err.Error(), "secret-") || strings.Contains(err.Error(), "two words")) {
			t.Errorf("the error shows a key: %v", err)
		}
	}
	for _, env := range []map[string]string{
		{"AI_PROVIDER": "openai", "ANTHROPIC_API_KEY": "a"},
		{"AI_BACKUP_PROVIDER": "openai", "ANTHROPIC_API_KEY": "a"},
	} {
		if _, err := load(lookupFrom(env)); err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
			t.Errorf("%v: err = %v, want the missing key named", env, err)
		}
	}
}
