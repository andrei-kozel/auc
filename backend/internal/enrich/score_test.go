package enrich

import (
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
)

func TestScoreAndDecide(t *testing.T) {
	hard := func(id string) Rule { return Rule{ID: id, Text: id, Hard: true} }
	soft := func(id string, w int) Rule { return Rule{ID: id, Text: id, Weight: w} }
	fact := func(id string, r Result) Verdict { return Verdict{RuleID: id, Result: r, FactKey: "genres"} }
	guess := func(id string, r Result) Verdict { return Verdict{RuleID: id, Result: r} }
	for name, tc := range map[string]struct {
		rules    []Rule
		verdicts []Verdict
		score    int
		route    Route
	}{
		"design example":                {[]Rule{soft("single", 5), soft("short", 7)}, []Verdict{fact("single", ResultPass), guess("short", ResultFail)}, 5, RouteReview},
		"hard fail from a fact":         {[]Rule{hard("a"), soft("b", 10)}, []Verdict{fact("a", ResultFail), fact("b", ResultPass)}, 1, RouteRejected},
		"hard fail as an estimate":      {[]Rule{hard("a"), soft("b", 10)}, []Verdict{guess("a", ResultFail), fact("b", ResultPass)}, 10, RouteReview},
		"estimate with a low score":     {[]Rule{hard("a"), soft("b", 10)}, []Verdict{guess("a", ResultFail), fact("b", ResultFail)}, 1, RouteReview},
		"hard unknown":                  {[]Rule{hard("a"), soft("b", 10)}, []Verdict{guess("a", ResultUnknown), fact("b", ResultPass)}, 10, RouteReview},
		"hard partly":                   {[]Rule{hard("a"), soft("b", 10)}, []Verdict{fact("a", ResultPartly), fact("b", ResultPass)}, 10, RouteReview},
		"only hard rules, all pass":     {[]Rule{hard("a"), hard("b")}, []Verdict{fact("a", ResultPass), guess("b", ResultPass)}, 10, RouteAdd},
		"only hard rules, one unknown":  {[]Rule{hard("a"), hard("b")}, []Verdict{fact("a", ResultPass), guess("b", ResultUnknown)}, 0, RouteReview},
		"soft unknown, hard pass":       {[]Rule{hard("a"), soft("b", 3)}, []Verdict{fact("a", ResultPass), guess("b", ResultUnknown)}, 10, RouteAdd},
		"all soft unknown, no hard":     {[]Rule{soft("a", 3), soft("b", 3)}, []Verdict{guess("a", ResultUnknown), guess("b", ResultUnknown)}, 0, RouteReview},
		"unknown leaves both sums":      {[]Rule{soft("a", 3), soft("b", 10)}, []Verdict{fact("a", ResultPass), guess("b", ResultUnknown)}, 10, RouteAdd},
		"partly is half":                {[]Rule{soft("a", 1)}, []Verdict{fact("a", ResultPartly)}, 6, RouteReview}, // 5.5
		"add from 7":                    {[]Rule{soft("a", 2), soft("b", 1)}, []Verdict{fact("a", ResultPass), fact("b", ResultFail)}, 7, RouteAdd},
		"soft rules suggest a refund":   {[]Rule{soft("a", 1), soft("b", 4)}, []Verdict{fact("a", ResultPass), fact("b", ResultFail)}, 3, RouteRejected},
		"a missing verdict is unknown":  {[]Rule{hard("a")}, nil, 0, RouteReview},
		"verdicts are matched by id":    {[]Rule{soft("a", 9), soft("b", 1)}, []Verdict{fact("b", ResultFail), fact("a", ResultPass)}, 9, RouteAdd},
		"no rules: only links are used": {nil, nil, 0, RouteLinks},
	} {
		j := Score(tc.rules, tc.verdicts)
		if j.Score != tc.score {
			t.Errorf("%s: score = %d, want %d", name, j.Score, tc.score)
		}
		if got := Decide(j, len(tc.rules) > 0, true, true, DefaultThresholds); got != tc.route {
			t.Errorf("%s: route = %s, want %s", name, got, tc.route)
		}
		if len(j.Verdicts) != len(tc.rules) {
			t.Errorf("%s: %d verdicts for %d rules", name, len(j.Verdicts), len(tc.rules))
		}
	}
	if !Score([]Rule{soft("a", 1)}, []Verdict{guess("a", ResultPass)}).UsesEstimate || Score([]Rule{soft("a", 1)}, []Verdict{fact("a", ResultPass)}).UsesEstimate ||
		Score([]Rule{soft("a", 1)}, []Verdict{guess("a", ResultUnknown)}).UsesEstimate {
		t.Error("UsesEstimate is wrong")
	}
}

