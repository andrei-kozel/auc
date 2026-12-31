package settings

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"auc/backend/internal/auction"
	"auc/backend/internal/auth"
	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/db/dbtest"
)

func TestValidateReportsEveryProblem(t *testing.T) {
	s := Defaults()
	s.Timer.InitialMs = 0
	s.Timer.ExtendOnBid.Ms = 11 * 60_000
	s.Display.QueueSort = "random"
	s.AuctionTypes = []dto.CustomAuctionType{{ID: "board-games", Name: "  Board   games "}, {ID: "board-games", Name: "x"}, {ID: "Bad", Name: ""}}
	err := Validate(&s)
	var inv *InvalidError
	if !errors.As(err, &inv) {
		t.Fatalf("err = %v, want *InvalidError", err)
	}
	for _, want := range []string{"timer.initialMs", "extendOnBid", "queueSort", "used twice", "auctionTypes[2].id", "auctionTypes[2].name"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("problems lack %q: %v", want, err)
		}
	}
	if s.AuctionTypes[0].Name != "Board games" {
		t.Errorf("name not normalised: %q", s.AuctionTypes[0].Name)
	}
	d := Defaults()
	if err := Validate(&d); err != nil {
		t.Fatalf("defaults invalid: %v", err)
	}
}

func TestTimerRulesMapsDisabledToZero(t *testing.T) {
	s := Defaults()
	s.Timer.ExtendOnNewLot = dto.ExtendRule{Enabled: true, Ms: 30_000}
	r := TimerRules(s)
	if r.InitialMs != 600_000 || r.ExtendOnNewLotMs != 30_000 || r.ExtendOnBidMs != 0 || r.ExtendOnLeaderChangeMs != 0 || r.SkipAboveMs != 120_000 {
		t.Fatalf("rules = %+v", r)
	}
}

