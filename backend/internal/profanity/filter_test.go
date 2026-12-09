package profanity

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestClean(t *testing.T) {
	tests := []struct{ in, want string }{
		// masking (PD5-13): first letter + one "*" per further character, punctuation kept
		{"fuck", "f***"},
		{"Fuck this!", "F*** this!"},
		{"what the fuck?!", "what the f***?!"},
		{"сука", "с***"},
		{"Ну ты и СУКА.", "Ну ты и С***."},
		{"(пиздец)", "(п*****)"},
		{"нахуй", "н****"},
		{"motherfucker", "m***********"},
		// whole word vs prefix entries
		{"fucking great", "f****** great"},
		{"shitty game", "s***** game"},
		{"ass", "a**"},
		{"as is", "as is"},
		{"class", "class"},
		{"assassin", "assassin"},
		{"Assassin's Creed", "Assassin's Creed"},
		{"cocktail party", "cocktail party"},
		{"Dickens", "Dickens"},
		{"Scunthorpe United", "Scunthorpe United"},
		{"shiitake", "shiitake"},
		// homoglyphs: Latin in Russian words, Cyrillic in English words
		{"cyka", "c***"},
		{"xуй", "x**"},
		{"fuсk", "f***"}, // Cyrillic с
		{"ЅНІТ", "Ѕ***"}, // Cyrillic lookalikes in upper case
		// leetspeak
		{"sh1t", "s***"},
		{"f4g", "f**"},
		{"b!tch", "b!tch"}, // "!" splits the word: not caught (documented limit)
		{"$hit", "$***"},
		{"@ss", "@**"},
		{"6ля", "6**"},
		{"пи3да", "п****"},
		// numbers alone are never words
		{"455", "455"},
		{"5318008", "5318008"},
		// repeats
		{"fuuuuuck", "f*******"},
		{"сууукааа", "с*******"},
		{"blyaaaat", "b*******"},
		// split letters
		{"f.u.c.k", "f******"},
		{"f u c k you", "f****** you"},
		{"х-у-й", "х****"},
		{"a b c", "a b c"},
		// invisible characters and combining marks inside a word or split-letter run
		{"fu\u200bck", "f****"},
		{"су\u00adка", "с****"},
		{"f\u0338uck", "f****"},
		{"f\u200b.u.c.k", "f*******"},
		{"f\u0338.u.c.k", "f*******"},
		// NFKC: full-width and circled letters
		{"ｆｕｃｋ", "ｆ***"},
		{"ⓕⓤⓒⓚ", "ⓕ***"},
		// ё → е
		{"ёбаный", "ё*****"},
		// nicknames
		{"xXx_killer_xXx", "xXx_killer_xXx"},
		{"xX_fuckboy_Xx", "xX_f******_Xx"},
		{"Ninja", "Ninja"},
		// Russian roots anchored with a prefix list; allow list
		{"корабля", "корабля"},
		{"рубля", "рубля"},
		{"оскорблять", "оскорблять"},
		{"небо", "небо"},
		{"себе", "себе"},
		{"застрахуйте", "застрахуйте"},
		{"мандарин", "мандарин"},
		{"манда", "м****"},
		{"бляха-муха", "бляха-муха"},
		{"блять", "б****"},
		{"заебал", "з*****"},
		{"долбоёб", "д******"},
		{"мудрый", "мудрый"},
		{"мудак", "м****"},
		{"Ебург", "Ебург"},
		{"", ""},
	}
	f := Default()
	for _, tc := range tests {
		if got := f.Clean(tc.in); got != tc.want {
			t.Errorf("Clean(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if utf8.RuneCountInString(f.Clean(tc.in)) != utf8.RuneCountInString(tc.in) {
			t.Errorf("Clean(%q) changed the length", tc.in)
		}
	}
}

func TestMatchSpans(t *testing.T) {
	f := Default()
	s := "ok fuck ok сука f.u.c.k"
	got := f.Match(s)
	want := []string{"fuck", "сука", "f.u.c.k"}
	if len(got) != len(want) {
		t.Fatalf("Match = %v", got)
	}
	for i, sp := range got {
		if s[sp.Start:sp.End] != want[i] {
			t.Errorf("span %d = %q, want %q", i, s[sp.Start:sp.End], want[i])
		}
	}
	if f.Match("nothing here") != nil {
		t.Error("Match of a clean text is not nil")
	}
}

func TestCleanUnchangedIsSameString(t *testing.T) {
	f := Default()
	s := strings.Repeat("Hollow Knight Silksong ", 3)
	if allocs := testing.AllocsPerRun(100, func() { _ = f.Clean(s) }); allocs != 0 {
		t.Errorf("Clean of a clean text allocates %v times", allocs)
	}
}

func TestNewRejectsBadLists(t *testing.T) {
	if _, err := New(Lists{Block: []string{"123"}}); err == nil {
		t.Error("an entry without letters must be refused")
	}
	if _, err := New(Lists{Roots: []string{"("}}); err == nil {
		t.Error("a bad root must be refused")
	}
	f, err := New(Lists{Block: []string{"foo*", "bar"}, Allow: []string{"food"}})
	if err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"foo": "f**", "fooo": "f***", "food": "food", "foobar": "f*****", "bar": "b**", "barn": "barn"} {
		if got := f.Clean(in); got != want {
			t.Errorf("custom Clean(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDefaultListsLoad(t *testing.T) {
	f := Default()
	if len(f.block.latin.whole) < 50 || len(f.block.latin.prefix.next) < 10 || len(f.block.cyr.whole) < 40 ||
		len(f.block.cyr.prefix.next) < 5 || len(f.roots) < 10 {
		t.Fatalf("lists look empty: %d/%d latin, %d/%d cyrillic, %d roots", len(f.block.latin.whole),
			len(f.block.latin.prefix.next), len(f.block.cyr.whole), len(f.block.cyr.prefix.next), len(f.roots))
	}
	for _, r := range f.roots {
		if len(r.literal) == 0 {
			t.Errorf("root %s has no required literal: it runs on every word", r.re)
		}
	}
}
