// Package profanity masks swear words in the text of public pages (m5-design §6.2, PD5-13):
// auction names, type labels, lot names and nicknames, in English and Russian. It is pure
// (no I/O after the embedded lists are compiled) and safe for concurrent use.
//
// A word is masked when its normalised form (normalize.go) matches an entry of
// lists/en.txt or lists/ru.txt, or a root of lists/ru_roots.txt, and no entry of
// lists/allow.txt. Three or more single letters separated by ". - _ * space" are joined
// and tested as one word ("f.u.c.k"). Masking keeps the first letter and replaces every
// further letter with "*", keeping the length; punctuation around the word stays.
package profanity

import (
	"bufio"
	"bytes"
	"embed"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"
)

//go:embed lists/*.txt
var listFS embed.FS

// Span is a matched word: the bytes s[Start:End] of the text given to Match.
type Span struct {
	Start, End int
}

// Filter is a compiled set of lists, safe for concurrent use. The zero value masks nothing;
// use Default or New.
type Filter struct {
	block, allow lists
	roots        []root // over the collapsed Cyrillic skeleton
}

// lists are entries indexed by the collapsed skeleton of their script: Latin entries by
// the Latin skeleton, Cyrillic entries by the Cyrillic one.
type lists struct {
	latin, cyr index
}

type index struct {
	whole  map[string][][]uint8 // collapsed text → run lengths of each whole-word entry
	prefix trie                 // prefix entries by collapsed letter
}

// trie holds the prefix entries: walking a word's collapsed letters visits every prefix
// entry it could match, usually after one or two steps.
type trie struct {
	next    map[rune]*trie
	entries [][]uint8 // run lengths of the prefix entries ending here
}

// Lists are the sources of a Filter: one entry per line, "#" comments, "word*" = prefix.
type Lists struct {
	Block []string // en.txt, ru.txt
	Allow []string // allow.txt
	Roots []string // ru_roots.txt: RE2 expressions over the Cyrillic skeleton
}

// wordPool holds scratch words (about 4 KB each): regexp keeps a reference to its input
// for the duration of a match, so a word on the stack would escape on every call.
var wordPool = sync.Pool{New: func() any { return new(word) }}

var (
	defaultOnce   sync.Once
	defaultFilter *Filter
)

// Default returns the filter of the embedded lists, compiled once.
func Default() *Filter {
	defaultOnce.Do(func() {
		var l Lists
		for _, f := range []struct {
			name string
			into *[]string
		}{{"en.txt", &l.Block}, {"ru.txt", &l.Block}, {"allow.txt", &l.Allow}, {"ru_roots.txt", &l.Roots}} {
			b, err := listFS.ReadFile("lists/" + f.name)
			if err != nil {
				panic(err)
			}
			*f.into = append(*f.into, readLines(b)...)
		}
		f, err := New(l)
		if err != nil {
			panic(fmt.Sprintf("profanity: embedded lists: %v", err))
		}
		defaultFilter = f
	})
	return defaultFilter
}

func readLines(b []byte) []string {
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" && !strings.HasPrefix(line, "#") {
			out = append(out, line)
		}
	}
	return out
}

// New compiles lists. An entry must normalise to at least one letter; a root must compile.
func New(l Lists) (*Filter, error) {
	f := &Filter{}
	if err := f.block.add(l.Block); err != nil {
		return nil, fmt.Errorf("block list: %w", err)
	}
	if err := f.allow.add(l.Allow); err != nil {
		return nil, fmt.Errorf("allow list: %w", err)
	}
	for _, r := range l.Roots {
		re, err := regexp.Compile(r)
		if err != nil {
			return nil, fmt.Errorf("root %q: %w", r, err)
		}
		f.roots = append(f.roots, root{re: re, literal: []byte(requiredLiteral(r))})
	}
	return f, nil
}

func (l *lists) add(entries []string) error {
	var w word
	for _, e := range entries {
		e = strings.TrimSpace(e)
		prefix := strings.HasSuffix(e, "*")
		e = strings.TrimSuffix(e, "*")
		w.load(e)
		if !w.letter || w.n == 0 {
			return fmt.Errorf("entry %q has no letter", e)
		}
		ix, sk := &l.latin, &w.latin
		if strings.ContainsFunc(e, isCyrillic) {
			ix, sk = &l.cyr, &w.cyr
		}
		ix.add(sk, prefix)
	}
	return nil
}

func isCyrillic(r rune) bool { return r >= 0x0400 && r <= 0x04FF }

func (ix *index) add(sk *rle, prefix bool) {
	key := string(sk.bytes())
	counts := append([]uint8(nil), sk.counts[:sk.n]...)
	if !prefix {
		if ix.whole == nil {
			ix.whole = map[string][][]uint8{}
		}
		ix.whole[key] = append(ix.whole[key], counts)
		return
	}
	node := &ix.prefix
	for i := range sk.n {
		r := sk.runes[i]
		if node.next == nil {
			node.next = map[rune]*trie{}
		}
		child := node.next[r]
		if child == nil {
			child = &trie{}
			node.next[r] = child
		}
		node = child
	}
	node.entries = append(node.entries, counts)
}

