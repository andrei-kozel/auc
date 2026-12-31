package enrich

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"auc/backend/internal/catalog"
)

func TestParseIdentification(t *testing.T) {
	got, err := parseIdentification(`{"candidates":[
		{"title":" Hades ","originalTitle":"","kind":"games","year":2020,"confidence":0.4},
		{"title":"Stray","originalTitle":"","kind":"games","year":0,"confidence":0.9},
		{"title":"\u202eEvil\u0000 name","originalTitle":"","kind":"movies","year":12,"confidence":0.3},
		{"title":"Fourth","originalTitle":"","kind":"anime","year":2001,"confidence":0.2}]}`)
	if err != nil {
		t.Fatal(err)
	}
	want := []Candidate{
		{Title: "Stray", Kind: catalog.KindGames, Confidence: 0.9},
		{Title: "Hades", Kind: catalog.KindGames, Year: 2020, Confidence: 0.4},
		{Title: "Evil name", Kind: catalog.KindMovies, Confidence: 0.3},
	}
	if !reflect.DeepEqual(got.Candidates, want) {
		t.Errorf("candidates = %+v, want %+v", got.Candidates, want)
	}
	if got, err := parseIdentification(`{"candidates":[]}`); err != nil || len(got.Candidates) != 0 {
		t.Errorf("nothing recognised: %+v, %v", got, err)
	}
	for name, raw := range map[string]string{
		"not json": `sorry`, "empty": ``, "null": `null`, "no list": `{}`, "two values": `{"candidates":[]}{}`,
		"kind":       `{"candidates":[{"title":"a","originalTitle":"","kind":"books","year":0,"confidence":0.5}]}`,
		"confidence": `{"candidates":[{"title":"a","originalTitle":"","kind":"games","year":0,"confidence":1.5}]}`,
		"no title":   `{"candidates":[{"title":" ","originalTitle":"","kind":"games","year":0,"confidence":0.5}]}`,
		"long title": `{"candidates":[{"title":"` + strings.Repeat("a", 300) + `","originalTitle":"","kind":"games","year":0,"confidence":0.5}]}`,
	} {
		if _, err := parseIdentification(raw); !errors.Is(err, ErrInvalidOutput) {
			t.Errorf("%s: err = %v, want ErrInvalidOutput", name, err)
		}
	}
}

func TestParseVerdicts(t *testing.T) {
	rules := []Rule{{ID: "a", Text: "x", Hard: true}, {ID: "b", Text: "y", Weight: 5}, {ID: "c", Text: "z", Weight: 5}, {ID: "d", Text: "w", Weight: 1}}
	facts := catalog.Facts{Genres: []string{"horror"}, Stores: []string{"epic"}}
	got, err := parseVerdicts(`{"verdicts":[
		{"rule":3,"result":"fail","factKey":"runtimeMin","value":"about 40 h"},
		{"rule":1,"result":"fail","factKey":"genres","value":"horror"},
		{"rule":1,"result":"pass","factKey":"genres","value":"again"},
		{"rule":2,"result":"fail","factKey":"stores","value":"not on Steam"},
		{"rule":9,"result":"pass","factKey":"","value":"no such rule"}]}`, rules, facts)
	if err != nil {
		t.Fatal(err)
	}
	want := []Verdict{
		{RuleID: "a", Result: ResultFail, FactKey: "genres", Value: "horror"},
		// A store we hold no id for is unknown, not "not sold there" (m6-design §4).
		{RuleID: "b", Result: ResultFail, Value: "not on Steam"},
		// A fact we did not send is no basis: an estimate.
		{RuleID: "c", Result: ResultFail, Value: "about 40 h"},
		{RuleID: "d", Result: ResultUnknown},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("verdicts = %+v\nwant %+v", got, want)
	}
	long, err := parseVerdicts(`{"verdicts":[{"rule":1,"result":"pass","factKey":"","value":"`+strings.Repeat("я", 60)+`"}]}`, rules[:1], facts)
	if err != nil || len([]rune(long[0].Value)) != MaxValueLength {
		t.Errorf("long value: %+v, %v", long, err)
	}
	for _, raw := range []string{``, `{}`, `{"verdicts":[{"rule":1,"result":"maybe","factKey":"","value":""}]}`} {
		if _, err := parseVerdicts(raw, rules, facts); !errors.Is(err, ErrInvalidOutput) {
			t.Errorf("%q: err = %v, want ErrInvalidOutput", raw, err)
		}
	}
}
