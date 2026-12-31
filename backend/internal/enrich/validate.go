package enrich

import (
	"cmp"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"auc/backend/internal/catalog"
)

// decodeOne reads exactly one JSON value. The error says nothing about the text, which can
// repeat the viewer's message.
func decodeOne(text string, v any) error {
	dec := json.NewDecoder(strings.NewReader(text))
	if err := dec.Decode(v); err != nil {
		return ErrInvalidOutput
	}
	if _, err := dec.Token(); err != io.EOF {
		return ErrInvalidOutput
	}
	return nil
}

// cleanLine drops control and format characters (bidi overrides) and collapses spaces.
func cleanLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if !unicode.IsSpace(r) && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r)) {
			return -1
		}
		return r
	}, s)), " ")
}

func parseIdentification(text string) (Identification, error) {
	var out struct {
		Candidates *[]struct {
			Title         string       `json:"title"`
			OriginalTitle string       `json:"originalTitle"`
			Kind          catalog.Kind `json:"kind"`
			Year          int          `json:"year"`
			Confidence    float64      `json:"confidence"`
		} `json:"candidates"`
	}
	if err := decodeOne(text, &out); err != nil {
		return Identification{}, err
	}
	if out.Candidates == nil {
		return Identification{}, ErrInvalidOutput
	}
	var id Identification
	for _, c := range *out.Candidates {
		title, orig := cleanLine(c.Title), cleanLine(c.OriginalTitle)
		if title == "" || utf8.RuneCountInString(title) > MaxTitleLength || utf8.RuneCountInString(orig) > MaxTitleLength ||
			!c.Kind.Valid() || c.Confidence < 0 || c.Confidence > 1 {
			return Identification{}, ErrInvalidOutput
		}
		if c.Year < 1870 || c.Year > 2100 {
			c.Year = 0
		}
		id.Candidates = append(id.Candidates, Candidate{title, orig, c.Kind, c.Year, c.Confidence})
	}
	slices.SortStableFunc(id.Candidates, func(a, b Candidate) int { return cmp.Compare(b.Confidence, a.Confidence) })
	id.Candidates = id.Candidates[:min(len(id.Candidates), MaxCandidates)]
	return id, nil
}

// parseVerdicts returns one verdict per rule, in rule order. The first verdict for a rule
// counts, one for a rule that does not exist is dropped and a missing one is unknown.
func parseVerdicts(text string, rules []Rule, facts catalog.Facts) ([]Verdict, error) {
	var out struct {
		Verdicts *[]struct {
			Rule    int    `json:"rule"`
			Result  Result `json:"result"`
			FactKey string `json:"factKey"`
			Value   string `json:"value"`
		} `json:"verdicts"`
	}
	if err := decodeOne(text, &out); err != nil {
		return nil, err
	}
	if out.Verdicts == nil {
		return nil, ErrInvalidOutput
	}
	sent := sentFacts(facts)
	verdicts := make([]Verdict, len(rules))
	for i, r := range rules {
		verdicts[i] = Verdict{RuleID: r.ID, Result: ResultUnknown}
	}
	seen := map[int]bool{}
	for _, v := range *out.Verdicts {
		switch v.Result {
		case ResultPass, ResultPartly, ResultFail, ResultUnknown:
		default:
			return nil, ErrInvalidOutput
		}
		if v.Rule < 1 || v.Rule > len(rules) || seen[v.Rule] {
			continue
		}
		seen[v.Rule] = true
		value := []rune(cleanLine(v.Value))
		key := v.FactKey
		// A fact we did not send is no basis. Nor does a store missing from our list prove
		// that the title is not sold there.
		if !sent[key] || (key == "stores" && v.Result == ResultFail) {
			key = ""
		}
		verdicts[v.Rule-1] = Verdict{
			RuleID: rules[v.Rule-1].ID, Result: v.Result, FactKey: key,
			Value: strings.TrimSpace(string(value[:min(len(value), MaxValueLength)])),
		}
	}
	return verdicts, nil
}

// sentFacts are the keys of facts that have a value.
func sentFacts(facts catalog.Facts) map[string]bool {
	var m map[string]any
	_ = json.Unmarshal([]byte(toJSON(facts)), &m)
	out := map[string]bool{}
	for k := range m {
		out[k] = true
	}
	return out
}
