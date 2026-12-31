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

// parseVerdicts returns one verdict per rule, in rule order. An answer without a verdict for
// every rule is not usable: a rule left out would count as unknown.
func parseVerdicts(text string, rules []Rule, facts catalog.Facts) ([]Verdict, error) {
	var out map[string]*struct {
		FactKey string  `json:"factKey"`
		Value   string  `json:"value"`
		Compare string  `json:"compare"`
		Amount  float64 `json:"amount"`
		Limit   float64 `json:"limit"`
		Result  Result  `json:"result"`
	}
	if err := decodeOne(text, &out); err != nil {
		return nil, err
	}
	sent := sentFacts(facts)
	verdicts := make([]Verdict, len(rules))
	for i, r := range rules {
		v := out[ruleKey(i)]
		if v == nil {
			return nil, ErrInvalidOutput
		}
		switch v.Result {
		case ResultPass, ResultPartly, ResultFail, ResultUnknown:
		default:
			return nil, ErrInvalidOutput
		}
		key := v.FactKey
		fact, known := sent[key]
		if number, ok := fact.(float64); ok && v.Compare != "none" && v.Amount != number {
			known = false // it compared another number than the fact
		}
		result := compared(v.Compare, v.Amount, v.Limit, v.Result, known)
		// A fact we did not send is no basis. Nor does a store missing from our list prove
		// that the title is not sold there.
		if !known || (key == "stores" && result == ResultFail) {
			key = ""
		}
		value := []rune(cleanLine(v.Value))
		verdicts[i] = Verdict{
			RuleID: r.ID, Result: result, FactKey: key,
			Value: strings.TrimSpace(string(value[:min(len(value), MaxValueLength)])),
		}
	}
	return verdicts, nil
}

// compared decides a rule about a number: models read numbers well and compare them badly.
// "Partly" stays for an estimate, which is often a range, and so does "unknown".
func compared(op string, amount, limit float64, said Result, fact bool) Result {
	if limit <= 0 || amount <= 0 || (!fact && said != ResultPass && said != ResultFail) {
		return said
	}
	var met bool
	switch op {
	case "atLeast":
		met = amount >= limit
	case "atMost":
		met = amount <= limit
	case "over":
		met = amount > limit
	case "under":
		met = amount < limit
	default:
		return said
	}
	if met {
		return ResultPass
	}
	return ResultFail
}

// sentFacts are the facts that have a value, by key.
func sentFacts(facts catalog.Facts) map[string]any {
	var m map[string]any
	_ = json.Unmarshal([]byte(toJSON(facts)), &m)
	return m
}
