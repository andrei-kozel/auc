package moderators

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	iomodel "github.com/prometheus/client_model/go"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/platform/crypto"
	"auc/backend/internal/realtime"
	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/twitchtest"
)

// syncBuffer is a log sink safe for the server's goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// ienv is the import flow against a fake Twitch: a streamer whose Twitch login is the fake's
// default user (12345), the handler behind a test server that attaches the streamer to every
// request (X-Test-User: none removes it, any other value is the user id), PKCE on.
type ienv struct {
	*fixture
	fake     *twitchtest.Fake
	h        *Handler
	srv      *httptest.Server
	notes    *recorder
	logs     *syncBuffer
	metrics  *Metrics
	streamer string
	// failValidate makes Twitch's /validate answer 500.
	failValidate atomic.Bool
}

func newImportEnv(t *testing.T, opts ...func(*HandlerOptions)) *ienv {
	t.Helper()
	f := newFixture(t)
	e := &ienv{fixture: f, fake: twitchtest.New(t, twitchtest.Options{}), notes: &recorder{}, logs: &syncBuffer{}, metrics: NewMetrics()}
	e.streamer = f.user("Cool_Streamer", twitchtest.DefaultUserID, "cool_streamer")
	mux := http.NewServeMux()
	e.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id := r.Header.Get("X-Test-User"); id != "none" {
			if id == "" {
				id = e.streamer
			}
			r = r.WithContext(auth.WithUser(r.Context(), auth.User{ID: id}))
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(e.srv.Close)
	// Twitch is reached through a proxy to the fake that can fail /validate.
	tw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/validate" && e.failValidate.Load() {
			http.Error(w, "injected failure", http.StatusInternalServerError)
			return
		}
		e.fake.Handler().ServeHTTP(w, r)
	}))
	t.Cleanup(tw.Close)
	base, _ := url.Parse(e.srv.URL)
	o := HandlerOptions{
		Store: f.store, PublicBaseURL: base, Notifier: e.notes, PublishUser: e.notes.publish, Now: f.now,
		Logger: slog.New(slog.NewTextHandler(e.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Twitch: twitch.New(twitch.Config{ClientID: e.fake.ClientID, ClientSecret: e.fake.ClientSecret,
			Issuer: tw.URL, APIURL: tw.URL + "/helix"}),
		Keyring: crypto.NewEphemeralKeyring(), PKCE: true, Metrics: e.metrics,
	}
	for _, opt := range opts {
		opt(&o)
	}
	e.h = NewHandler(o)
	mux.HandleFunc("GET /api/v1/moderators/twitch/import", e.h.ImportStart)
	mux.HandleFunc("GET /api/v1/moderators/twitch/callback", e.h.ImportCallback)
	return e
}

// browser does not follow redirects and keeps cookies.
func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (e *ienv) get(c *http.Client, target string, hdr ...string) *http.Response {
	e.t.Helper()
	req, err := http.NewRequest(http.MethodGet, target, nil)
	if err != nil {
		e.t.Fatal(err)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	resp.Body.Close()
	return resp
}

const importPath = "/api/v1/moderators/twitch/import"

// importFlow runs start → fake consent → callback with the default returnTo and returns the
// final redirect and the authorization code Twitch handed back ("" when consent was denied).
func (e *ienv) importFlow(hdr ...string) (*url.URL, string) {
	e.t.Helper()
	b := browser()
	resp := e.get(b, e.srv.URL+importPath, hdr...)
	if resp.StatusCode != http.StatusFound {
		e.t.Fatalf("start status %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	resp = e.get(b, resp.Header.Get("Location")) // the fake's consent
	if resp.StatusCode != http.StatusFound {
		e.t.Fatalf("authorize status %d", resp.StatusCode)
	}
	back, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	resp = e.get(b, back.String(), hdr...) // our callback
	if resp.StatusCode != http.StatusSeeOther {
		e.t.Fatalf("callback status %d", resp.StatusCode)
	}
	u, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		e.t.Fatal(err)
	}
	return u, back.Query().Get("code")
}

// noSecretsLogged fails if the code or any token of the fake (user-…, refresh-…) was logged.
func (e *ienv) noSecretsLogged(code string) {
	e.t.Helper()
	logs := e.logs.String()
	if (code != "" && strings.Contains(logs, code)) || strings.Contains(logs, "user-") || strings.Contains(logs, "refresh-") {
		e.t.Fatalf("a code or token was logged:\n%s", logs)
	}
}

func (e *ienv) metric(result string) float64 {
	e.t.Helper()
	var m iomodel.Metric
	if err := e.metrics.imports.WithLabelValues(result).Write(&m); err != nil {
		e.t.Fatal(err)
	}
	return m.GetCounter().GetValue()
}

func (e *ienv) noTokensLeft() {
	e.t.Helper()
	for _, id := range []string{twitchtest.DefaultUserID, twitchtest.OtherUserID} {
		if n := e.fake.UserTokens(id); n != 0 {
			e.t.Fatalf("user %s keeps %d tokens", id, n)
		}
	}
}

func twitchUsers(ids ...string) []twitchtest.User {
	out := make([]twitchtest.User, 0, len(ids))
	for _, id := range ids {
		out = append(out, twitchtest.User{ID: id, Login: "mod_" + id, DisplayName: "Mod_" + id})
	}
	return out
}

func TestImportHappyPath(t *testing.T) {
	e := newImportEnv(t)
	ctx := context.Background()
	user := e.user("Alice", "201", "")  // already uses auc → active
	already := e.user("Bob", "203", "") // already a moderator → skipped
	_, token := e.invite(e.streamer, auction.PresetModerator)
	if _, err := e.store.AcceptInvite(ctx, token, already, 0); err != nil {
		t.Fatal(err)
	}
	e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers("201", "202", "203")) // 202: a stranger → pending

	u, code := e.importFlow()
	if u.Path != "/settings" || u.Fragment != "moderators" {
		t.Fatalf("redirect = %s", u)
	}
	if got := u.Query().Encode(); got != "imported=1&pending=1&skipped=1" {
		t.Fatalf("query = %s", got)
	}
	grants, _ := e.list(e.streamer)
	if len(grants) != 3 {
		t.Fatalf("grants = %+v", grants)
	}
	if n := e.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1 AND user_id = $2 AND status = 'active' AND preset = 'helper' AND source = 'twitch'`, e.streamer, user); n != 1 {
		t.Fatalf("%d active imported grants of Alice", n)
	}
	if n := e.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1 AND twitch_user_id = '202' AND status = 'pending'`, e.streamer); n != 1 {
		t.Fatalf("%d pending grants of the stranger", n)
	}
	e.noTokensLeft()
	if !slices.Equal(e.notes.grants, []string{e.streamer}) {
		t.Fatalf("GrantsChanged = %v", e.notes.grants)
	}
	wantLists(t, e.notes, e.streamer) // the streamer's other tabs
	want := realtime.ServerMessage{Type: realtime.MsgAccess, StreamerID: e.streamer, Role: realtime.AccessRoleModerator,
		Permissions: auction.Presets[ImportPreset].Names(), Preset: string(ImportPreset)}
	if len(e.notes.published) != 1 || e.notes.published[0].userID != user ||
		e.notes.published[0].msg.Type != want.Type || e.notes.published[0].msg.StreamerID != want.StreamerID ||
		e.notes.published[0].msg.Role != want.Role || e.notes.published[0].msg.Preset != want.Preset ||
		!slices.Equal(e.notes.published[0].msg.Permissions, want.Permissions) {
		t.Fatalf("published = %+v", e.notes.published)
	}
	if got := e.metric("ok"); got != 1 {
		t.Fatalf("ok = %v", got)
	}
	if e.fake.CountCalls("POST", "/revoke") == 0 {
		t.Fatal("token not revoked")
	}
	if !strings.Contains(e.logs.String(), "moderators imported from twitch") {
		t.Fatalf("logs:\n%s", e.logs.String())
	}
	e.noSecretsLogged(code)
}

func TestImportRefusals(t *testing.T) {
	tests := []struct {
		name, want, metric string
		setup              func(e *ienv)
	}{
		{"cancelled", ImportCancelled, "cancelled", func(e *ienv) { e.fake.DenyNext() }},
		{"wrong account", ImportWrongAccount, "wrong_account", func(e *ienv) { e.fake.SetChannelUser(twitchtest.OtherUserID) }},
		{"missing scopes", ImportMissingScopes, "missing_scopes", func(e *ienv) { e.fake.SetGrantScopes([]string{"user:read:email"}) }},
		{"helix 500", ImportTwitchUnavailable, "twitch_unavailable", func(e *ienv) {
			e.fake.FailNext("GET", "/helix/moderation/moderators", http.StatusInternalServerError, 1)
		}},
		// A failure right after the exchange: the issued grant is still revoked.
		{"validate 500", ImportTwitchUnavailable, "twitch_unavailable", func(e *ienv) { e.failValidate.Store(true) }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newImportEnv(t)
			e.user("Alice", "201", "")
			e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers("201", "202"))
			e.fake.SetModerators(twitchtest.OtherUserID, twitchUsers("201", "202"))
			tt.setup(e)
			u, code := e.importFlow()
			if got := u.Query().Get("import_error"); got != tt.want || u.Path != "/settings" || u.Fragment != "moderators" {
				t.Fatalf("redirect = %s, want import_error=%s", u, tt.want)
			}
			if u.Query().Has("imported") {
				t.Fatalf("redirect = %s", u)
			}
			if n := e.count(`SELECT count(*) FROM moderator_grants`); n != 0 {
				t.Fatalf("%d grants stored", n)
			}
			if len(e.notes.grants) != 0 || len(e.notes.published) != 0 {
				t.Fatalf("notified: %v %v", e.notes.grants, e.notes.published)
			}
			wantLists(t, e.notes)
			e.noTokensLeft()
			if got := e.metric(tt.metric); got != 1 {
				t.Fatalf("%s = %v", tt.metric, got)
			}
			e.noSecretsLogged(code)
		})
	}
}