func TestStoreVersioning(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	st := NewStore(pool)
	user := uuid.Must(uuid.NewV7()).String()
	if _, err := pool.Exec(ctx, `INSERT INTO users (id) VALUES ($1)`, user); err != nil {
		t.Fatal(err)
	}

	got, err := st.Get(ctx, user)
	if err != nil || got.Version != 0 || got.Timer.InitialMs != 600_000 || got.AuctionTypes == nil {
		t.Fatalf("defaults = %+v, %v", got, err)
	}
	// No handle yet: nothing can be stored.
	if _, err := st.Put(ctx, user, got); !errors.Is(err, ErrHandleRequired) {
		t.Fatalf("put without a handle: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'settings_user')`, user); err != nil {
		t.Fatal(err)
	}

	got.Timer.InitialMs = 90_000
	got.AuctionTypes = []dto.CustomAuctionType{{ID: "board-games", Name: "Board games"}}
	v1, err := st.Put(ctx, user, got)
	if err != nil || v1.Version != 1 {
		t.Fatalf("first put = %+v, %v", v1, err)
	}
	// A second writer with the old version loses.
	var conflict *ConflictError
	if _, err := st.Put(ctx, user, got); !errors.As(err, &conflict) || conflict.Current != 1 {
		t.Fatalf("stale put: %v", err)
	}
	v1.Display.Pinning = false
	v2, err := st.Put(ctx, user, v1)
	if err != nil || v2.Version != 2 {
		t.Fatalf("second put = %+v, %v", v2, err)
	}
	read, err := st.Get(ctx, user)
	if err != nil || read.Version != 2 || read.Timer.InitialMs != 90_000 || read.Display.Pinning || len(read.AuctionTypes) != 1 {
		t.Fatalf("read back = %+v, %v", read, err)
	}
	if label, ok := CustomTypeLabel(read, "board-games"); !ok || label != "Board games" {
		t.Errorf("custom label = %q, %v", label, ok)
	}

	// A row written before a field existed reads that field's default.
	if _, err := pool.Exec(ctx, `UPDATE streamer_settings SET settings = '{"timer":{"initialMs":5000}}' WHERE streamer_id = $1`, user); err != nil {
		t.Fatal(err)
	}
	read, err = st.Get(ctx, user)
	if err != nil || read.Timer.InitialMs != 5000 || read.Timer.StepMs != 60_000 || !read.Display.ShowChances || read.Display.LotSort != "amount" {
		t.Fatalf("partial row = %+v, %v", read, err)
	}
}

// TestCenterImageURLValidation is the URL table of m2-design §7.2: https with a host only.
func TestCenterImageURLValidation(t *testing.T) {
	for _, c := range []struct {
		url string
		ok  bool
	}{
		{"https://cdn.example.com/img.png", true},
		{"https://example.com:8443/a/b.svg?x=1#f", true},
		{"HTTPS://example.com/a.png", true},
		{"https://[2001:db8::1]/a.png", true},
		{"http://example.com/a.png", false},
		{"javascript:alert(1)", false},
		{"data:image/png;base64,AAAA", false},
		{"//example.com/a.png", false},
		{"/relative.png", false},
		{"https://", false},
		{"https:///a.png", false},
		{"https://:443/a.png", false},
		{"https:example.com/a.png", false},
		{"https://user:pass@example.com/a.png", false},
		{"https://user@example.com/a.png", false},
		{"https://example.com/a b.png", false},
		{"https://example.com/a\tb.png", false},
		{"https://example.com/\x00.png", false},
		{"https://example.com/\u202e.png", false},
		{"https://example.com/\ufeff.png", false},
		{"https://example.com/%zz", false},
		{"https://example.com/" + strings.Repeat("a", 2048), false},
		{"https://example.com/" + strings.Repeat("a", 2048-len("https://example.com/")), true},
	} {
		msg := CheckImageURL(c.url)
		if (msg == "") != c.ok {
			t.Errorf("CheckImageURL(%q) = %q, want ok=%v", c.url, msg, c.ok)
		}
		s := Defaults()
		s.Wheel.CenterImage = dto.CenterImage{Kind: dto.CenterImageURL, URL: c.url}
		if err := Validate(&s); (err == nil) != c.ok {
			t.Errorf("Validate with url %q: %v, want ok=%v", c.url, err, c.ok)
		}
	}
}

func TestWheelSettingsValidation(t *testing.T) {
	d := Defaults()
	if d.Wheel.Duration.Mode != dto.WheelDurationFixed || d.Wheel.Duration.FixedMs != 12_000 || d.Wheel.Dividing != 1 ||
		d.Wheel.CenterImage.Kind != dto.CenterImageBuiltin || d.Wheel.CenterImage.Builtin != "logo" {
		t.Fatalf("wheel defaults = %+v", d.Wheel)
	}
	for name, c := range map[string]struct {
		mod  func(w *dto.WheelSettings)
		want string // "" = valid
	}{
		"random range": {func(w *dto.WheelSettings) {
			w.Duration = dto.WheelDuration{Mode: "random", FixedMs: 5000, MinMs: 3000, MaxMs: 10_000}
		}, ""},
		"random equal bounds": {func(w *dto.WheelSettings) { w.Duration.Mode, w.Duration.MinMs, w.Duration.MaxMs = "random", 5000, 5000 }, ""},
		"max below min":       {func(w *dto.WheelSettings) { w.Duration.MinMs, w.Duration.MaxMs = 9000, 8000 }, "wheel.duration.maxMs"},
		"unknown format":      {func(w *dto.WheelSettings) { w.Format = "spicy" }, "wheel.format"},
		"group too big":       {func(w *dto.WheelSettings) { w.Group = 5 }, "wheel.group"},
		"show too small":      {func(w *dto.WheelSettings) { w.Show = 1 }, "wheel.show"},
		"round too long":      {func(w *dto.WheelSettings) { w.RoundMs = 60_001 }, "wheel.roundMs"},
		"fixed too short":     {func(w *dto.WheelSettings) { w.Duration.FixedMs = 999 }, "wheel.duration.fixedMs"},
		"fixed too long":      {func(w *dto.WheelSettings) { w.Duration.FixedMs = 60_001 }, "wheel.duration.fixedMs"},
		"min too short":       {func(w *dto.WheelSettings) { w.Duration.MinMs = 0 }, "wheel.duration.minMs"},
		"unknown mode":        {func(w *dto.WheelSettings) { w.Duration.Mode = "" }, "wheel.duration.mode"},
		"dividing 8":          {func(w *dto.WheelSettings) { w.Dividing = 8 }, ""},
		"dividing 0":          {func(w *dto.WheelSettings) { w.Dividing = 0 }, "wheel.dividing"},
		"dividing 9":          {func(w *dto.WheelSettings) { w.Dividing = 9 }, "wheel.dividing"},
		"builtin crown":       {func(w *dto.WheelSettings) { w.CenterImage.Builtin = "crown" }, ""},
		"builtin unknown":     {func(w *dto.WheelSettings) { w.CenterImage.Builtin = "skull" }, "wheel.centerImage.builtin"},
		"kind none":           {func(w *dto.WheelSettings) { w.CenterImage = dto.CenterImage{Kind: "none"} }, ""},
		"kind unknown":        {func(w *dto.WheelSettings) { w.CenterImage.Kind = "emote" }, "wheel.centerImage.kind"},
		"url missing":         {func(w *dto.WheelSettings) { w.CenterImage = dto.CenterImage{Kind: "url"} }, "wheel.centerImage.url"},
		"url kept while off":  {func(w *dto.WheelSettings) { w.CenterImage.URL = "https://example.com/a.png" }, ""},
		"bad url while off":   {func(w *dto.WheelSettings) { w.CenterImage.URL = "http://example.com/a.png" }, "wheel.centerImage.url"},
	} {
		s := Defaults()
		c.mod(&s.Wheel)
		err := Validate(&s)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want a problem with %s", name, err, c.want)
		}
	}
	// A tab from before the games sends none of their settings: the defaults.
	old := Defaults()
	old.Wheel.Format, old.Wheel.Group, old.Wheel.Show, old.Wheel.RoundMs = "", 0, 0, 0
	if err := Validate(&old); err != nil || old.Wheel != Defaults().Wheel {
		t.Fatalf("without game settings: %v, %+v", err, old.Wheel)
	}
	// An empty builtin with kind builtin gets the default image.
	s := Defaults()
	s.Wheel.CenterImage.Builtin = ""
	if err := Validate(&s); err != nil || s.Wheel.CenterImage.Builtin != "logo" {
		t.Fatalf("empty builtin: %v, %+v", err, s.Wheel.CenterImage)
	}
}

