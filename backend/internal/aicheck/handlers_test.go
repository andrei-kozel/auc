package aicheck

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/auth"
	"auc/backend/internal/features"
	"auc/backend/internal/httpapi/dto"
)

type api struct {
	f       *fixture
	mux     *http.ServeMux
	reviews map[string]bool // "streamer/user"
	changed int
}

func newAPI(t *testing.T) *api {
	a := &api{f: newFixture(t), mux: http.NewServeMux(), reviews: map[string]bool{}}
	h := &Handler{Logger: slog.New(slog.DiscardHandler), Service: a.f.s, OnSettings: func(string) { a.changed++ },
		CanReview: func(_ context.Context, s, u string) (bool, error) { return a.reviews[s+"/"+u], nil }}
	a.mux.HandleFunc("GET /status", h.Status)
	a.mux.HandleFunc("GET /settings", h.GetSettings)
	a.mux.HandleFunc("PUT /settings", h.PutSettings)
	a.mux.HandleFunc("GET /rules/{kind}", h.GetRules)
	a.mux.HandleFunc("PUT /rules/{kind}", h.PutRules)
	return a
}

// do sends a request as user and decodes the answer into out (nil = an error's code is returned).
func (a *api) do(user, method, path string, body, out any) (status int, code string) {
	a.f.t.Helper()
	raw, _ := json.Marshal(body)
	r := httptest.NewRequest(method, path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	a.mux.ServeHTTP(w, r.WithContext(auth.WithUser(r.Context(), auth.User{ID: user})))
	if w.Code != http.StatusOK {
		var e dto.ErrorBody
		_ = json.Unmarshal(w.Body.Bytes(), &e)
		return w.Code, e.Code
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			a.f.t.Fatal(err)
		}
	}
	return w.Code, ""
}

func TestSettingsAPI(t *testing.T) {
	a := newAPI(t)
	a.f.exec(`DELETE FROM ai_settings`)
	me := a.f.streamer
	var s dto.AISettings
	a.do(me, "GET", "/settings", nil, &s)
	if s != (dto.AISettings{AddFrom: 7, RejectUpTo: 3}) {
		t.Fatalf("defaults = %+v", s)
	}
	s.On, s.MinAmount = true, 500
	if status, _ := a.do(me, "PUT", "/settings", s, &s); status != 200 || s.Version != 1 || !s.On || a.changed != 1 {
		t.Fatalf("saved: %d, %+v, %d changes", status, s, a.changed)
	}
	old := s
	old.Version = 0
	if status, code := a.do(me, "PUT", "/settings", old, nil); status != 409 || code != dto.CodeConflict {
		t.Errorf("an old version: %d %s", status, code)
	}
	for _, bad := range []dto.AISettings{
		{Version: 1, AddFrom: 3, RejectUpTo: 3}, {Version: 1, AddFrom: 11, RejectUpTo: 3}, {Version: 1, AddFrom: 7}, {Version: 1, AddFrom: 7, RejectUpTo: 3, MinAmount: -1},
	} {
		if status, code := a.do(me, "PUT", "/settings", bad, nil); status != 400 || code != dto.CodeInvalid {
			t.Errorf("%+v: %d %s", bad, status, code)
		}
	}
	if status, code := a.do(uuid.NewString(), "PUT", "/settings", dto.AISettings{AddFrom: 7, RejectUpTo: 3}, nil); status != 403 || code != dto.CodeHandleRequired {
		t.Errorf("no handle: %d %s", status, code)
	}
	a.f.plans.e.AI = false
	if status, code := a.do(me, "PUT", "/settings", s, nil); status != 403 || code != dto.CodePlanRequired {
		t.Errorf("without the plan: %d %s", status, code)
	}
	s.On = false
	if status, _ := a.do(me, "PUT", "/settings", s, &s); status != 200 {
		t.Errorf("turning off without the plan: %d", status)
	}
}

