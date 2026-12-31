// Package textnorm turns titles into the form they are compared in.
package textnorm

import (
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// Title is lower case (Unicode), NFKC, "ё" → "е", every run of characters that are not
// letters, digits or combining marks replaced by one space, trimmed. Lot keys of popular lots
// (history.LotKey) and the catalogue's names are stored in this form: a change here needs a
// new history.Version and a new catalogue import.
func Title(s string) string {
	s = strings.ToLower(norm.NFKC.String(strings.ToLower(s)))
	s = strings.ReplaceAll(s, "ё", "е")
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) {
			if space && b.Len() > 0 {
				b.WriteByte(' ')
			}
			space = false
			b.WriteRune(r)
			continue
		}
		space = true
	}
	return b.String()
}