func TestImportStateChecks(t *testing.T) {
	e := newImportEnv(t)
	other := e.user("Other", "777", "someone_else")
	callback := e.srv.URL + "/api/v1/moderators/twitch/callback"
	wantErr := func(what string, resp *http.Response, code string) {
		t.Helper()
		u, err := url.Parse(resp.Header.Get("Location"))
		if resp.StatusCode != http.StatusSeeOther || err != nil || u.Query().Get("import_error") != code {
			t.Fatalf("%s → %d %s, want import_error=%s", what, resp.StatusCode, resp.Header.Get("Location"), code)
		}
	}
	// consent starts an import in a new browser and returns it with the callback URL.
	consent := func() (*http.Client, string) {
		b := browser()
		resp := e.get(b, e.srv.URL+importPath)
		resp = e.get(b, resp.Header.Get("Location"))
		return b, resp.Header.Get("Location")
	}

	wantErr("no cookie", e.get(browser(), callback+"?code=x&state=y"), ImportExpired)

	b, back := consent()
	wantErr("another user's cookie", e.get(b, back, "X-Test-User", other), ImportExpired)

	b, _ = consent()
	wantErr("state mismatch", e.get(b, callback+"?code=x&state=forged"), ImportFailed)

	// ?error= from a link elsewhere (no matching state) never says "cancelled".
	b, _ = consent()
	wantErr("forged error", e.get(b, callback+"?error=access_denied&state=forged"), ImportFailed)

	b, back = consent()
	e.advance(importStateTTL + time.Minute)
	wantErr("expired cookie", e.get(b, back), ImportExpired)

	if n := e.fake.CountCalls("POST", "/token"); n != 0 {
		t.Fatalf("%d token calls", n)
	}
	if n := e.count(`SELECT count(*) FROM moderator_grants`); n != 0 {
		t.Fatalf("%d grants", n)
	}
	if e.metric("expired") != 3 || e.metric("failed") != 2 || e.metric("cancelled") != 0 {
		t.Fatalf("expired = %v, failed = %v", e.metric("expired"), e.metric("failed"))
	}
}