func TestRulesAPI(t *testing.T) {
	a := newAPI(t)
	me, mod := a.f.streamer, uuid.NewString()
	var r dto.AIRules
	a.do(me, "GET", "/rules/games", nil, &r)
	if r.Kind != "games" || r.Version != 0 || r.Hash != "" || r.Rules == nil || len(r.Rules) != 0 {
		t.Fatalf("at first = %+v", r)
	}
	r.Rules = []dto.AIRule{{ID: "a", Text: "  Short games ", Weight: 5}, {ID: "b", Text: "No horror", Hard: true, Weight: 9}}
	if status, _ := a.do(me, "PUT", "/rules/games", r, &r); status != 200 || r.Version != 1 || r.Hash == "" || r.Rules[0].Text != "Short games" || r.Rules[1].Weight != 0 {
		t.Fatalf("saved: %d %+v", status, r)
	}
	first := r.Hash
	r.Version = 0
	if status, _ := a.do(me, "PUT", "/rules/games", r, nil); status != 409 {
		t.Errorf("an old version: %d", status)
	}
	many := make([]dto.AIRule, 21)
	for i := range many {
		many[i] = dto.AIRule{ID: "r" + string(rune('a'+i)), Text: "x", Weight: 1}
	}
	for name, bad := range map[string][]dto.AIRule{
		"too many": many, "no text": {{ID: "a", Text: " ", Weight: 1}}, "too long": {{ID: "a", Text: strings.Repeat("я", 201), Weight: 1}},
		"no weight": {{ID: "a", Text: "x"}}, "weight 11": {{ID: "a", Text: "x", Weight: 11}}, "bad id": {{ID: "a b", Text: "x", Weight: 1}},
		"same id": {{ID: "a", Text: "x", Weight: 1}, {ID: "a", Text: "y", Weight: 1}}, "control character": {{ID: "a", Text: "x\u0000y", Weight: 1}},
	} {
		if status, code := a.do(me, "PUT", "/rules/games", dto.AIRules{Version: 1, Rules: bad}, nil); status != 400 || code != dto.CodeInvalid {
			t.Errorf("%s: %d %s", name, status, code)
		}
	}
	if status, _ := a.do(me, "GET", "/rules/videos", nil, nil); status != 404 {
		t.Errorf("an unsupported type: %d", status)
	}

	// Only a moderator with Review AI gets at someone else's rules.
	path := "/rules/games?streamer=" + me
	for _, method := range []string{"GET", "PUT"} {
		if status, code := a.do(mod, method, path, dto.AIRules{Version: 1}, nil); status != 403 || code != dto.CodeForbidden {
			t.Errorf("%s by a stranger: %d %s", method, status, code)
		}
	}
	a.reviews[me+"/"+mod] = true
	if status, _ := a.do(mod, "PUT", path, dto.AIRules{Version: 1, Rules: []dto.AIRule{{ID: "a", Text: "Long games", Weight: 5}}}, &r); status != 200 || r.Version != 2 || r.Hash == first {
		t.Errorf("by a moderator: %d %+v", status, r)
	}
	if a.do(me, "GET", "/rules/games", nil, &r); len(r.Rules) != 1 || r.Rules[0].Text != "Long games" {
		t.Errorf("the streamer sees %+v", r)
	}
	// No rules left = no hash, as if there had never been any.
	if a.do(me, "PUT", "/rules/games", dto.AIRules{Version: 2}, &r); r.Hash != "" {
		t.Errorf("hash of no rules = %q", r.Hash)
	}
}

func TestStatusAPI(t *testing.T) {
	a := newAPI(t)
	me := a.f.streamer
	var s dto.AIStatus
	a.f.check("nothing")
	a.do(me, "GET", "/status", nil, &s)
	if !s.Available || !s.InPlan || s.AutoRefund || s.Used != 1 || s.Total != 5 || s.ResetsAt == nil {
		t.Errorf("status = %+v", s)
	}
	a.f.switches[features.AIAutoRefund], a.f.plans.e.AI = true, false
	s = dto.AIStatus{}
	if a.do(me, "GET", "/status", nil, &s); s != (dto.AIStatus{Available: true, AutoRefund: true}) {
		t.Errorf("without the plan = %+v", s)
	}
	a.f.switches[features.AI] = false
	s = dto.AIStatus{}
	if a.do(me, "GET", "/status", nil, &s); s != (dto.AIStatus{}) {
		t.Errorf("switched off = %+v", s)
	}
}