func TestDecideNeedsTheRightTitle(t *testing.T) {
	for _, j := range []Judged{{Score: 10}, {Score: 1, HardFail: true}} {
		if got := Decide(j, true, false, true, DefaultThresholds); got != RouteReview {
			t.Errorf("unsure title, %+v: %s", j, got)
		}
		if got := Decide(j, true, true, false, DefaultThresholds); got != RouteReview {
			t.Errorf("other type, %+v: %s", j, got)
		}
	}
	// Without rules an unsure title must not reach the wheel through the auto-add setting.
	if a, b := Decide(Judged{}, false, false, true, DefaultThresholds), Decide(Judged{}, false, true, false, DefaultThresholds); a != RouteReview || b != RouteReview {
		t.Errorf("no rules: unsure %s, other type %s", a, b)
	}
	if got := Decide(Judged{Score: 7}, true, true, true, Thresholds{AddFrom: 8, RejectUpTo: 7}); got != RouteRejected {
		t.Errorf("own thresholds: %s", got)
	}
}

func TestSureMatch(t *testing.T) {
	for _, tc := range []struct {
		c    []float64
		want bool
	}{
		{nil, false}, {[]float64{0.75}, true}, {[]float64{0.74}, false}, {[]float64{0.90, 0.76}, false},
		{[]float64{0.90, 0.75}, true}, {[]float64{0.90, 0.74}, true}, {[]float64{0.95, 0.5, 0.4}, true},
	} {
		var c []Candidate
		for _, f := range tc.c {
			c = append(c, Candidate{Title: "x", Confidence: f})
		}
		if got := SureMatch(c); got != tc.want {
			t.Errorf("SureMatch(%v) = %v", tc.c, got)
		}
	}
}

func TestThresholds(t *testing.T) {
	for th, want := range map[Thresholds]bool{
		DefaultThresholds: true, {2, 1}: true, {10, 9}: true, {5, 5}: false, {3, 7}: false, {7, 0}: false, {11, 3}: false, {}: false,
	} {
		if th.Valid() != want {
			t.Errorf("%+v.Valid() = %v", th, !want)
		}
	}
}

func TestValidateRules(t *testing.T) {
	ok := Rule{ID: "a", Text: "No horror", Hard: true}
	many := make([]Rule, MaxRules+1)
	for i := range many {
		many[i] = Rule{ID: fmt.Sprint(i), Text: "x", Weight: 1}
	}
	for name, tc := range map[string]struct {
		rules []Rule
		valid bool
	}{
		"none": {nil, true}, "hard": {[]Rule{ok}, true}, "20": {many[:MaxRules], true}, "21": {many, false},
		"soft":          {[]Rule{{ID: "a", Text: strings.Repeat("я", 200), Weight: 10}}, true},
		"too long":      {[]Rule{{ID: "a", Text: strings.Repeat("я", 201), Weight: 10}}, false},
		"empty":         {[]Rule{{ID: "a", Text: " \n\u200b", Weight: 1}}, false},
		"no weight":     {[]Rule{{ID: "a", Text: "x"}}, false},
		"weight 11":     {[]Rule{{ID: "a", Text: "x", Weight: 11}}, false},
		"no id":         {[]Rule{{Text: "x", Weight: 1}}, false},
		"same id twice": {[]Rule{ok, ok}, false},
	} {
		if err := ValidateRules(tc.rules); (err == nil) != tc.valid {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestScoreNeverDropsWhenAVerdictImproves(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	all := []Result{ResultFail, ResultPartly, ResultPass, ResultUnknown}
	for range 1000 {
		n := 1 + rnd.IntN(8)
		rules, verdicts := make([]Rule, n), make([]Verdict, n)
		for i := range n {
			id := fmt.Sprint(i)
			rules[i] = Rule{ID: id, Text: id, Hard: rnd.IntN(3) == 0, Weight: 1 + rnd.IntN(10)}
			verdicts[i] = Verdict{RuleID: id, Result: all[rnd.IntN(4)], FactKey: []string{"", "genres"}[rnd.IntN(2)]}
		}
		before := Score(rules, verdicts).Score
		if before < 0 || before > 10 {
			t.Fatalf("score %d for %+v %+v", before, rules, verdicts)
		}
		i := rnd.IntN(n)
		if rules[i].Hard || verdicts[i].Result == ResultPass || verdicts[i].Result == ResultUnknown {
			continue
		}
		verdicts[i].Result = ResultPass
		if after := Score(rules, verdicts).Score; after < before {
			t.Fatalf("score fell from %d to %d for %+v %+v", before, after, rules, verdicts)
		}
	}
}