func TestImportTruncates(t *testing.T) {
	e := newImportEnv(t)
	ids := make([]string, MaxImport+1)
	for i := range ids {
		ids[i] = strconv.Itoa(100000 + i)
	}
	// The 1,001st was imported earlier: the truncated list misses them, which must not count
	// as no longer a moderator.
	last := ids[MaxImport]
	e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers(last))
	if u, _ := e.importFlow(); u.Query().Get("pending") != "1" {
		t.Fatalf("first import = %s", u)
	}
	e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers(ids...))
	u, _ := e.importFlow()
	q := u.Query()
	imported, _ := strconv.Atoi(q.Get("imported"))
	pending, _ := strconv.Atoi(q.Get("pending"))
	if imported+pending != MaxImport || q.Get("truncated") != "1" || q.Has("gone") || q.Get("skipped") != "0" {
		t.Fatalf("redirect = %s", u)
	}
	if n := e.count(`SELECT count(*) FROM moderator_grants`); n != MaxImport+1 {
		t.Fatalf("%d grants, want the 1,000 imported and the earlier one", n)
	}
}

func TestReimportKeepsFormerModerators(t *testing.T) {
	e := newImportEnv(t)
	e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers("201", "202"))
	if u, _ := e.importFlow(); u.Query().Encode() != "imported=0&pending=2&skipped=0" {
		t.Fatalf("first import = %s", u)
	}
	e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers("201"))
	u, _ := e.importFlow()
	if u.Query().Encode() != "gone=1&imported=0&pending=0&skipped=1" || u.Fragment != "moderators" {
		t.Fatalf("re-import = %s", u)
	}
	if n := e.count(`SELECT count(*) FROM moderator_grants WHERE twitch_user_id = '202'`); n != 1 {
		t.Fatal("the former moderator's grant was removed")
	}
	if e.metric("ok") != 2 {
		t.Fatalf("ok = %v", e.metric("ok"))
	}
}

