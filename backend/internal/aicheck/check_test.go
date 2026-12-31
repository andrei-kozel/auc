package aicheck

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"auc/backend/internal/auction"
	"auc/backend/internal/billing/plan"
	"auc/backend/internal/catalog"
	"auc/backend/internal/enrich"
	"auc/backend/internal/features"
	"auc/backend/internal/platform/db/dbtest"
)

type fakeModel struct {
	found       []enrich.Candidate
	verdicts    []enrich.Verdict
	err         error
	cost        int64
	asked       []string // messages
	judged      int
	onIdentify  func()
	waitForDone bool
}

func (m *fakeModel) Identify(ctx context.Context, message string, _ catalog.Kind) (enrich.Identification, enrich.Usage, error) {
	m.asked = append(m.asked, message)
	if m.onIdentify != nil {
		m.onIdentify()
	}
	if m.waitForDone {
		<-ctx.Done()
		return enrich.Identification{}, enrich.Usage{}, ctx.Err()
	}
	return enrich.Identification{Candidates: m.found}, enrich.Usage{Provider: "anthropic", Model: "m", InputTokens: 10, OutputTokens: 2, CostMicros: m.cost}, m.err
}

func (m *fakeModel) Judge(context.Context, []enrich.Rule, catalog.Item) ([]enrich.Verdict, enrich.Usage, error) {
	m.judged++
	return m.verdicts, enrich.Usage{Provider: "anthropic", Model: "m", CostMicros: m.cost}, m.err
}

type fakeSwitches map[string]bool

func (f fakeSwitches) On(_ context.Context, name string) (bool, error) { return f[name], nil }

type fakePlans struct{ e plan.Entitlements }

func (f *fakePlans) For(context.Context, string) (plan.Entitlements, error) { return f.e, nil }

type applied struct {
	inboxID string
	run     int64
	res     auction.BidCheck
	guess   *auction.CheckGuess
}

type fakeEngine struct {
	got  []applied
	gone bool
	errs []error
}

func (f *fakeEngine) ApplyCheck(_ context.Context, _, inboxID string, run int64, c auction.BidCheck, guess *auction.CheckGuess) (bool, error) {
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return false, err
	}
	f.got = append(f.got, applied{inboxID, run, c, guess})
	return !f.gone, nil
}

type fakeJobs struct{ args []river.JobArgs }

func (f *fakeJobs) InsertTx(_ context.Context, _ pgx.Tx, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	f.args = append(f.args, args)
	return &rivertype.JobInsertResult{}, nil
}

type fixture struct {
	t        *testing.T
	pool     *pgxpool.Pool
	s        *Service
	model    *fakeModel
	engine   *fakeEngine
	jobs     *fakeJobs
	switches fakeSwitches
	plans    *fakePlans
	now      time.Time
	streamer string
	auction  string
	viewer   string
	run      int64
}

