package enrich

import (
	"errors"
	"fmt"
	"unicode/utf8"
)

// Route is where a checked bid goes.
type Route string

// Routes.
const (
	RouteAdd      Route = "add"      // onto the wheel
	RouteReview   Route = "review"   // a person decides
	RouteRejected Route = "rejected" // suggested for a refund
	RouteLinks    Route = "links"    // a sure title, but no rules: only its links
)

// Thresholds split the scores: from AddFrom up a bid is added, up to RejectUpTo it is
// suggested for a refund, in between a person decides.
type Thresholds struct{ AddFrom, RejectUpTo int }

// DefaultThresholds apply until the streamer sets their own.
var DefaultThresholds = Thresholds{AddFrom: 7, RejectUpTo: 3}

// Valid reports whether 1 ≤ RejectUpTo < AddFrom ≤ 10.
func (t Thresholds) Valid() bool {
	return 1 <= t.RejectUpTo && t.RejectUpTo < t.AddFrom && t.AddFrom <= 10
}

// Starting values; the eval sets them (m6-design §6).
const (
	sureConfidence = 0.75
	sureGap        = 0.15
)

// SureMatch reports whether the first of c, sorted by confidence, is clearly the title meant.
func SureMatch(c []Candidate) bool {
	const epsilon = 1e-9 // 0.90 - 0.75 is not exactly 0.15
	return len(c) > 0 && c[0].Confidence >= sureConfidence &&
		(len(c) == 1 || c[0].Confidence-c[1].Confidence >= sureGap-epsilon)
}

// Judged is a title's result against the rules.
type Judged struct {
	Score        int       // 1..10, 0 = none
	NeedsReview  bool      // a hard rule is not clearly met
	HardFail     bool      // a catalogue fact breaks a hard rule
	UsesEstimate bool      // at least one verdict rests on the model's own knowledge
	Verdicts     []Verdict // one per rule, in rule order
}

// Score computes the score from the verdicts:
//
//	round(1 + 9 × Σ(weight × value) / Σ weight), pass = 1, partly = 0.5, fail = 0
//
// over the soft rules, leaving out unknown ones. A hard rule broken by a catalogue fact gives 1.
// The model never sees or sets the score (rule A5).
func Score(rules []Rule, verdicts []Verdict) Judged {
	byRule := make(map[string]Verdict, len(verdicts))
	for _, v := range verdicts {
		byRule[v.RuleID] = v
	}
	j := Judged{Verdicts: make([]Verdict, 0, len(rules))}
	halves, weights, hardRules := 0, 0, 0 // halves = Σ weight × value × 2
	for _, r := range rules {
		v, ok := byRule[r.ID]
		if !ok {
			v = Verdict{RuleID: r.ID, Result: ResultUnknown}
		}
		j.Verdicts = append(j.Verdicts, v)
		known := v.Result != ResultUnknown
		j.UsesEstimate = j.UsesEstimate || (known && v.FactKey == "")
		if r.Hard {
			hardRules++
			switch {
			case v.Result == ResultFail && v.FactKey != "":
				j.HardFail = true
			case v.Result != ResultPass:
				j.NeedsReview = true
			}
			continue
		}
		if !known {
			continue
		}
		weights += r.Weight
		switch v.Result {
		case ResultPass:
			halves += 2 * r.Weight
		case ResultPartly:
			halves += r.Weight
		}
	}
	switch {
	case j.HardFail:
		j.Score = 1
	case weights > 0:
		// The formula in whole numbers, rounding halves up.
		j.Score = (3*weights + 9*halves) / (2 * weights)
	case hardRules > 0 && !j.NeedsReview:
		j.Score = 10
	}
	return j
}

// Decide routes a bid. sureMatch comes from SureMatch; sameType says whether the title has the
// type the auction collects.
func Decide(j Judged, hasRules, sureMatch, sameType bool, t Thresholds) Route {
	switch {
	case !sureMatch || !sameType: // perhaps not what the viewer meant, so no verdict on it
		return RouteReview
	case !hasRules:
		return RouteLinks
	case j.HardFail:
		return RouteRejected
	case j.NeedsReview || j.Score == 0:
		return RouteReview
	case j.Score >= t.AddFrom:
		return RouteAdd
	case j.Score <= t.RejectUpTo:
		return RouteRejected
	}
	return RouteReview
}

// ValidateRules checks the rules a streamer wrote for one type.
func ValidateRules(rules []Rule) error {
	if len(rules) > MaxRules {
		return fmt.Errorf("at most %d rules per type", MaxRules)
	}
	seen := make(map[string]bool, len(rules))
	for i, r := range rules {
		switch {
		case r.ID == "" || seen[r.ID]:
			return errors.New("every rule needs its own id")
		case cleanLine(r.Text) == "":
			return fmt.Errorf("rule %d has no text", i+1)
		case utf8.RuneCountInString(r.Text) > MaxRuleLength:
			return fmt.Errorf("rule %d is longer than %d characters", i+1, MaxRuleLength)
		case !r.Hard && (r.Weight < 1 || r.Weight > MaxWeight):
			return fmt.Errorf("rule %d needs a weight from 1 to %d", i+1, MaxWeight)
		}
		seen[r.ID] = true
	}
	return nil
}