func TestImportStart(t *testing.T) {
	e := newImportEnv(t)
	b := browser()

	resp := e.get(b, e.srv.URL+importPath, "X-Test-User", "none")
	if resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != "/login" {
		t.Fatalf("anonymous → %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	viewer := e.user("Viewer", "888", "")
	resp = e.get(b, e.srv.URL+importPath+"?returnTo=/settings%23moderators", "X-Test-User", viewer)
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || loc != "/settings?import_error=handle_required#moderators" {
		t.Fatalf("no handle → %d %s", resp.StatusCode, loc)
	}

	resp = e.get(b, e.srv.URL+importPath+"?returnTo=/settings%3Ftab%3D1%23moderators")
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("start → %d", resp.StatusCode)
	}
	if resp.Header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("Referrer-Policy %q", resp.Header.Get("Referrer-Policy"))
	}
	authz, err := url.Parse(resp.Header.Get("Location"))
	if err != nil || authz.Scheme+"://"+authz.Host != e.h.o.Twitch.Issuer() || authz.Path != "/authorize" {
		t.Fatalf("authorize URL %s", resp.Header.Get("Location"))
	}
	q := authz.Query()
	if q.Get("scope") != "moderation:read" || q.Get("force_verify") != "true" || q.Get("response_type") != "code" ||
		q.Get("client_id") != e.fake.ClientID || q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" ||
		q.Get("state") == "" || q.Get("redirect_uri") != e.srv.URL+"/api/v1/moderators/twitch/callback" {
		t.Fatalf("authorize query %v", q)
	}
	var c *http.Cookie
	for _, k := range resp.Cookies() {
		if k.Name == "auc_modimport" {
			c = k
		}
	}
	if c == nil || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != 600 || c.Value == "" {
		t.Fatalf("cookie %+v", c)
	}
	if strings.Contains(c.Value, q.Get("state")) {
		t.Fatal("the state is readable in the cookie")
	}
	// The returnTo (with its own query) comes back on the callback.
	resp = e.get(b, authz.String())
	resp = e.get(b, resp.Header.Get("Location"))
	if loc := resp.Header.Get("Location"); loc != "/settings?tab=1&imported=0&pending=0&skipped=0#moderators" {
		t.Fatalf("result → %s", loc)
	}

	// The streamer started once; four more pass, the sixth within a minute is refused.
	for i := range 4 {
		if resp := e.get(browser(), e.srv.URL+importPath); resp.StatusCode != http.StatusFound {
			t.Fatalf("start %d → %d", i+2, resp.StatusCode)
		}
	}
	resp = e.get(browser(), e.srv.URL+importPath)
	if loc := resp.Header.Get("Location"); resp.StatusCode != http.StatusSeeOther || loc != "/settings?import_error=rate_limited#moderators" {
		t.Fatalf("sixth start → %d %s", resp.StatusCode, loc)
	}
	// An open redirect is never followed.
	resp = e.get(browser(), e.srv.URL+importPath+"?returnTo=//evil.example", "X-Test-User", viewer)
	if loc := resp.Header.Get("Location"); loc != "/?import_error=handle_required" {
		t.Fatalf("open redirect: %s", loc)
	}
	if e.metric("rate_limited") != 1 || e.metric("not_streamer") != 2 || e.metric("ok") != 1 {
		t.Fatalf("rate_limited = %v, not_streamer = %v, ok = %v", e.metric("rate_limited"), e.metric("not_streamer"), e.metric("ok"))
	}
}

