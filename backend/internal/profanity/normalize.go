package profanity

import (
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// Normalisation of one word (m5-design §6.2):
//
//	NFKC, lower case, "ё" → "е", invisible format characters (zero-width space, soft
//	hyphen, …) and combining marks dropped; then two skeletons:
//	  Latin:    Cyrillic and Greek lookalikes → Latin; leetspeak 0→o 1→i 3→e 4→a 5→s 7→t @→a $→s
//	  Cyrillic: Latin and Greek lookalikes a e o p c x y k m t h b → а е о р с х у к м т н в;
//	            digits 3→з 0→о 6→б 4→ч; @→а
//	and each skeleton is run-length encoded: the letters with runs collapsed to one
//	("fuuuck" → "fuck") and the length of every run, so an entry matches a word whose runs
//	are at least as long as the entry's ("asss" matches "ass", "as" does not).

var latinOf = map[rune]rune{
	// Cyrillic lookalikes
	'а': 'a', 'е': 'e', 'о': 'o', 'р': 'p', 'с': 'c', 'х': 'x', 'у': 'y', 'к': 'k',
	'м': 'm', 'т': 't', 'н': 'h', 'в': 'b', 'і': 'i', 'ї': 'i', 'ј': 'j', 'ѕ': 's', 'ԁ': 'd',
	// Greek lookalikes
	'α': 'a', 'ο': 'o', 'ε': 'e', 'κ': 'k', 'ρ': 'p', 'τ': 't', 'ι': 'i', 'υ': 'u', 'χ': 'x', 'ν': 'v',
	// leetspeak
	'0': 'o', '1': 'i', '3': 'e', '4': 'a', '5': 's', '7': 't', '@': 'a', '$': 's',
}

var cyrillicOf = map[rune]rune{
	// Latin lookalikes
	'a': 'а', 'e': 'е', 'o': 'о', 'p': 'р', 'c': 'с', 'x': 'х', 'y': 'у', 'k': 'к',
	'm': 'м', 't': 'т', 'h': 'н', 'b': 'в',
	// Greek lookalikes
	'α': 'а', 'ο': 'о', 'ε': 'е', 'κ': 'к', 'ρ': 'р', 'τ': 'т', 'χ': 'х',
	// digits and symbols
	'3': 'з', '0': 'о', '6': 'б', '4': 'ч', '@': 'а',
}

// maxRunes bounds the work per word: longer words are cut (a lot name is ≤ 200 runes).
const maxRunes = 256

// word is the normalised form of one word: its two skeletons as run-length encodings.
// The arrays keep a word off the heap.
type word struct {
	n      int  // runes read
	letter bool // at least one letter, '@' or '$' (a number alone is never a word)
	latin  rle
	cyr    rle
}

type rle struct {
	text   [maxRunes * utf8.UTFMax]byte // the collapsed letters, UTF-8
	nText  int
	runes  [maxRunes]rune  // the collapsed letters
	counts [maxRunes]uint8 // length of run i, saturated at 255
	n      int             // runs
}

func (r *rle) bytes() []byte { return r.text[:r.nText] }

func (r *rle) reset() { r.nText, r.n = 0, 0 }

func (r *rle) add(c rune) {
	if r.n > 0 && r.runes[r.n-1] == c {
		if r.counts[r.n-1] < 255 {
			r.counts[r.n-1]++
		}
		return
	}
	if r.n == maxRunes {
		return
	}
	r.nText += utf8.EncodeRune(r.text[r.nText:], c)
	r.runes[r.n] = c
	r.counts[r.n] = 1
	r.n++
}

// load normalises s (one word of the text, or letters joined from a split word).
func (w *word) load(s string) {
	w.n, w.letter = 0, false
	w.latin.reset()
	w.cyr.reset()
	if !isSimple(s) {
		s = norm.NFKC.String(s)
	}
	for _, r := range s {
		if w.n == maxRunes {
			break
		}
		r, ok := lower(r)
		if !ok {
			continue // invisible format character
		}
		if r == '@' || r == '$' || isLetter(r) {
			w.letter = true
		}
		w.n++
		w.latin.add(toLatin(r))
		w.cyr.add(toCyrillic(r))
	}
}

// lower returns r in lower case with "ё" → "е"; false for an invisible format character or
// combining mark (NFKC has already composed precomposable letters such as ё and й).
// ASCII and the basic Cyrillic letters take a fast path.
func lower(r rune) (rune, bool) {
	switch {
	case r < utf8.RuneSelf:
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r, true
	case 'А' <= r && r <= 'Я':
		r += 'а' - 'А'
	case r == 'Ё' || r == 'ё':
		return 'е', true
	case 'а' <= r && r <= 'я':
	case isFormat(r) || unicode.IsMark(r):
		return 0, false
	default:
		r = unicode.ToLower(r)
		if r == 'ё' {
			r = 'е'
		}
	}
	return r, true
}

func isFormat(r rune) bool {
	return r == 0xAD || (r >= 0x600 && unicode.Is(unicode.Cf, r))
}

func isLetter(r rune) bool {
	switch {
	case r < utf8.RuneSelf:
		return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z'
	case 'А' <= r && r <= 'я', r == 'ё', r == 'Ё':
		return true
	}
	return unicode.IsLetter(r)
}

var (
	latinASCII, cyrillicASCII [utf8.RuneSelf]rune
	latinCyr                  [0x100]rune // U+0400..U+04FF
)

func init() {
	for i := range utf8.RuneSelf {
		latinASCII[i], cyrillicASCII[i] = rune(i), rune(i)
	}
	for i := range latinCyr {
		latinCyr[i] = 0x400 + rune(i)
	}
	for from, to := range latinOf {
		switch {
		case from < utf8.RuneSelf:
			latinASCII[from] = to
		case from >= 0x400 && from < 0x500:
			latinCyr[from-0x400] = to
		}
	}
	for from, to := range cyrillicOf {
		if from < utf8.RuneSelf {
			cyrillicASCII[from] = to
		}
	}
}

func toLatin(r rune) rune {
	switch {
	case r < utf8.RuneSelf:
		return latinASCII[r]
	case r >= 0x400 && r < 0x500:
		return latinCyr[r-0x400]
	}
	return mapRune(latinOf, r)
}

func toCyrillic(r rune) rune {
	switch {
	case r < utf8.RuneSelf:
		return cyrillicASCII[r]
	case r >= 0x400 && r < 0x500:
		return r
	}
	return mapRune(cyrillicOf, r)
}

func mapRune(m map[rune]rune, r rune) rune {
	if v, ok := m[r]; ok {
		return v
	}
	return r
}

// isSimple reports whether s is ASCII and basic Cyrillic letters only, which NFKC leaves
// unchanged.
func isSimple(s string) bool {
	for _, r := range s {
		if r >= utf8.RuneSelf && !('А' <= r && r <= 'я') && r != 'ё' && r != 'Ё' {
			return false
		}
	}
	return true
}

func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// isWordRune reports whether r belongs to a word: letters, digits, combining marks, the
// leetspeak symbols @ and $, invisible format characters (so "fu<U+200B>ck" is one word), and
// symbols whose compatibility form is a letter or digit (circled and enclosed letters).
func isWordRune(r rune) bool {
	if r < utf8.RuneSelf {
		return 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9' || r == '@' || r == '$'
	}
	if isLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r) || isFormat(r) {
		return true
	}
	var buf [utf8.UTFMax]byte
	n := utf8.EncodeRune(buf[:], r)
	d := norm.NFKC.Properties(buf[:n]).Decomposition()
	if len(d) == 0 {
		return false
	}
	first, _ := utf8.DecodeRune(d)
	return unicode.IsLetter(first) || unicode.IsDigit(first)
}

// isJoinSeparator: the characters between the letters of a split word ("f.u.c.k").
func isJoinSeparator(r rune) bool {
	return r == '.' || r == '-' || r == '_' || r == '*' || r == ' '
}