// matches reports whether the skeleton matches an entry: the same collapsed letters (or a
// prefix entry's letters at the start) with every run at least as long as the entry's.
func (ix *index) matches(sk *rle) bool {
	if sk.n == 0 {
		return false
	}
	for _, c := range ix.whole[string(sk.bytes())] {
		if runsCover(sk.counts[:sk.n], c) {
			return true
		}
	}
	node := &ix.prefix
	for i := 0; i < sk.n && node.next != nil; i++ {
		if node = node.next[sk.runes[i]]; node == nil {
			return false
		}
		for _, c := range node.entries {
			if runsCover(sk.counts[:i+1], c) {
				return true
			}
		}
	}
	return false
}

func runsCover(have, want []uint8) bool {
	for i, w := range want {
		if have[i] < w {
			return false
		}
	}
	return true
}

func (l *lists) matches(w *word) bool {
	return l.latin.matches(&w.latin) || l.cyr.matches(&w.cyr)
}

// bad reports whether the word s is to be masked.
func (f *Filter) bad(w *word, s string) bool {
	w.load(s)
	if !w.letter {
		return false
	}
	if f.allow.matches(w) {
		return false
	}
	if f.block.matches(w) {
		return true
	}
	sk := w.cyr.bytes()
	for _, r := range f.roots {
		if bytes.Contains(sk, r.literal) && r.re.Match(sk) {
			return true
		}
	}
	return false
}

// root is one line of ru_roots.txt with a literal every match contains, so the regular
// expression only runs on the few words that contain it (Clean's cost budget).
type root struct {
	re      *regexp.Regexp
	literal []byte // "" = run the expression on every word
}

// requiredLiteral returns the longest literal that is a top-level part of the expression
// (so every match contains it), or "".
func requiredLiteral(expr string) string {
	re, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return ""
	}
	re = re.Simplify()
	parts := []*syntax.Regexp{re}
	if re.Op == syntax.OpConcat {
		parts = re.Sub
	}
	best := ""
	for _, p := range parts {
		if p.Op == syntax.OpLiteral && p.Flags&syntax.FoldCase == 0 && len(string(p.Rune)) > len(best) {
			best = string(p.Rune)
		}
	}
	return best
}

// Match returns the spans of the words to mask in s, in order. nil when nothing matches.
func (f *Filter) Match(s string) []Span {
	var out []Span
	f.scan(s, func(sp Span) { out = append(out, sp) })
	return out
}

// Clean returns s with every matched word masked: its first letter followed by one "*" per
// further character ("fuck" → "f***", "сука" → "с***"). It returns s itself, without
// allocating, when nothing matches.
func (f *Filter) Clean(s string) string {
	var b []byte
	last := 0
	f.scan(s, func(sp Span) {
		if b == nil {
			b = make([]byte, 0, len(s))
		}
		b = append(b, s[last:sp.Start]...)
		b = appendMasked(b, s[sp.Start:sp.End])
		last = sp.End
	})
	if b == nil {
		return s
	}
	return string(append(b, s[last:]...))
}

// appendMasked keeps the word's first visible character and replaces the others by "*";
// invisible format characters before it are kept as they are.
func appendMasked(b []byte, w string) []byte {
	first := true
	for _, r := range w {
		switch {
		case first && isInvisible(r):
			b = utf8.AppendRune(b, r)
		case first:
			b = utf8.AppendRune(b, r)
			first = false
		default:
			b = append(b, '*')
		}
	}
	return b
}

func isInvisible(r rune) bool { return unicode.Is(unicode.Cf, r) }

// scan calls emit for every span to mask, in order.
func (f *Filter) scan(s string, emit func(Span)) {
	w := wordPool.Get().(*word)
	defer wordPool.Put(w)
	// run: consecutive single-rune words separated by short runs of join separators.
	var (
		runStart, runEnd, runLen int
		runBuf                   [64]byte
		sepLen                   int // separator runes since the last word of the run
	)
	runText := runBuf[:0]
	flushRun := func() {
		if runLen >= 3 && f.bad(w, string(runText)) {
			emit(Span{runStart, runEnd})
		}
		runLen, runText = 0, runText[:0]
	}
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !isWordRune(r) {
			if runLen > 0 {
				if isJoinSeparator(r) && sepLen < 3 {
					sepLen++
				} else {
					flushRun()
				}
			}
			i += size
			continue
		}
		start := i
		runes := 0
		for i < len(s) {
			r, size := utf8.DecodeRuneInString(s[i:])
			if !isWordRune(r) {
				break
			}
			i += size
			if r < utf8.RuneSelf || (!isFormat(r) && !unicode.IsMark(r)) {
				runes++
			}
		}
		tok := s[start:i]
		if runes == 1 {
			if runLen == 0 {
				runStart = start
			}
			runEnd = i
			runLen++
			runText = append(runText, tok...)
			sepLen = 0
			continue
		}
		if runLen > 0 {
			flushRun()
		}
		if f.bad(w, tok) {
			emit(Span{start, i})
		}
	}
	if runLen > 0 {
		flushRun()
	}
}