// A callback by a user who lost the handle meanwhile (or never had one) is refused before
// the code is exchanged.
func TestImportCallbackNeedsAHandle(t *testing.T) {
	e := newImportEnv(t)
	b := browser()
	resp := e.get(b, e.srv.URL+importPath)
	resp = e.get(b, resp.Header.Get("Location"))
	e.exec(`DELETE FROM streamers WHERE user_id = $1`, e.streamer)
	resp = e.get(b, resp.Header.Get("Location"))
	if loc := resp.Header.Get("Location"); loc != "/settings?import_error=handle_required#moderators" {
		t.Fatalf("callback without a handle → %s", loc)
	}
	if n := e.fake.CountCalls("POST", "/token"); n != 0 {
		t.Fatalf("%d token calls", n)
	}
}

func TestGrantOf(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	s := f.user("S", "1", "streamer_s")
	m := f.user("M", "2", "")
	if _, err := f.store.GrantOf(ctx, s, m); err != ErrNotFound {
		t.Fatalf("no grant: %v", err)
	}
	if _, err := f.store.GrantOf(ctx, "bad", m); err != ErrNotFound {
		t.Fatalf("bad id: %v", err)
	}
	_, token := f.invite(s, auction.PresetCohost)
	if _, err := f.store.AcceptInvite(ctx, token, m, 0); err != nil {
		t.Fatal(err)
	}
	g, err := f.store.GrantOf(ctx, s, m)
	if err != nil || g.UserID != m || g.Preset != auction.PresetCohost || g.Permissions != auction.Presets[auction.PresetCohost] || g.Status != StatusActive {
		t.Fatalf("grant = %+v, %v", g, err)
	}
}

// connHook is HasChannelConnection for a streamer whose M3 connection with tokens is to
// channel ("" = none); err fails every lookup. It records what it was asked.
type connHook struct {
	channel string
	err     error
	mu      sync.Mutex
	asked   []string // "<streamer id>/<twitch id>"
}

func (c *connHook) has(_ context.Context, streamerID, twitchID string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.asked = append(c.asked, streamerID+"/"+twitchID)
	if c.err != nil {
		return false, c.err
	}
	return c.channel != "" && (twitchID == "" || twitchID == c.channel), nil
}

