package auction

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Text rules for everything typed into the auction (lot and auction names, type labels,
// nicknames, messages, links). Postgres text/jsonb rejects NUL, and control characters,
// invisible format characters and bidi overrides make lookalike or garbled names, so they
// are refused here, before an event exists that the commit could not store.

// isBidiControl reports the explicit directional embeddings/overrides/isolates
// (U+202A–U+202E, U+2066–U+2069), which can reorder how a name renders.
func isBidiControl(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069)
}

// isFormat reports invisible format characters (Unicode category Cf: zero-width space,
// joiners, soft hyphen, bidi marks, BOM, ...).
func isFormat(r rune) bool { return unicode.Is(unicode.Cf, r) }

// CleanText cleans a name-like field (lot name, auction name, type label, source name, save
// name): valid UTF-8, trimmed, no control characters (NUL, C0/C1, including tab and newline),
// no bidi overrides/isolates, not empty once invisible format characters are ignored, at most
// max runes. Errors are *Error with CodeInvalid and name the field as what.
func CleanText(what, s string, max int) (string, error) {
	if !utf8.ValidString(s) {
		return "", errorf(CodeInvalid, "%s is not valid UTF-8", what)
	}
	s = strings.TrimSpace(s)
	if strings.ContainsFunc(s, unicode.IsControl) {
		return "", errorf(CodeInvalid, "%s contains control characters", what)
	}
	if strings.ContainsFunc(s, isBidiControl) {
		return "", errorf(CodeInvalid, "%s contains bidi override characters", what)
	}
	if strings.TrimSpace(strings.Map(dropFormat, s)) == "" {
		return "", errorf(CodeInvalid, "%s is empty", what)
	}
	if utf8.RuneCountInString(s) > max {
		return "", errorf(CodeInvalid, "%s is longer than %d characters", what, max)
	}
	return s, nil
}

func dropFormat(r rune) rune {
	if isFormat(r) {
		return -1
	}
	return r
}

// cleanMessage cleans a queue entry's message; it may be empty. Line breaks are kept (CRLF
// and CR become LF, tabs become spaces); every other control character and bidi overrides
// and isolates are refused (m1-design §12), as in names: "New lot" pre-fills a lot name from
// the message.
func cleanMessage(m string) (string, error) {
	if !utf8.ValidString(m) {
		return "", errorf(CodeInvalid, "message is not valid UTF-8")
	}
	m = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\t", " ").Replace(m)
	m = strings.TrimSpace(m)
	if strings.ContainsFunc(m, func(r rune) bool { return r != '\n' && unicode.IsControl(r) }) {
		return "", errorf(CodeInvalid, "message contains control characters")
	}
	if strings.ContainsFunc(m, isBidiControl) {
		return "", errorf(CodeInvalid, "message contains bidi override characters")
	}
	if utf8.RuneCountInString(m) > MaxMessageLength {
		return "", errorf(CodeInvalid, "message is longer than %d characters", MaxMessageLength)
	}
	return m, nil
}

// NormalizeNickname cleans a typed nickname: invisible format characters are removed (so
// "viewer_one" followed by a zero-width space is the same participant as "viewer_one"),
// whitespace is trimmed and collapsed to one space, at most MaxNicknameLength runes; an
// empty name becomes "Anonymous". Control characters other than whitespace and bidi
// overrides are refused. The key is the participant key of a typed name ("name:" + lower).
func NormalizeNickname(raw string) (display, key string, err error) {
	if !utf8.ValidString(raw) {
		return "", "", errorf(CodeInvalid, "nickname is not valid UTF-8")
	}
	if strings.ContainsFunc(raw, isBidiControl) {
		return "", "", errorf(CodeInvalid, "nickname contains bidi override characters")
	}
	display = strings.Join(strings.Fields(strings.Map(dropFormat, raw)), " ")
	if strings.ContainsFunc(display, unicode.IsControl) {
		return "", "", errorf(CodeInvalid, "nickname contains control characters")
	}
	if utf8.RuneCountInString(display) > MaxNicknameLength {
		return "", "", errorf(CodeInvalid, "nickname is longer than %d characters", MaxNicknameLength)
	}
	if display == "" {
		display = AnonymousNickname
	}
	return display, "name:" + strings.ToLower(display), nil
}

var linkKind = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)

// cleanLinks accepts at most MaxLinksPerLot absolute http(s) links with a host, of at most
// MaxLinkURLLen bytes, each with a short [a-z0-9_-] kind.
func cleanLinks(in []Link) ([]Link, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MaxLinksPerLot {
		return nil, errorf(CodeInvalid, "more than %d links", MaxLinksPerLot)
	}
	out := make([]Link, len(in))
	for i, l := range in {
		if !linkKind.MatchString(string(l.Kind)) {
			return nil, errorf(CodeInvalid, "link %d has an invalid kind", i+1)
		}
		if !validURL(l.URL) {
			return nil, errorf(CodeInvalid, "link %d must be an http(s) URL with a host, at most %d bytes", i+1, MaxLinkURLLen)
		}
		out[i] = l
	}
	return out, nil
}

func validURL(s string) bool {
	if s == "" || len(s) > MaxLinkURLLen || !utf8.ValidString(s) ||
		strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) || isBidiControl(r) }) {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return false
	}
	return strings.EqualFold(u.Scheme, "https") || strings.EqualFold(u.Scheme, "http")
}