func TestWheelSettingsStored(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	st := NewStore(pool)
	user := uuid.Must(uuid.NewV7()).String()
	for _, q := range []string{`INSERT INTO users (id) VALUES ($1)`, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'wheel_settings')`} {
		if _, err := pool.Exec(ctx, q, user); err != nil {
			t.Fatal(err)
		}
	}
	s := Defaults()
	s.Wheel = dto.WheelSettings{
		Duration:    dto.WheelDuration{Mode: "random", FixedMs: 5000, MinMs: 3000, MaxMs: 10_000},
		Dividing:    4,
		CenterImage: dto.CenterImage{Kind: "url", Builtin: "crown", URL: "https://cdn.example.com/a.png"},
		Format:      "battle", Group: 4, Show: 20, RoundMs: 3000, HideOut: true, Verifiable: true,
	}
	if _, err := st.Put(ctx, user, s); err != nil {
		t.Fatal(err)
	}
	got, err := st.Get(ctx, user)
	if err != nil || got.Wheel != s.Wheel {
		t.Fatalf("read back wheel = %+v, %v; want %+v", got.Wheel, err, s.Wheel)
	}
	// A row stored before M2 has no wheel section: it reads the defaults.
	if _, err := pool.Exec(ctx, `UPDATE streamer_settings SET settings = settings - 'wheel' WHERE streamer_id = $1`, user); err != nil {
		t.Fatal(err)
	}
	if got, err = st.Get(ctx, user); err != nil || got.Wheel != Defaults().Wheel {
		t.Fatalf("pre-M2 row wheel = %+v, %v", got.Wheel, err)
	}
}

func TestWheelRulesFollowTheDurationMode(t *testing.T) {
	s := Defaults()
	s.Wheel.Duration = dto.WheelDuration{Mode: "fixed", FixedMs: 5000, MinMs: 3000, MaxMs: 10_000}
	s.Wheel.Dividing = 4
	if r := WheelRules(s); r.MinMs != 5000 || r.MaxMs != 5000 || r.Dividing != 4 {
		t.Fatalf("fixed rules = %+v", r)
	}
	s.Wheel.Duration.Mode = "random"
	if r := WheelRules(s); r.MinMs != 3000 || r.MaxMs != 10_000 || r.Dividing != 4 {
		t.Fatalf("random rules = %+v", r)
	}
}

// A PUT without the wheel section (a client from before M2) keeps the stored wheel settings.
func TestPutWithoutWheelKeepsTheStoredWheel(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	st := NewStore(pool)
	user := uuid.Must(uuid.NewV7()).String()
	for _, q := range []string{`INSERT INTO users (id) VALUES ($1)`, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'keep_wheel')`} {
		if _, err := pool.Exec(ctx, q, user); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{Logger: slog.New(slog.DiscardHandler), Store: st}
	put := func(body string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(auth.WithUser(ctx, auth.User{ID: user}), "PUT", "/api/v1/settings", strings.NewReader(body))
		rec := httptest.NewRecorder()
		h.Put(rec, req)
		return rec
	}
	s := Defaults()
	s.Wheel.Dividing = 5
	s.Wheel.CenterImage = dto.CenterImage{Kind: "builtin", Builtin: "crown"}
	raw, _ := json.Marshal(s)
	if rec := put(string(raw)); rec.Code != 200 {
		t.Fatalf("full put: %d %s", rec.Code, rec.Body)
	}
	// The same settings at version 1, without the wheel key.
	s.Version, s.Timer.InitialMs = 1, 90_000
	var m map[string]any
	raw, _ = json.Marshal(s)
	_ = json.Unmarshal(raw, &m)
	delete(m, "wheel")
	raw, _ = json.Marshal(m)
	if rec := put(string(raw)); rec.Code != 200 {
		t.Fatalf("put without wheel: %d %s", rec.Code, rec.Body)
	}
	got, err := st.Get(ctx, user)
	if err != nil || got.Version != 2 || got.Timer.InitialMs != 90_000 || got.Wheel.Dividing != 5 || got.Wheel.CenterImage.Builtin != "crown" {
		t.Fatalf("after a put without wheel = %+v, %v", got, err)
	}
	// A stale version still conflicts.
	if rec := put(string(raw)); rec.Code != 409 {
		t.Fatalf("stale put without wheel: %d %s", rec.Code, rec.Body)
	}
}