// The import never revokes its grant while the streamer has a channel-points connection with
// tokens for that channel (M3's rule, m3-design §5.2 step 3): whether Twitch's revoke reaches
// the other grant of the same client is undocumented.
func TestImportKeepsTheGrantOfAConnectedChannel(t *testing.T) {
	tests := []struct {
		name    string
		channel string // the connection's channel, "" = none
		lookup  error
		setup   func(e *ienv)
		wantErr string // import_error, "" = imported
		asked   string // the Twitch id the hook is asked about ("" = unknown)
		kept    bool
	}{
		{name: "connection to this channel", channel: twitchtest.DefaultUserID, asked: twitchtest.DefaultUserID, kept: true},
		{name: "validate failed, a connection exists", channel: twitchtest.DefaultUserID,
			setup: func(e *ienv) { e.failValidate.Store(true) }, wantErr: ImportTwitchUnavailable, kept: true},
		{name: "the lookup fails", lookup: errors.New("db down"), asked: twitchtest.DefaultUserID, kept: true},
		{name: "connection to another channel", channel: twitchtest.OtherUserID, asked: twitchtest.DefaultUserID},
		{name: "no connection", asked: twitchtest.DefaultUserID},
		// Consent from another Twitch account: its grant is not the connection's.
		{name: "wrong account", channel: twitchtest.DefaultUserID,
			setup: func(e *ienv) { e.fake.SetChannelUser(twitchtest.OtherUserID) }, wantErr: ImportWrongAccount,
			asked: twitchtest.OtherUserID},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			hook := &connHook{channel: tt.channel, err: tt.lookup}
			e := newImportEnv(t, func(o *HandlerOptions) { o.HasChannelConnection = hook.has })
			e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers("201"))
			if tt.setup != nil {
				tt.setup(e)
			}
			u, code := e.importFlow()
			if got := u.Query().Get("import_error"); got != tt.wantErr {
				t.Fatalf("redirect = %s, want import_error=%q", u, tt.wantErr)
			}
			hook.mu.Lock()
			asked := slices.Clone(hook.asked)
			hook.mu.Unlock()
			if want := []string{e.streamer + "/" + tt.asked}; !slices.Equal(asked, want) {
				t.Fatalf("asked %v, want %v", asked, want)
			}
			revokes := e.fake.CountCalls(http.MethodPost, "/revoke")
			if tt.kept {
				if revokes != 0 || e.fake.UserTokens(twitchtest.DefaultUserID) == 0 {
					t.Fatalf("revoked (%d calls) despite the connection", revokes)
				}
				if !strings.Contains(e.logs.String(), "moderator import: revoke skipped") {
					t.Fatalf("logs:\n%s", e.logs.String())
				}
			} else {
				if revokes == 0 {
					t.Fatal("not revoked")
				}
				e.noTokensLeft()
			}
			e.noSecretsLogged(code)
		})
	}
}

// An existing user the limit blocked activates when the streamer re-imports after a slot
// freed up (m4-design §2.3 step 5), counted as imported and told about their access.
func TestReimportActivatesWhenASlotFrees(t *testing.T) {
	e := newImportEnv(t, func(o *HandlerOptions) { o.MaxModerators = 1 })
	ctx := context.Background()
	first := e.user("First", "301", "")
	_, token := e.invite(e.streamer, auction.PresetModerator)
	if _, err := e.store.AcceptInvite(ctx, token, first, 1); err != nil {
		t.Fatal(err)
	}
	bob := e.user("Bob", "201", "")
	e.fake.SetModerators(twitchtest.DefaultUserID, twitchUsers("201"))
	if u, _ := e.importFlow(); u.Query().Encode() != "imported=0&limited=1&pending=0&skipped=0" {
		t.Fatalf("import at the limit = %s", u)
	}
	if len(e.notes.published) != 0 {
		t.Fatalf("published = %+v", e.notes.published)
	}
	grants, _ := e.list(e.streamer)
	for _, g := range grants {
		if g.UserID == first {
			if _, err := e.store.Remove(ctx, e.streamer, g.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	u, _ := e.importFlow()
	if u.Query().Encode() != "imported=1&pending=0&skipped=0" {
		t.Fatalf("re-import = %s", u)
	}
	if n := e.count(`SELECT count(*) FROM moderator_grants WHERE streamer_id = $1 AND user_id = $2 AND status = 'active'`, e.streamer, bob); n != 1 {
		t.Fatalf("%d active grants of Bob", n)
	}
	if len(e.notes.published) != 1 || e.notes.published[0].userID != bob || e.notes.published[0].msg.Type != realtime.MsgAccess {
		t.Fatalf("published = %+v", e.notes.published)
	}
}
