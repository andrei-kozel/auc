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
	got, err := parseVerdicts(`{
		"r3":{"factKey":"runtimeMin","value":"about 40 h","compare":"none","amount":0,"limit":0,"result":"fail"},
		"r1":{"factKey":"genres","value":"horror","compare":"none","amount":0,"limit":0,"result":"fail"},
		"r2":{"factKey":"stores","value":"not on Steam","compare":"none","amount":0,"limit":0,"result":"fail"},
		"r4":{"factKey":"","value":"","compare":"none","amount":0,"limit":0,"result":"unknown"},
		"r9":{"factKey":"","value":"no such rule","compare":"none","amount":0,"limit":0,"result":"pass"}}`, rules, facts)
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
	long, err := parseVerdicts(`{"r1":{"result":"pass","factKey":"","value":"`+strings.Repeat("я", 60)+`"}}`, rules[:1], facts)
	if err != nil || len([]rune(long[0].Value)) != MaxValueLength {
		t.Errorf("long value: %+v, %v", long, err)
	}
	for _, raw := range []string{``, `{}`, `[]`, `{"r1":{"result":"pass"},"r2":{"result":"pass"},"r3":null,"r4":{"result":"pass"}}`,
		`{"r1":{"result":"pass"},"r2":{"result":"pass"},"r3":{"result":"pass"}}`, // the last rule is left out
		`{"r1":{"result":"maybe"},"r2":{"result":"pass"},"r3":{"result":"pass"},"r4":{"result":"pass"}}`} {
		if _, err := parseVerdicts(raw, rules, facts); !errors.Is(err, ErrInvalidOutput) {
			t.Errorf("%q: err = %v, want ErrInvalidOutput", raw, err)
		}
	}
}

// The server compares numbers itself (QA: "201 min" passed "not longer than 3 hours").
func TestNumberRules(t *testing.T) {
	facts := catalog.Facts{Year: 2004, RuntimeMin: 201}
	for name, tc := range map[string]struct {
		answer string
		want   Result
		key    string
	}{
		"a fact beats the model":     {`"factKey":"runtimeMin","compare":"atMost","amount":201,"limit":180,"result":"pass"`, ResultFail, "runtimeMin"},
		"also when it was unsure":    {`"factKey":"year","compare":"atLeast","amount":2004,"limit":2005,"result":"unknown"`, ResultFail, "year"},
		"the limit itself":           {`"factKey":"year","compare":"atLeast","amount":2004,"limit":2004,"result":"fail"`, ResultPass, "year"},
		"over":                       {`"factKey":"year","compare":"over","amount":2004,"limit":2004,"result":"pass"`, ResultFail, "year"},
		"under":                      {`"factKey":"year","compare":"under","amount":2004,"limit":2005,"result":"fail"`, ResultPass, "year"},
		"an estimate":                {`"factKey":"","compare":"atMost","amount":10,"limit":5,"result":"pass"`, ResultFail, ""},
		"an estimate that is unsure": {`"factKey":"","compare":"atMost","amount":10,"limit":5,"result":"partly"`, ResultPartly, ""},
		"not the number of the fact": {`"factKey":"runtimeMin","compare":"atMost","amount":50,"limit":60,"result":"pass"`, ResultPass, ""},
		"no number":                  {`"factKey":"year","compare":"none","amount":0,"limit":0,"result":"fail"`, ResultFail, "year"},
		"no limit":                   {`"factKey":"year","compare":"atMost","amount":2004,"limit":0,"result":"pass"`, ResultPass, "year"},
	} {
		got, err := parseVerdicts(`{"r1":{"value":"",`+tc.answer+`}}`, []Rule{{ID: "a"}}, facts)
		if err != nil || got[0].Result != tc.want || got[0].FactKey != tc.key {
			t.Errorf("%s: %+v, %v; want %s from %q", name, got, err, tc.want, tc.key)
		}
	}
}

// Models answer in the order of the schema, so the result comes after what it rests on.
func TestJudgeSchema(t *testing.T) {
	raw := toJSON(judgeSchema(11))
	last := -1
	for _, name := range []string{`"r1":`, `"r2":`, `"r10":`, `"r11":`} {
		at := strings.Index(raw, name)
		if at <= last {
			t.Fatalf("%s is missing or out of order: %s", name, raw)
		}
		last = at
	}
	if !strings.Contains(raw, `"required":["r1","r2","r3","r4","r5","r6","r7","r8","r9","r10","r11"]`) ||
		strings.Index(raw, `"result":{`) < strings.Index(raw, `"amount":{`) || strings.Index(raw, `"amount":{`) < strings.Index(raw, `"value":{`) {
		t.Fatalf("schema = %s", raw)
	}
}