// QA M2 BUG-04: the scheme is case-insensitive but stored lowercase, so clients can match "https://".
func TestCenterImageURLSchemeIsStoredLowercase(t *testing.T) {
	s := Defaults()
	s.Wheel.CenterImage.Kind = dto.CenterImageURL
	s.Wheel.CenterImage.URL = "HTTPS://Example.com/Img.PNG"
	if err := Validate(&s); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got, want := s.Wheel.CenterImage.URL, "https://Example.com/Img.PNG"; got != want {
		t.Fatalf("URL = %q, want %q", got, want)
	}
}

// M3: the bids section (m3-design §7.2): defaults, validation, storage and a PUT without it.
func TestBidsSettings(t *testing.T) {
	d := Defaults()
	if d.Bids.AutoAdd != dto.AutoAddWhenMatches || d.Bids.NameFrom != dto.NameFromMessage {
		t.Fatalf("bids defaults = %+v", d.Bids)
	}
	for _, c := range []struct {
		bids dto.BidsSettings
		want string
	}{
		{dto.BidsSettings{AutoAdd: "always", NameFrom: "username"}, ""},
		{dto.BidsSettings{AutoAdd: "never", NameFrom: "message"}, ""},
		{dto.BidsSettings{AutoAdd: "", NameFrom: "message"}, "bids.autoAdd"},
		{dto.BidsSettings{AutoAdd: "Always", NameFrom: "message"}, "bids.autoAdd"},
		{dto.BidsSettings{AutoAdd: "never", NameFrom: "nick"}, "bids.nameFrom"},
	} {
		s := Defaults()
		s.Bids = c.bids
		err := Validate(&s)
		if (c.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%+v: err = %v, want %q", c.bids, err, c.want)
		}
	}
}

