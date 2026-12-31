package app

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"auc/backend/internal/catalog"
	"auc/backend/internal/config"
	"auc/backend/internal/enrich"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/twitch/eventsub"
)

type stubModel struct{}

func (stubModel) Identify(context.Context, string, catalog.Kind) (enrich.Identification, enrich.Usage, error) {
	return enrich.Identification{Candidates: []enrich.Candidate{{Title: "Hollow Knight: Silksong", Kind: catalog.KindGames, Confidence: .97}}},
		enrich.Usage{Provider: "anthropic", Model: "stub", CostMicros: 100}, nil
}

func (stubModel) Judge(_ context.Context, rules []enrich.Rule, _ catalog.Item) ([]enrich.Verdict, enrich.Usage, error) {
	out := make([]enrich.Verdict, len(rules))
	for i, r := range rules {
		out[i] = enrich.Verdict{RuleID: r.ID, Result: enrich.ResultPass, FactKey: "genres"}
	}
	return out, enrich.Usage{Provider: "anthropic", Model: "stub", CostMicros: 100}, nil
}

// The operator turns AI checks on in the admin area, the streamer sets a rule, and a viewer's
// redemption becomes the lot of the title it meant: through the real router, River and engine.
func TestAICheckFromTheSwitchToTheBoard(t *testing.T) {
	t.Setenv("ADMIN_BASE_URL", "http://"+adminHost)
	t.Setenv("PLAN_DEFAULT", "pro")
	t.Setenv("ANTHROPIC_API_KEY", "test-key-not-used")
	t.Setenv("CATALOG_CONTACT_URL", "")
	t.Setenv("STEAM_API_KEY", "")
	real := newModel
	newModel = func(config.Config, *enrich.Metrics) (enrich.Model, bool) { return stubModel{}, true }
	t.Cleanup(func() { newModel = real })

	e := startApp(t)
	pool, ctx := openPool(t, e), context.Background()
	if err := catalog.NewStore(pool).Upsert(ctx, []catalog.NamedItem{{Item: catalog.Item{ID: "Q1", Kind: catalog.KindGames,
		TitleEN: "Hollow Knight: Silksong", IDs: catalog.IDs{Steam: "1030300"}, Source: catalog.SourceWikidata}}}); err != nil {
		t.Fatal(err)
	}
	e.login("/")
	wantStatus(t, e.do("POST", "/api/v1/me/handle", dto.ClaimHandleRequest{Handle: "cool_streamer"}, true), http.StatusCreated)
	me := decode[dto.Me](t, e.do("GET", "/api/v1/me", nil, false))
	sum := decode[dto.AuctionSummary](t, e.do("POST", "/api/v1/auctions", dto.CreateAuctionRequest{Name: "Points", Type: "games"}, true))
	connID := uuid.Must(uuid.NewV7())
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO integration_connections (id, streamer_id, provider, provider_user_id, provider_login, status, config)
			VALUES ($1, $2, 'twitch', 'b-1', 'cool_streamer', 'active', '{}')`, []any{connID, me.User.ID}},
		{`INSERT INTO twitch_rewards (id, connection_id, cost, color, title, position, twitch_reward_id, state)
			VALUES ($1, $2, 100, '#9147FF', 'Auction 100', 0, 'reward-1', 'ok')`, []any{uuid.Must(uuid.NewV7()), connID}},
	} {
		if _, err := pool.Exec(ctx, q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	redeem := func(id string) {
		t.Helper()
		wantStatus(t, e.postWebhook("m-"+id, eventsub.MessageNotification, config.DevEventSubSecret, redemptionBody(t, "b-1", "reward-1", id, 100)), http.StatusNoContent)
	}
	state := func() dto.AuctionState {
		t.Helper()
		return decode[dto.AuctionState](t, e.do("GET", "/api/v1/auctions/"+sum.ID, nil, false))
	}
	until := func(what string, ok func(dto.AuctionState) bool) dto.AuctionState {
		t.Helper()
		var st dto.AuctionState
		for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
			if st = state(); ok(st) {
				return st
			}
		}
		raw, _ := json.Marshal(st)
		t.Fatalf("%s: never happened; state %s", what, raw)
		return st
	}

	// Off: nothing is available, a bid waits as before.
	if s := decode[dto.AIStatus](t, e.do("GET", "/api/v1/ai/status", nil, false)); s.Available {
		t.Fatalf("available before the switch: %+v", s)
	}
	redeem("r-0")
	if st := until("the first bid", func(st dto.AuctionState) bool { return len(st.Pending) == 1 }); st.Pending[0].Check != nil {
		t.Fatalf("checked although off: %+v", st.Pending[0].Check)
	}

	adm := e.adminLogin(t, pool, "tw-admin")
	f := decode[dto.AdminFeatures](t, adminDo(t, adm, "GET", "/admin/api/features", nil))
	if len(f.Features) != 2 || f.Features[0].On || len(f.Providers) != 1 || f.DailyCapMicros == 0 || len(f.Imports) != 2 || f.Imports[0].Titles != 1 || f.Imports[0].Ready {
		t.Fatalf("features = %+v", f)
	}
	wantStatus(t, adminDo(t, adm, "PUT", "/admin/api/features/nope", dto.AdminFeatureChange{On: true}), http.StatusNotFound)
	wantStatus(t, adminDo(t, adm, "POST", "/admin/api/imports/wikidata/start", nil), http.StatusConflict)
	f = decode[dto.AdminFeatures](t, adminDo(t, adm, "PUT", "/admin/api/features/ai", dto.AdminFeatureChange{On: true}))
	if !f.Features[0].On || f.Features[0].ChangedBy != "Admin" || f.Features[0].ChangedAt == nil {
		t.Fatalf("after the switch = %+v", f.Features)
	}
	var audited int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM admin_audit WHERE action = 'feature.set' AND target_id = 'ai' AND admin_id IS NOT NULL`).Scan(&audited); err != nil || audited != 1 {
		t.Errorf("audit rows = %d, %v", audited, err)
	}

	if s := decode[dto.AIStatus](t, e.do("GET", "/api/v1/ai/status", nil, false)); !s.Available || !s.InPlan || s.Total != 1000 {
		t.Fatalf("status = %+v", s)
	}
	wantStatus(t, e.do("PUT", "/api/v1/ai/rules/games", dto.AIRules{Rules: []dto.AIRule{{ID: "a", Text: "Metroidvania", Weight: 5}}}, true), http.StatusOK)
	wantStatus(t, e.do("PUT", "/api/v1/ai/settings", dto.AISettings{On: true, AddFrom: 7, RejectUpTo: 3}, true), http.StatusOK)

	redeem("r-1")
	st := until("the lot", func(st dto.AuctionState) bool { return len(st.Lots) == 1 })
	if l := st.Lots[0]; l.Name != "Hollow Knight: Silksong" || l.Total != 100 || len(l.Links) != 1 || len(st.Pending) != 1 {
		t.Errorf("lot = %+v, pending %d", l, len(st.Pending))
	}
	redeem("r-2") // the same title joins the lot, from the cache
	until("the second bid on the lot", func(st dto.AuctionState) bool { return len(st.Lots) == 1 && st.Lots[0].Total == 200 })
	if s := decode[dto.AIStatus](t, e.do("GET", "/api/v1/ai/status", nil, false)); s.Used != 1 {
		t.Errorf("used %d checks, want 1", s.Used)
	}

	// What the checks keep holds neither the viewer nor the message (ADR-0013).
	wantStatus(t, e.postWebhook("m-r-9", eventsub.MessageNotification, config.DevEventSubSecret,
		redemptionFrom(t, "b-1", "cool_streamer", "reward-1", "r-9", "tw-zq9", "ZqViewer", "silksong zqwords")), http.StatusNoContent)
	until("the third bid on the lot", func(st dto.AuctionState) bool { return len(st.Lots) == 1 && st.Lots[0].Total > 200 })
	for _, needle := range []string{"ZqViewer", "tw-zq9", "zqwords"} {
		hits := nicknameScan(t, pool, needle)
		if len(hits) == 0 {
			t.Errorf("%s is nowhere, so the scan shows nothing", needle)
		}
		for _, h := range hits {
			if strings.HasPrefix(h, "ai_") || strings.HasPrefix(h, "catalog_") || strings.HasPrefix(h, "river_") {
				t.Errorf("%s is in %s", needle, h)
			}
		}
	}

	// Off again: at once, without a restart.
	wantStatus(t, adminDo(t, adm, "PUT", "/admin/api/features/ai", dto.AdminFeatureChange{}), http.StatusOK)
	redeem("r-3")
	if st := until("a bid after the switch", func(st dto.AuctionState) bool { return len(st.Pending) == 2 }); st.Pending[1].Check != nil {
		t.Errorf("checked after the switch was off: %+v", st.Pending[1].Check)
	}
	if v := decode[dto.VerifyResult](t, e.do("GET", "/api/v1/auctions/"+sum.ID+"/verify", nil, false)); !v.OK {
		t.Errorf("verify: %+v", v)
	}
}
