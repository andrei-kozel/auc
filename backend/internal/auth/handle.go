package auth

import (
	"regexp"
	"slices"
	"strings"
)

var handlePattern = regexp.MustCompile(`^[a-z0-9_]{3,25}$`)

// reservedHandles cannot be claimed: they collide with routes, look official, or invite
// impersonation (ADR-0011). Compared after lower-casing.
var reservedHandles = []string{
	"admin", "administrator", "api", "app", "assets", "auc", "auth", "billing", "dashboard",
	"design_system", "help", "internal", "invite", "live", "login", "logout", "me", "mod",
	"moderator", "null", "official", "onboarding", "privacy", "pro", "root", "settings",
	"static", "status", "support", "system", "terms", "twitch", "undefined", "webhooks", "ws",
	"www",
}

// Handle validation results.
type HandleProblem string

const (
	HandleOK       HandleProblem = ""
	HandleInvalid  HandleProblem = "handle_invalid"
	HandleReserved HandleProblem = "handle_reserved"
)

// NormalizeHandle lower-cases and trims a handle as typed.
func NormalizeHandle(h string) string {
	return strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(h), "@")))
}

// CheckHandle validates a normalised handle.
func CheckHandle(h string) HandleProblem {
	if !handlePattern.MatchString(h) {
		return HandleInvalid
	}
	if slices.Contains(reservedHandles, h) {
		return HandleReserved
	}
	return HandleOK
}

// SuggestHandle turns a provider display name into a handle suggestion, or "" when nothing
// valid remains (Twitch display names may contain non-Latin characters).
func SuggestHandle(displayName string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(displayName) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		}
	}
	s := b.String()
	if len(s) > 25 {
		s = s[:25]
	}
	if CheckHandle(s) != HandleOK {
		return ""
	}
	return s
}
