package privacy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"auc/backend/internal/auth"
	"auc/backend/internal/config"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
	"auc/backend/internal/platform/httpx"
)

// Cloudflare's documented test keys
// (https://developers.cloudflare.com/turnstile/troubleshooting/testing/): the always-pass
// secret accepts only the dummy token the test site keys produce; the always-fail secret
// refuses everything.
const (
	testSecretPass = config.TurnstileTestSecret // 1x0000000000000000000000000000000AA
	testSecretFail = "2x0000000000000000000000000000000AA"
	dummyToken     = "XXXX.DUMMY.TOKEN.XXXX"
)

// fakeSiteverify answers like Cloudflare does for the test keys; the real service is never
// called in tests.
func fakeSiteverify(t *testing.T, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.ParseForm() != nil {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		if r.PostForm.Has("remoteip") {
			t.Error("remoteip must not be sent")
		}
		secret, token := r.PostForm.Get("secret"), r.PostForm.Get("response")
		var body map[string]any
		switch {
		case secret == "broken":
			w.WriteHeader(http.StatusInternalServerError)
			return
		case secret != testSecretPass && secret != testSecretFail:
			body = map[string]any{"success": false, "error-codes": []string{"invalid-input-secret"}}
		case secret == testSecretPass && token == dummyToken:
			body = map[string]any{"success": true, "error-codes": []string{}}
		default:
			body = map[string]any{"success": false, "error-codes": []string{"invalid-input-response"}}
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestTurnstileVerify(t *testing.T) {
	var calls atomic.Int32
	srv := fakeSiteverify(t, &calls)
	ctx := context.Background()
	for _, tt := range []struct {
		secret, token string
		want          error
	}{
		{testSecretPass, dummyToken, nil},
		{testSecretPass, "other", ErrTurnstileFailed},
		{testSecretFail, dummyToken, ErrTurnstileFailed},
		{"wrong-secret", dummyToken, ErrTurnstileUnavailable},
		{"broken", dummyToken, ErrTurnstileUnavailable},
		{testSecretPass, "", ErrTurnstileFailed},
		{testSecretPass, strings.Repeat("x", 2049), ErrTurnstileFailed},
		{"", dummyToken, ErrTurnstileUnavailable},
	} {
		err := NewTurnstile(tt.secret, srv.URL, nil).Verify(ctx, tt.token)
		if (tt.want == nil) != (err == nil) || (tt.want != nil && !errors.Is(err, tt.want)) {
			t.Errorf("secret %q token %.10q: %v, want %v", tt.secret, tt.token, err, tt.want)
		}
	}
	// Unreachable: never accept unverified.
	dead := httptest.NewServer(http.NotFoundHandler())
	dead.Close()
	if err := NewTurnstile(testSecretPass, dead.URL, nil).Verify(ctx, dummyToken); !errors.Is(err, ErrTurnstileUnavailable) {
		t.Errorf("unreachable: %v", err)
	}
}

type intakeFixture struct {
	t       *testing.T
	pool    *pgxpool.Pool
	intake  *Intake
	handler http.Handler
	logs    *bytes.Buffer
	calls   atomic.Int32
	clock   time.Time
}

func newIntakeFixture(t *testing.T, secret string) *intakeFixture {
	t.Helper()
	f := &intakeFixture{t: t, pool: dbtest.New(t), logs: &bytes.Buffer{}, clock: time.Now()}
	srv := fakeSiteverify(t, &f.calls)
	f.intake = NewIntake(IntakeOptions{
		Pool: f.pool, Logger: slog.New(slog.NewTextHandler(f.logs, nil)),
		Turnstile: NewTurnstile(secret, srv.URL, nil), Now: func() time.Time { return f.clock },
	})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/reports", f.intake.Create)
	mux.HandleFunc("POST /api/v1/privacy-requests", f.intake.CreateRequest)
	mux.HandleFunc("POST /api/v1/privacy-requests/status", f.intake.RequestStatus)
	f.handler = httpx.RealIP(nil, nil, "")(mux)
	return f
}

func (f *intakeFixture) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.pool.Exec(context.Background(), q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

// streamer creates a user with a Twitch login and a handle; returns the user id.
func (f *intakeFixture) streamer(handle, twitchID string) string {
	f.t.Helper()
	id := uuid.Must(uuid.NewV7()).String()
	f.exec(`INSERT INTO users (id) VALUES ($1)`, id)
	f.exec(`INSERT INTO user_logins (provider, provider_user_id, user_id, display_name) VALUES ('twitch', $1, $2, $3)`, twitchID, id, handle)
	if handle != "" {
		f.exec(`INSERT INTO streamers (user_id, handle) VALUES ($1, $2)`, id, handle)
	}
	return id
}

func (f *intakeFixture) post(path, ip string, user string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	r.RemoteAddr = ip + ":1234"
	if user != "" {
		r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: user}))
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func code(w *httptest.ResponseRecorder) string {
	var e struct{ Code string }
	_ = json.Unmarshal(w.Body.Bytes(), &e)
	return e.Code
}

func TestReportIntake(t *testing.T) {
	f := newIntakeFixture(t, testSecretPass)
	streamer := f.streamer("reported", "100")
	auctionID := uuid.NewString()
	lot := 3
	ok := dto.ReportCreate{Handle: "@Reported", TargetKind: dto.ReportTargetLot, AuctionID: auctionID, LotNumber: &lot,
		TargetText: "  bad lot  ", Category: dto.ReportOffensive, Message: "line one\nline two", Locale: "ru", TurnstileToken: dummyToken}

	w := f.post("/api/v1/reports", "203.0.113.7", "", ok)
	if w.Code != http.StatusAccepted {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created dto.ReportCreated
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	var gotStreamer, kind, text, category, message, locale, status string
	var gotLot int
	if err := f.pool.QueryRow(context.Background(), `SELECT streamer_id::text, target_kind, target_text, lot_number, category, message, locale, status
		FROM reports WHERE id = $1 AND auction_id = $2`, created.ID, auctionID).
		Scan(&gotStreamer, &kind, &text, &gotLot, &category, &message, &locale, &status); err != nil {
		t.Fatal(err)
	}
	if gotStreamer != streamer || kind != "lot" || text != "bad lot" || gotLot != 3 || category != "offensive" ||
		message != "line one\nline two" || locale != "ru" || status != "open" {
		t.Fatalf("stored %s %s %q %d %s %q %s %s", gotStreamer, kind, text, gotLot, category, message, locale, status)
	}
	// Nothing about the reporter is logged.
	if strings.Contains(f.logs.String(), "203.0.113") {
		t.Fatalf("IP in logs: %s", f.logs)
	}

	bad := func(mut func(*dto.ReportCreate)) dto.ReportCreate { r := ok; mut(&r); return r }
	for name, tt := range map[string]struct {
		body   dto.ReportCreate
		status int
		code   string
	}{
		"bad kind":        {bad(func(r *dto.ReportCreate) { r.TargetKind = "user" }), 400, dto.CodeInvalid},
		"lot without id":  {bad(func(r *dto.ReportCreate) { r.AuctionID = ""; r.LotNumber = nil }), 400, dto.CodeInvalid},
		"lot without no.": {bad(func(r *dto.ReportCreate) { r.LotNumber = nil }), 400, dto.CodeInvalid},
		"bad auction id":  {bad(func(r *dto.ReportCreate) { r.AuctionID = "x" }), 400, dto.CodeInvalid},
		"nickname empty":  {bad(func(r *dto.ReportCreate) { r.TargetKind = "nickname"; r.TargetText = " " }), 400, dto.CodeInvalid},
		"target too long": {bad(func(r *dto.ReportCreate) { r.TargetText = strings.Repeat("я", 201) }), 400, dto.CodeInvalid},
		"message long":    {bad(func(r *dto.ReportCreate) { r.Message = strings.Repeat("a", 1001) }), 400, dto.CodeInvalid},
		"bad category":    {bad(func(r *dto.ReportCreate) { r.Category = "personal_data" }), 400, dto.CodeInvalid},
		"bad locale":      {bad(func(r *dto.ReportCreate) { r.Locale = "de" }), 400, dto.CodeInvalid},
		"bad handle":      {bad(func(r *dto.ReportCreate) { r.Handle = "a b" }), 400, dto.CodeInvalid},
		"control chars":   {bad(func(r *dto.ReportCreate) { r.TargetText = "a\x00b" }), 400, dto.CodeInvalid},
		"bad token":       {bad(func(r *dto.ReportCreate) { r.TurnstileToken = "nope" }), 400, dto.CodeTurnstileFailed},
		"unknown handle":  {bad(func(r *dto.ReportCreate) { r.Handle = "nobody_here" }), 404, dto.CodeNotFound},
	} {
		// A fresh address each time, so the per-IP limit does not interfere.
		w := f.post("/api/v1/reports", "198.51.100."+string(rune('1'+len(name)%9)), "", tt.body)
		if w.Code != tt.status || code(w) != tt.code {
			t.Errorf("%s: %d %s, want %d %s", name, w.Code, w.Body, tt.status, tt.code)
		}
		f.intake.limits.ReportPerIP = httpx.NewKeyLimiter(12*time.Minute, 5)
	}

	// Per IP: 5 per hour, then 429 with Retry-After; another address is unaffected.
	f.intake.limits.ReportPerIP = httpx.NewKeyLimiter(12*time.Minute, 5)
	for i := range 5 {
		if w := f.post("/api/v1/reports", "192.0.2.1", "", ok); w.Code != http.StatusAccepted {
			t.Fatalf("report %d: %d %s", i, w.Code, w.Body)
		}
	}
	w = f.post("/api/v1/reports", "192.0.2.1", "", ok)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("6th: %d %v", w.Code, w.Header())
	}
	calls := f.calls.Load()
	if w := f.post("/api/v1/reports", "192.0.2.2", "", ok); w.Code != http.StatusAccepted {
		t.Fatalf("other ip: %d", w.Code)
	}
	if f.calls.Load() != calls+1 {
		t.Fatal("a limited request must not reach Turnstile")
	}
	// IPv6 addresses share a bucket per /64.
	for i := range 5 {
		ip := "2001:db8::" + string(rune('1'+i))
		if w := f.post("/api/v1/reports", "["+ip+"]", "", ok); w.Code != http.StatusAccepted {
			t.Fatalf("v6 %d: %d", i, w.Code)
		}
	}
	if w := f.post("/api/v1/reports", "[2001:db8::ff]", "", ok); w.Code != http.StatusTooManyRequests {
		t.Fatalf("v6 /64: %d", w.Code)
	}

	// Global ceiling → 503 busy.
	f.intake.limits.ReportGlobal = httpx.NewKeyLimiter(time.Hour, 1)
	f.post("/api/v1/reports", "192.0.2.10", "", ok)
	if w := f.post("/api/v1/reports", "192.0.2.11", "", ok); w.Code != http.StatusServiceUnavailable || code(w) != dto.CodeBusy {
		t.Fatalf("global: %d %s", w.Code, w.Body)
	}
}

func TestIntakeTurnstileFailAndOff(t *testing.T) {
	f := newIntakeFixture(t, testSecretFail)
	f.streamer("reported", "100")
	body := dto.ReportCreate{Handle: "reported", TargetKind: "page", Category: "other", TurnstileToken: dummyToken}
	if w := f.post("/api/v1/reports", "192.0.2.1", "", body); w.Code != 400 || code(w) != dto.CodeTurnstileFailed {
		t.Fatalf("always-fail key: %d %s", w.Code, w.Body)
	}
	var n int
	_ = f.pool.QueryRow(context.Background(), `SELECT count(*) FROM reports`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d reports stored", n)
	}
	// No secret (prod without Turnstile): the forms answer 503.
	f.intake.turnstile = NewTurnstile("", "", nil)
	if w := f.post("/api/v1/reports", "192.0.2.2", "", body); w.Code != 503 {
		t.Fatalf("off: %d", w.Code)
	}
	if w := f.post("/api/v1/privacy-requests", "192.0.2.2", "", dto.PrivacyRequestCreate{Kind: "erasure", Handles: []string{"x"}}); w.Code != 503 {
		t.Fatalf("off: %d", w.Code)
	}
}

func TestPrivacyRequestIntake(t *testing.T) {
	f := newIntakeFixture(t, testSecretPass)
	f.streamer("streamer_a", "100")
	viewer := f.streamer("", "555")
	noTwitch := uuid.Must(uuid.NewV7()).String()
	f.exec(`INSERT INTO users (id) VALUES ($1)`, noTwitch)

	req := dto.PrivacyRequestCreate{Kind: dto.PrivacyErasure, Handles: []string{"@streamer_a", " streamer_B ", "streamer_a"},
		Nicknames: []string{"Viewer", "viewer", ""}, Details: "please erase", TurnstileToken: dummyToken}

	w := f.post("/api/v1/privacy-requests", "203.0.113.9", "", req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var created dto.PrivacyRequestCreated
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if len(created.StatusToken) != 43 {
		t.Fatalf("token %q", created.StatusToken)
	}
	var handles, nicknames []string
	var twitch, requester *string
	var hash []byte
	if err := f.pool.QueryRow(context.Background(), `SELECT handles, nicknames, twitch_user_id, requester_user_id, status_token_hash
		FROM privacy_requests WHERE id = $1`, created.ID).Scan(&handles, &nicknames, &twitch, &requester, &hash); err != nil {
		t.Fatal(err)
	}
	if strings.Join(handles, ",") != "streamer_a,streamer_B" || strings.Join(nicknames, ",") != "Viewer" || twitch != nil || requester != nil {
		t.Fatalf("stored %v %v %v %v", handles, nicknames, twitch, requester)
	}
	if bytes.Contains(hash, []byte(created.StatusToken)) || len(hash) != 32 {
		t.Fatal("only the hash is stored")
	}
	if strings.Contains(f.logs.String(), "203.0.113") {
		t.Fatalf("IP in logs: %s", f.logs)
	}

	// Status: the right token answers; a wrong token and an unknown id get the same 404.
	w = f.post("/api/v1/privacy-requests/status", "203.0.113.9", "", dto.PrivacyStatusRequest{ID: created.ID, Token: created.StatusToken})
	var st dto.PrivacyStatus
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if w.Code != 200 || st.Kind != "erasure" || st.Status != "open" || st.ClosedAt != nil {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	other := strings.Repeat("A", 43)
	for name, body := range map[string]dto.PrivacyStatusRequest{
		"wrong token": {ID: created.ID, Token: other},
		"unknown id":  {ID: uuid.NewString(), Token: created.StatusToken},
		"bad id":      {ID: "x", Token: created.StatusToken},
		"bad token":   {ID: created.ID, Token: "!!"},
	} {
		w := f.post("/api/v1/privacy-requests/status", "203.0.113.9", "", body)
		if w.Code != 404 || w.Body.String() != `{"code":"not_found","message":"no such request"}`+"\n" {
			t.Errorf("%s: %d %q", name, w.Code, w.Body)
		}
	}

	// verifyTwitch: 401 without a session; the session's Twitch id with one.
	verify := req
	verify.VerifyTwitch = true
	if w := f.post("/api/v1/privacy-requests", "203.0.113.10", "", verify); w.Code != 401 {
		t.Fatalf("verify anonymous: %d", w.Code)
	}
	if w := f.post("/api/v1/privacy-requests", "203.0.113.10", noTwitch, verify); w.Code != 400 {
		t.Fatalf("verify without twitch: %d", w.Code)
	}
	w = f.post("/api/v1/privacy-requests", "203.0.113.10", viewer, verify)
	if w.Code != 201 {
		t.Fatalf("verify: %d %s", w.Code, w.Body)
	}
	_ = json.Unmarshal(w.Body.Bytes(), &created)
	if err := f.pool.QueryRow(context.Background(), `SELECT twitch_user_id, requester_user_id FROM privacy_requests WHERE id = $1`,
		created.ID).Scan(&twitch, &requester); err != nil || twitch == nil || *twitch != "555" || requester == nil || *requester != viewer {
		t.Fatalf("verified %v %v %v", twitch, requester, err)
	}

	bad := func(mut func(*dto.PrivacyRequestCreate)) dto.PrivacyRequestCreate { r := req; mut(&r); return r }
	for name, body := range map[string]dto.PrivacyRequestCreate{
		"kind":          bad(func(r *dto.PrivacyRequestCreate) { r.Kind = "delete" }),
		"no handles":    bad(func(r *dto.PrivacyRequestCreate) { r.Handles = []string{" "} }),
		"11 handles":    bad(func(r *dto.PrivacyRequestCreate) { r.Handles = strings.Split("a,b,c,d,e,f,g,h,i,j,k", ",") }),
		"long nickname": bad(func(r *dto.PrivacyRequestCreate) { r.Nicknames = []string{strings.Repeat("n", 65)} }),
		"long details":  bad(func(r *dto.PrivacyRequestCreate) { r.Details = strings.Repeat("d", 1001) }),
	} {
		if w := f.post("/api/v1/privacy-requests", "198.51.100.1", "", body); w.Code != 400 || code(w) != dto.CodeInvalid {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := f.post("/api/v1/privacy-requests", "198.51.100.1", "", bad(func(r *dto.PrivacyRequestCreate) { r.TurnstileToken = "x" })); code(w) != dto.CodeTurnstileFailed {
		t.Errorf("token: %d %s", w.Code, w.Body)
	}

	// 3 per day per IP (one used by the turnstile failure above).
	for range 2 {
		if w := f.post("/api/v1/privacy-requests", "198.51.100.1", "", req); w.Code != 201 {
			t.Fatalf("within limit: %d %s", w.Code, w.Body)
		}
	}
	if w := f.post("/api/v1/privacy-requests", "198.51.100.1", "", req); w.Code != 429 {
		t.Fatalf("4th: %d", w.Code)
	}
}