func TestIntakeRules(t *testing.T) {
	s := Defaults()
	if r := IntakeRules(s); r.AutoAdd != auction.AutoAddWhenMatches || r.NameFrom != auction.NameFromMessage {
		t.Fatalf("default intake = %+v", r)
	}
	s.Bids = dto.BidsSettings{AutoAdd: "always", NameFrom: "username"}
	if r := IntakeRules(s); r.AutoAdd != auction.AutoAddAlways || r.NameFrom != auction.NameFromUsername {
		t.Fatalf("intake = %+v", r)
	}
	s.Bids = dto.BidsSettings{AutoAdd: "never", NameFrom: "message"}
	if r := IntakeRules(s); r.AutoAdd != auction.AutoAddNever {
		t.Fatalf("intake = %+v", r)
	}
	s.Bids = dto.BidsSettings{}
	if r := IntakeRules(s); r != IntakeRules(Defaults()) {
		t.Fatalf("empty section = %+v", r)
	}
}

func TestBidsSettingsStoredAndKeptWhenMissing(t *testing.T) {
	pool := dbtest.New(t)
	ctx := context.Background()
	st := NewStore(pool)
	user := uuid.Must(uuid.NewV7()).String()
	for _, q := range []string{`INSERT INTO users (id) VALUES ($1)`, `INSERT INTO streamers (user_id, handle) VALUES ($1, 'keep_bids')`} {
		if _, err := pool.Exec(ctx, q, user); err != nil {
			t.Fatal(err)
		}
	}
	h := &Handler{Logger: slog.New(slog.DiscardHandler), Store: st}
	put := func(v any, drop ...string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(v)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		for _, k := range drop {
			delete(m, k)
		}
		raw, _ = json.Marshal(m)
		req := httptest.NewRequestWithContext(auth.WithUser(ctx, auth.User{ID: user}), "PUT", "/api/v1/settings", strings.NewReader(string(raw)))
		rec := httptest.NewRecorder()
		h.Put(rec, req)
		return rec
	}
	s := Defaults()
	s.Bids = dto.BidsSettings{AutoAdd: dto.AutoAddAlways, NameFrom: dto.NameFromUsername}
	s.Wheel.Dividing = 3
	if rec := put(s); rec.Code != 200 {
		t.Fatalf("full put: %d %s", rec.Code, rec.Body)
	}
	// A client from before M3 sends no bids section: the stored one stays.
	s.Version, s.Timer.InitialMs = 1, 90_000
	if rec := put(s, "bids"); rec.Code != 200 {
		t.Fatalf("put without bids: %d %s", rec.Code, rec.Body)
	}
	got, err := st.Get(ctx, user)
	if err != nil || got.Version != 2 || got.Timer.InitialMs != 90_000 || got.Bids != s.Bids || got.Wheel.Dividing != 3 {
		t.Fatalf("after a put without bids = %+v, %v", got, err)
	}
	// Neither section: both stay.
	s.Version = 2
	if rec := put(s, "bids", "wheel"); rec.Code != 200 {
		t.Fatalf("put without bids and wheel: %d %s", rec.Code, rec.Body)
	}
	if got, err = st.Get(ctx, user); err != nil || got.Bids != s.Bids || got.Wheel.Dividing != 3 {
		t.Fatalf("after a put without both = %+v, %v", got, err)
	}
	// An invalid bids section is refused.
	s.Version, s.Bids.AutoAdd = 3, "sometimes"
	if rec := put(s); rec.Code != 400 || !strings.Contains(rec.Body.String(), "bids.autoAdd") {
		t.Fatalf("invalid bids: %d %s", rec.Code, rec.Body)
	}
	// A row stored before M3 has no bids section: it reads the defaults.
	if _, err := pool.Exec(ctx, `UPDATE streamer_settings SET settings = settings - 'bids' WHERE streamer_id = $1`, user); err != nil {
		t.Fatal(err)
	}
	if got, err = st.Get(ctx, user); err != nil || got.Bids != Defaults().Bids {
		t.Fatalf("pre-M3 row bids = %+v, %v", got.Bids, err)
	}
}