const capMicros = 1000

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{t: t, pool: dbtest.New(t), model: &fakeModel{cost: 100}, engine: &fakeEngine{}, jobs: &fakeJobs{},
		switches: fakeSwitches{features.AI: true}, plans: &fakePlans{plan.Entitlements{Plan: plan.Pro, AI: true, AIChecks: 5}},
		now: time.Now().UTC(), streamer: uuid.NewString(), auction: uuid.NewString(), viewer: uuid.NewString()}
	f.s = New(Options{Pool: f.pool, Model: f.model, Switches: f.switches, Plans: f.plans, Titles: catalog.NewStore(f.pool),
		DailyCapMicros: capMicros, Now: func() time.Time { return f.now }})
	f.s.SetEngine(f.engine)
	f.s.SetJobs(f.jobs)
	f.exec(`INSERT INTO users (id) VALUES ($1)`, f.streamer)
	f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, 'cool_streamer')`, f.streamer)
	f.exec(`INSERT INTO auctions (id, streamer_id, name, type, created_at) VALUES ($1, $2, 'Friday', 'games', now())`, f.auction, f.streamer)
	f.exec(`INSERT INTO participants (id, streamer_id, source, source_user_key, nickname) VALUES ($1, $2, 'twitch', 'v1', 'SecretNick')`, f.viewer, f.streamer)
	if err := catalog.NewStore(f.pool).Upsert(context.Background(), []catalog.NamedItem{
		title("Q1", catalog.KindGames, "Hades", 2020, 90, catalog.IDs{Steam: "1145360"}),
		title("Q2", catalog.KindGames, "Celeste", 2018, 60, catalog.IDs{Steam: "504230"}),
		title("Q3", catalog.KindMovies, "Dune", 2021, 80, catalog.IDs{IMDb: "tt1160419"}),
		title("Q4", catalog.KindMovies, "Dune", 1984, 70, catalog.IDs{IMDb: "tt0087182"}),
		title("Q5", catalog.KindAnime, "Berserk", 1997, 50, catalog.IDs{MAL: "33"}),
	}); err != nil {
		t.Fatal(err)
	}
	f.settings(Settings{On: true, Thresholds: enrich.DefaultThresholds})
	return f
}

func title(id string, kind catalog.Kind, name string, year, popularity int, ids catalog.IDs) catalog.NamedItem {
	return catalog.NamedItem{Item: catalog.Item{ID: id, Kind: kind, TitleEN: name, Facts: catalog.Facts{Year: year, Genres: []string{"action"}},
		IDs: ids, Popularity: popularity, Source: catalog.SourceWikidata}}
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func (f *fixture) count(q string, args ...any) (n int64) {
	f.t.Helper()
	if err := f.pool.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
	return n
}

func (f *fixture) settings(s Settings) {
	f.t.Helper()
	cur, err := f.s.store.Settings(context.Background(), f.streamer)
	if err != nil {
		f.t.Fatal(err)
	}
	s.Version = cur.Version
	if _, err := f.s.store.PutSettings(context.Background(), f.streamer, s); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) rules(kind catalog.Kind, rules ...enrich.Rule) RuleSet {
	f.t.Helper()
	cur, err := f.s.store.Rules(context.Background(), f.streamer, kind)
	if err != nil {
		f.t.Fatal(err)
	}
	out, err := f.s.store.PutRules(context.Background(), f.streamer, kind, RuleSet{Version: cur.Version, Rules: rules})
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

// bid stores a payment with a message.
func (f *fixture) bid(message string) string {
	f.t.Helper()
	id := uuid.NewString()
	f.exec(`INSERT INTO inbox (id, streamer_id, source, external_id, participant_id, amount, received_at) VALUES ($1::uuid, $2, 'twitch', $1::text, $3, 100, now())`, id, f.streamer, f.viewer)
	f.exec(`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at) VALUES ($1, $2, $3, $4, now(), now() + interval '1 day')`,
		id, f.streamer, f.viewer, message)
	return id
}

// start starts a check as the engine does.
func (f *fixture) start(inboxID, itemID string) CheckArgs {
	f.t.Helper()
	f.run++
	err := pgx.BeginFunc(context.Background(), f.pool, func(tx pgx.Tx) error {
		return f.s.OnChecks(context.Background(), tx, f.streamer, f.auction, []auction.CheckRequest{{InboxID: inboxID, Run: f.run, ItemID: itemID}})
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return f.jobs.args[len(f.jobs.args)-1].(CheckArgs)
}

// check runs a new check of a message and returns what the auction got.
func (f *fixture) check(message string) auction.BidCheck {
	f.t.Helper()
	return f.work(f.start(f.bid(message), ""))
}

func (f *fixture) work(args CheckArgs) auction.BidCheck {
	f.t.Helper()
	n := len(f.engine.got)
	if err := f.s.check(context.Background(), args); err != nil {
		f.t.Fatal(err)
	}
	if len(f.engine.got) != n+1 {
		f.t.Fatalf("%d results, want one more than %d", len(f.engine.got), n)
	}
	got := f.engine.got[n]
	if got.inboxID != args.InboxID || got.run != args.Run {
		f.t.Fatalf("result for %+v, want %+v", got, args)
	}
	return got.res
}

func (f *fixture) used() int64 {
	f.t.Helper()
	return f.count(`SELECT coalesce(sum(checks), 0) FROM ai_usage`)
}

func sure(name string, kind catalog.Kind, year int) enrich.Candidate {
	return enrich.Candidate{Title: name, Kind: kind, Year: year, Confidence: .95}
}

var soft = enrich.Rule{ID: "a", Text: "Short games", Weight: 5}

func TestCheckFindsAndJudgesATitle(t *testing.T) {
	f := newFixture(t)
	rules := f.rules(catalog.KindGames, soft, enrich.Rule{ID: "b", Text: "No horror", Hard: true})
	f.model.found = []enrich.Candidate{sure("Hades", catalog.KindGames, 2020)}
	f.model.verdicts = []enrich.Verdict{{RuleID: "a", Result: enrich.ResultPass, Value: "about 22 h"}, {RuleID: "b", Result: enrich.ResultPass, FactKey: "genres"}}

	res := f.check("@bob хадес please, mail me at a@b.example")
	if res.State != auction.CheckDone || res.Route != auction.RouteAdd || res.Score != 10 || res.RulesHash != rules.Hash || res.Candidates != nil {
		t.Fatalf("result = %+v", res)
	}
	if it := res.Item; it == nil || it.ID != "Q1" || it.Title != "Hades" || it.Type != "games" || it.Year != 2020 || len(it.Links) != 1 {
		t.Errorf("item = %+v", res.Item)
	}
	if v := res.Verdicts; len(v) != 2 || !v[0].Estimate || v[0].Text != "Short games" || v[0].Value != "about 22 h" || v[1].Estimate || !v[1].Hard {
		t.Errorf("verdicts = %+v", v)
	}
	// Rule A2: the provider gets the cleaned text, nothing about the viewer.
	if len(f.model.asked) != 1 || f.model.asked[0] != "хадес please, mail me at" {
		t.Errorf("asked %q", f.model.asked)
	}
	if used, spent := f.used(), f.count(`SELECT cost_micros FROM ai_spend`); used != 1 || spent != 200 {
		t.Errorf("used %d checks for %d", used, spent)
	}
	if n := f.count(`SELECT count(*) FROM ai_checks WHERE state = 'done' AND cost_micros = 200 AND input_tokens = 10 AND finished_at IS NOT NULL`); n != 1 {
		t.Error("the check's row is not closed with its cost")
	}

	// The same message again, whatever its case: nothing is asked or counted.
	if again := f.check("ХАДЕС please, mail me at"); again.Route != auction.RouteAdd || again.Item.ID != "Q1" {
		t.Errorf("cached result = %+v", again)
	}
	if len(f.model.asked) != 1 || f.model.judged != 1 || f.used() != 1 {
		t.Errorf("asked %d, judged %d, used %d", len(f.model.asked), f.model.judged, f.used())
	}
	// Other rules: the title is known, the verdicts are not.
	f.rules(catalog.KindGames, soft)
	f.model.verdicts = []enrich.Verdict{{RuleID: "a", Result: enrich.ResultFail}}
	if res := f.check("хадес please, mail me at"); res.Route != auction.RouteRejected || res.Score != 1 {
		t.Errorf("by new rules = %+v", res)
	}
	if len(f.model.asked) != 1 || f.model.judged != 2 || f.used() != 2 {
		t.Errorf("asked %d, judged %d, used %d", len(f.model.asked), f.model.judged, f.used())
	}
	// A run is finished once.
	if err := f.s.check(context.Background(), CheckArgs{InboxID: f.engine.got[0].inboxID, Run: 1}); err != nil || len(f.engine.got) != 3 {
		t.Errorf("a second run of the job: %v, %d results", err, len(f.engine.got))
	}
}

func TestNoMessageIsStored(t *testing.T) {
	f := newFixture(t)
	f.model.found = []enrich.Candidate{{Title: "VerySecretWord", Kind: catalog.KindGames, Confidence: .9}}
	f.check("verysecretword")
	for _, table := range []string{"ai_checks", "ai_identify_cache", "ai_score_cache", "ai_usage"} {
		if n := f.count(`SELECT count(*) FROM ` + table + ` t WHERE t::text ILIKE '%verysecret%' OR t::text ILIKE '%secretnick%'`); n != 0 {
			t.Errorf("%s holds a message or a nickname", table)
		}
	}
}

func TestCheckWithoutRulesAndUnsureTitles(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		found      []enrich.Candidate
		route      auction.CheckRoute
		item       string
		candidates []string
	}{
		"no rules":              {[]enrich.Candidate{sure("Hades", catalog.KindGames, 0)}, auction.RouteLinks, "Q1", nil},
		"low confidence":        {[]enrich.Candidate{{Title: "Hades", Kind: catalog.KindGames, Confidence: .5}}, auction.RouteReview, "", []string{"Q1"}},
		"two alike":             {[]enrich.Candidate{{Title: "Hades", Kind: catalog.KindGames, Confidence: .9}, {Title: "Celeste", Kind: catalog.KindGames, Confidence: .8}}, auction.RouteReview, "", []string{"Q1", "Q2"}},
		"the first is unknown":  {[]enrich.Candidate{sure("Hades II", catalog.KindGames, 0), {Title: "Hades", Kind: catalog.KindGames, Confidence: .3}}, auction.RouteReview, "", []string{"Q1"}},
		"another year":          {[]enrich.Candidate{sure("Hades", catalog.KindGames, 2030)}, auction.RouteReview, "", []string{"Q1"}},
		"another type":          {[]enrich.Candidate{sure("Dune", catalog.KindMovies, 1984)}, auction.RouteReview, "Q4", []string{"Q4", "Q3"}},
		"another kind of title": {[]enrich.Candidate{sure("Berserk", catalog.KindSeries, 0)}, auction.RouteReview, "Q5", nil},
	} {
		f.model.found = tc.found
		res := f.check(name)
		item := ""
		if res.Item != nil {
			item = res.Item.ID
		}
		var ids []string
		for _, c := range res.Candidates {
			ids = append(ids, c.ID)
		}
		if res.State != auction.CheckDone || res.Route != tc.route || item != tc.item || strings.Join(ids, " ") != strings.Join(tc.candidates, " ") {
			t.Errorf("%s: %+v, candidates %v", name, res, ids)
		}
		f.exec(`DELETE FROM ai_usage`)
		f.exec(`DELETE FROM ai_spend`)
	}
	if f.model.judged != 0 {
		t.Error("judged without rules")
	}
}

func TestATitleOnItsOwnNeedsNoModel(t *testing.T) {
	f := newFixture(t)
	f.model.err = errors.New("must not be asked")
	if res := f.check(" HADES "); res.Route != auction.RouteLinks || res.Item == nil || res.Item.ID != "Q1" || len(f.model.asked) != 0 || f.used() != 0 {
		t.Errorf("%+v after %d questions", res, len(f.model.asked))
	}
	// "Dune" is two films, and none of the auction's type: the model decides.
	f.check("dune")
	if len(f.model.asked) != 1 {
		t.Errorf("%d questions", len(f.model.asked))
	}
}

// A title the catalogue does not have is handed over apart from the check, and only when the
// model is sure of it. It is asked for again next time.
func TestGuessOfATitleWeDoNotHave(t *testing.T) {
	f := newFixture(t)
	for name, tc := range map[string]struct {
		found []enrich.Candidate
		want  *auction.CheckGuess
		state auction.CheckState
	}{
		"sure":             {[]enrich.Candidate{sure("Hades II", catalog.KindGames, 2025)}, &auction.CheckGuess{Title: "Hades II", Type: "games", Year: 2025}, auction.CheckUnavailable},
		"unsure":           {[]enrich.Candidate{{Title: "Hades II", Kind: catalog.KindGames, Confidence: .5}}, nil, auction.CheckUnavailable},
		"others to pick":   {[]enrich.Candidate{sure("Hades II", catalog.KindGames, 0), {Title: "Hades", Kind: catalog.KindGames, Confidence: .3}}, &auction.CheckGuess{Title: "Hades II", Type: "games"}, auction.CheckDone},
		"in the catalogue": {[]enrich.Candidate{sure("Hades", catalog.KindGames, 0)}, nil, auction.CheckDone},
	} {
		f.model.found = tc.found
		for range 2 {
			res := f.check("guess " + name)
			got := f.engine.got[len(f.engine.got)-1].guess
			if res.State != tc.state || (got == nil) != (tc.want == nil) || (got != nil && *got != *tc.want) {
				t.Errorf("%s: %+v, guess %+v", name, res, got)
			}
		}
		f.exec(`DELETE FROM ai_usage`)
	}
	if n := f.count(`SELECT count(*) FROM ai_identify_cache t WHERE t::text ILIKE '%hades ii%'`); n != 0 {
		t.Error("the cache holds a guess")
	}
}

func TestABidAddedByHandIsChecked(t *testing.T) {
	f := newFixture(t)
	f.model.found = []enrich.Candidate{sure("Hades", catalog.KindGames, 0)}
	id := uuid.NewString() // no inbox row
	f.exec(`INSERT INTO bid_texts (bid_id, streamer_id, participant_id, message, received_at, expires_at) VALUES ($1, $2, $3, 'play hades', now(), now() + interval '1 day')`,
		id, f.streamer, f.viewer)
	if res := f.work(f.start(id, "")); res.Item == nil || res.Item.ID != "Q1" {
		t.Errorf("%+v", res)
	}
}

func TestStoreLinkAndChosenTitleNeedNoSearch(t *testing.T) {
	f := newFixture(t)
	if res := f.check("this one https://store.steampowered.com/app/504230/Celeste/?utm=x"); res.Route != auction.RouteLinks || res.Item.ID != "Q2" {
		t.Errorf("by link: %+v", res)
	}
	f.rules(catalog.KindGames, soft)
	f.model.verdicts = []enrich.Verdict{{RuleID: "a", Result: enrich.ResultPass}}
	if res := f.work(f.start(f.bid("whatever"), "Q1")); res.Item == nil || res.Item.ID != "Q1" || res.Score != 10 {
		t.Errorf("chosen: %+v", res)
	}
	if len(f.model.asked) != 0 || f.used() != 1 {
		t.Errorf("asked %q, used %d", f.model.asked, f.used())
	}
}

func TestACheckAgainAsksAgain(t *testing.T) {
	f := newFixture(t)
	id := f.bid("play hades")
	f.model.found = []enrich.Candidate{{Title: "Celeste", Kind: catalog.KindGames, Confidence: .6}}
	f.work(f.start(id, ""))
	f.model.found = []enrich.Candidate{sure("Hades", catalog.KindGames, 0)}
	if res := f.work(f.start(id, "")); res.Item == nil || res.Item.ID != "Q1" || len(f.model.asked) != 2 {
		t.Errorf("again: %+v after %d questions", res, len(f.model.asked))
	}
	// A verdict that was left open is asked again too; a complete answer is not.
	f.rules(catalog.KindGames, soft)
	for i, result := range []enrich.Result{enrich.ResultUnknown, enrich.ResultPass, enrich.ResultFail} {
		f.model.verdicts = []enrich.Verdict{{RuleID: "a", Result: result}}
		res := f.work(f.start(id, ""))
		if want := []int{0, 10, 10}[i]; res.Score != want || f.model.judged != min(i+1, 2) {
			t.Errorf("check %d: score %d after %d judgements, want %d", i, res.Score, f.model.judged, want)
		}
	}
}

func TestUnavailable(t *testing.T) {
	hades := []enrich.Candidate{sure("Hades", catalog.KindGames, 0)}
	for name, tc := range map[string]struct {
		change func(*fixture)
		reason auction.CheckReason
		used   int64
	}{
		"nothing recognised":   {func(f *fixture) { f.model.found = nil }, auction.ReasonNotFound, 1},
		"not in the catalogue": {func(f *fixture) { f.model.found = []enrich.Candidate{sure("Nope", catalog.KindGames, 0)} }, auction.ReasonNotFound, 1},
		"refused":              {func(f *fixture) { f.model.err = enrich.ErrRefused }, auction.ReasonRefused, 1},
		"no provider answers":  {func(f *fixture) { f.model.err, f.model.cost = enrich.ErrUnavailable, 0 }, auction.ReasonProvider, 0},
		"provider timeout":     {func(f *fixture) { f.model.err, f.model.cost = context.DeadlineExceeded, 0 }, auction.ReasonTimeout, 0},
		"switched off":         {func(f *fixture) { f.switches[features.AI] = false }, auction.ReasonOff, 0},
		"streamer turned off":  {func(f *fixture) { f.settings(Settings{Thresholds: enrich.DefaultThresholds}) }, auction.ReasonOff, 0},
		"plan ended":           {func(f *fixture) { f.plans.e = plan.Entitlements{Plan: plan.Free} }, auction.ReasonOff, 0},
		"no checks left":       {func(f *fixture) { f.plans.e.AIChecks = 0 }, auction.ReasonAllowance, 0},
		"daily budget spent":   {func(f *fixture) { f.exec(`INSERT INTO ai_spend VALUES (now() AT TIME ZONE 'UTC', $1)`, capMicros) }, auction.ReasonAllowance, 0},
		"too late":             {func(f *fixture) { f.now = f.now.Add(checkDeadline + time.Second) }, auction.ReasonTimeout, 0},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.model.found = hades
			args := f.start(f.bid("play hades"), "")
			tc.change(f)
			res := f.work(args)
			if res.State != auction.CheckUnavailable || res.Reason != tc.reason {
				t.Errorf("result = %+v, want %s", res, tc.reason)
			}
			if used := f.used(); used != tc.used {
				t.Errorf("used %d checks, want %d", used, tc.used)
			}
			if n := f.count(`SELECT count(*) FROM ai_checks WHERE state = 'unavailable' AND reason = $1`, string(tc.reason)); n != 1 {
				t.Error("the check's row is not closed")
			}
		})
	}
}

func TestDeadlineEndsACall(t *testing.T) {
	f := newFixture(t)
	f.model.waitForDone = true
	args := f.start(f.bid("play hades"), "")
	f.now = f.now.Add(checkDeadline - 200*time.Millisecond)
	if res := f.work(args); res.Reason != auction.ReasonTimeout {
		t.Errorf("result = %+v", res)
	}
	if f.used() != 0 {
		t.Error("the unanswered check was counted")
	}
}

func TestAllowanceIsUsedUp(t *testing.T) {
	f := newFixture(t)
	f.model.cost = 0
	f.model.found = []enrich.Candidate{sure("Nope", catalog.KindGames, 0)}
	for i := range 5 {
		if res := f.check("message " + string(rune('a'+i))); res.Reason != auction.ReasonNotFound {
			t.Fatalf("check %d: %+v", i, res)
		}
	}
	if res := f.check("one more"); res.Reason != auction.ReasonAllowance || f.used() != 5 {
		t.Errorf("after the last: %+v, used %d", res, f.used())
	}
	// A new month starts again.
	f.now = f.now.AddDate(0, 1, 0)
	if res := f.check("next month"); res.Reason != auction.ReasonNotFound {
		t.Errorf("next month: %+v", res)
	}
}

func TestPeriod(t *testing.T) {
	now := time.Date(2026, 12, 31, 23, 0, 0, 0, time.FixedZone("", 3600))
	since := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	p := periodOf(plan.Entitlements{Source: plan.SourceDefault}, now)
	if !p.start.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || p.resets == nil || !p.resets.Equal(time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("month = %+v", p)
	}
	if p := periodOf(plan.Entitlements{Source: plan.SourceTrial, Since: &since}, now); !p.start.Equal(since) || p.resets != nil {
		t.Errorf("trial = %+v", p)
	}
}

func TestResultsTheAuctionDoesNotTake(t *testing.T) {
	f := newFixture(t)
	f.model.found = []enrich.Candidate{sure("Hades", catalog.KindGames, 0)}
	args := f.start(f.bid("play hades"), "")
	// A temporary error keeps the check open for the next attempt, which asks nothing again.
	f.engine.errs = []error{errors.New("unavailable")}
	if err := f.s.check(context.Background(), args); err == nil {
		t.Fatal("no error for the job to retry")
	}
	if res := f.work(args); res.Route != auction.RouteLinks || len(f.model.asked) != 1 {
		t.Errorf("second attempt: %+v after %d questions", res, len(f.model.asked))
	}
	// A refused result ends as unavailable instead of failing for ever.
	f.engine.errs = []error{&auction.Error{Code: auction.CodeInvalid, Msg: "x"}}
	if res := f.check("play hades"); res.Reason != auction.ReasonProvider {
		t.Errorf("refused result: %+v", res)
	}
	f.engine.gone = true
	f.check("play hades")
	if n := f.count(`SELECT count(*) FROM ai_checks WHERE state = 'dropped'`); n != 1 {
		t.Errorf("%d dropped", n)
	}
}

func TestSweepEndsLostChecks(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	lost := f.start(f.bid("play hades"), "")
	f.now = f.now.Add(sweepAfter - time.Second)
	if err := f.s.sweep(ctx); err != nil || len(f.engine.got) != 0 {
		t.Fatalf("too early: %v, %+v", err, f.engine.got)
	}
	f.now = f.now.Add(2 * time.Second)
	f.exec(`UPDATE users SET blocked_at = now() WHERE id = $1`, f.streamer)
	if err := f.s.sweep(ctx); err != nil || len(f.engine.got) != 0 {
		t.Fatalf("a blocked streamer: %v, %+v", err, f.engine.got)
	}
	f.exec(`UPDATE users SET blocked_at = NULL WHERE id = $1`, f.streamer)
	for range 2 {
		if err := f.s.sweep(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.engine.got) != 1 || f.engine.got[0].inboxID != lost.InboxID || f.engine.got[0].res.Reason != auction.ReasonTimeout {
		t.Errorf("results = %+v", f.engine.got)
	}
	if err := f.s.cleanup(ctx); err != nil {
		t.Error(err)
	}
}

func TestIntake(t *testing.T) {
	f := newFixture(t)
	f.settings(Settings{On: true, Thresholds: enrich.DefaultThresholds, MinAmount: 50, AutoRefund: true})
	get := func() auction.AIIntake {
		t.Helper()
		ai, err := f.s.Intake(context.Background(), f.streamer)
		if err != nil {
			t.Fatal(err)
		}
		return ai
	}
	if got, want := get(), (auction.AIIntake{On: true, MinAmount: 50, Version: 2}); got != want {
		t.Errorf("refunds not allowed by the operator: %+v", got)
	}
	f.switches[features.AIAutoRefund] = true
	if !get().AutoRefund {
		t.Error("no automatic refunds")
	}
	f.plans.e.AI = false
	if get() != (auction.AIIntake{}) {
		t.Error("on without the plan")
	}
	f.plans.e.AI, f.switches[features.AI] = true, false
	if get() != (auction.AIIntake{}) {
		t.Error("on although switched off")
	}
	f.switches[features.AI], f.s.opts.Model = true, nil
	if get() != (auction.AIIntake{}) {
		t.Error("on without a provider")
	}
}

func TestParallelChecksStayWithinTheAllowance(t *testing.T) {
	f := newFixture(t)
	p := periodOf(f.plans.e, f.now)
	var got atomic.Int64
	var wg sync.WaitGroup
	for range 100 {
		wg.Go(func() {
			ok, err := f.s.store.reserve(context.Background(), f.streamer, p, 10, capMicros)
			if err != nil {
				t.Error(err)
			}
			if ok {
				got.Add(1)
			}
		})
	}
	wg.Wait()
	if got.Load() != 10 || f.used() != 10 {
		t.Errorf("%d of 100 got a check, %d counted, want 10", got.Load(), f.used())
	}
}
