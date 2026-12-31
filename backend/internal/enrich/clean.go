package enrich

import (
	"net/url"
	"regexp"
	"strings"
	"unicode"
)

// storeHosts are the sites whose links say which title is meant.
var storeHosts = map[string]bool{
	"store.steampowered.com": true, "store.epicgames.com": true, "gog.com": true, "imdb.com": true,
	"kinopoisk.ru": true, "myanimelist.net": true,
}

var (
	linkPattern    = regexp.MustCompile(`(?i)\b(?:[a-z][a-z0-9+.-]*://|www\.)\S+`)
	emailPattern   = regexp.MustCompile(`[\p{L}\p{N}._%+-]+@[\p{L}\p{N}-]+(?:\.[\p{L}\p{N}-]+)+`)
	mentionPattern = regexp.MustCompile(`@[\p{L}\p{N}_]+`)
	phonePattern   = regexp.MustCompile(`\+?\(?\d[\d\s().-]{7,}\d`)
	yearGroup      = regexp.MustCompile(`^(?:19|20)\d\d$`)
)

// CleanMessage removes what can identify a person or is of no use for finding a title:
// @mentions, e-mail addresses, phone numbers and links other than to a known store, which
// keep only their path. The result is one line of at most 500 characters, maybe empty.
func CleanMessage(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar {
			return -1
		}
		return r
	}, s)
	// Links are set aside, so that the other patterns do not cut an id out of them.
	var b strings.Builder
	last := 0
	for _, m := range linkPattern.FindAllStringIndex(s, -1) {
		b.WriteString(cleanText(s[last:m[0]]))
		b.WriteString(" " + storeLink(s[m[0]:m[1]]) + " ")
		last = m[1]
	}
	b.WriteString(cleanText(s[last:]))
	out := []rune(strings.Join(strings.Fields(b.String()), " "))
	if len(out) > maxMessageLength {
		out = out[:maxMessageLength]
	}
	return strings.TrimSpace(string(out))
}

// StoreLinks returns the links to known stores in a message, without query and fragment.
func StoreLinks(s string) []string {
	var out []string
	for _, l := range linkPattern.FindAllString(s, -1) {
		if l = storeLink(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

func cleanText(s string) string {
	s = emailPattern.ReplaceAllString(s, "")
	s = mentionPattern.ReplaceAllString(s, "")
	return phonePattern.ReplaceAllStringFunc(s, func(m string) string {
		digits, years := 0, true
		for _, g := range strings.FieldsFunc(m, func(r rune) bool { return r < '0' || r > '9' }) {
			digits += len(g)
			years = years && yearGroup.MatchString(g)
		}
		if digits < 9 || years { // "fifa 2004 2005 2006" is no phone number
			return m
		}
		return " "
	})
}

// storeLink returns a link to a known store without query, fragment or user, else "".
func storeLink(raw string) string {
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Port() != "" {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if !storeHosts[strings.TrimPrefix(strings.TrimPrefix(host, "www."), "m.")] {
		return ""
	}
	return "https://" + host + u.EscapedPath()
}
