package twitch_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sync"
	"testing"

	"auc/backend/internal/twitch"
	"auc/backend/internal/twitch/twitchtest"
)

func fakeMods(n int) []twitchtest.User {
	out := make([]twitchtest.User, n)
	for i := range out {
		out[i] = twitchtest.User{ID: fmt.Sprintf("m%04d", i), Login: fmt.Sprintf("mod_%04d", i), DisplayName: fmt.Sprintf("Mod_%04d", i)}
	}
	return out
}

// modUser returns a user client with a fixed token (granted scopes, issued to the default
// user) that asks Twitch for broadcaster.
func modUser(t *testing.T, f *twitchtest.Fake, broadcaster string, scopes ...string) *twitch.User {
	t.Helper()
	c := newClient(t, f, nil)
	tok, err := c.ExchangeCode(context.Background(), authorize(t, f, scopes...), redirectURI, "")
	if err != nil {
		t.Fatal(err)
	}
	return c.WithToken(tok.AccessToken, broadcaster)
}

func TestGetModerators(t *testing.T) {
	ctx := context.Background()
	const path = "/helix/moderation/moderators"
	const me = twitchtest.DefaultUserID

	t.Run("empty", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		mods, trunc, err := modUser(t, f, me, twitch.ScopeModerationRead).GetModerators(ctx, 1000)
		if err != nil || len(mods) != 0 || trunc {
			t.Fatalf("= %v, %v, %v", mods, trunc, err)
		}
	})

	t.Run("pages", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		want := fakeMods(250)
		f.SetModerators(me, want)
		mods, trunc, err := modUser(t, f, me, twitch.ScopeModerationRead).GetModerators(ctx, 1000)
		if err != nil || trunc || len(mods) != 250 {
			t.Fatalf("len = %d, trunc = %v, err = %v", len(mods), trunc, err)
		}
		for i, m := range mods {
			if m.UserID != want[i].ID || m.Login != want[i].Login || m.Name != want[i].DisplayName {
				t.Fatalf("mods[%d] = %+v, want %+v", i, m, want[i])
			}
		}
		n := 0
		for _, c := range f.Calls() {
			if c.Path != path {
				continue
			}
			n++
			q, _ := url.ParseQuery(c.Query)
			if q.Get("first") != "100" || q.Get("broadcaster_id") != me {
				t.Fatalf("query = %q", c.Query)
			}
		}
		if n != 3 {
			t.Fatalf("calls = %d, want 3", n)
		}
	})

	t.Run("sends Client-Id and the bearer token", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		var mu sync.Mutex
		var hdr http.Header
		proxy := newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == path {
				mu.Lock()
				hdr = r.Header.Clone()
				mu.Unlock()
			}
			f.Handler().ServeHTTP(w, r)
		}))
		c := twitch.New(twitch.Config{ClientID: f.ClientID, ClientSecret: f.ClientSecret, Issuer: f.Issuer(), APIURL: proxy + "/helix"})
		tok, err := c.ExchangeCode(ctx, authorize(t, f, twitch.ScopeModerationRead), redirectURI, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := c.WithToken(tok.AccessToken, me).GetModerators(ctx, 1000); err != nil {
			t.Fatal(err)
		}
		mu.Lock()
		defer mu.Unlock()
		if hdr.Get("Client-Id") != f.ClientID || hdr.Get("Authorization") != "Bearer "+tok.AccessToken {
			t.Fatalf("headers = %v", hdr)
		}
	})

	t.Run("max below 1", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		f.SetModerators(me, fakeMods(3))
		mods, trunc, err := modUser(t, f, me, twitch.ScopeModerationRead).GetModerators(ctx, -1)
		if err != nil || trunc || len(mods) != 0 || f.CountCalls(http.MethodGet, path) != 0 {
			t.Fatalf("= %v, %v, %v", mods, trunc, err)
		}
	})

	t.Run("truncated", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		f.SetModerators(me, fakeMods(1001))
		mods, trunc, err := modUser(t, f, me, twitch.ScopeModerationRead).GetModerators(ctx, 1000)
		if err != nil || !trunc || len(mods) != 1000 {
			t.Fatalf("len = %d, trunc = %v, err = %v", len(mods), trunc, err)
		}
	})

	t.Run("exactly max is not truncated", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		f.SetModerators(me, fakeMods(1000))
		mods, trunc, err := modUser(t, f, me, twitch.ScopeModerationRead).GetModerators(ctx, 1000)
		if err != nil || trunc || len(mods) != 1000 {
			t.Fatalf("len = %d, trunc = %v, err = %v", len(mods), trunc, err)
		}
	})

	// Twitch may answer fewer than `first` per page: when the page budget runs out with a
	// cursor left, the list is partial and must say so (no "gone" from a partial list).
	t.Run("short pages end truncated", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		f.SetModerators(me, fakeMods(250))
		proxy := newServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == path {
				q := r.URL.Query()
				q.Set("first", "10")
				r.URL.RawQuery = q.Encode()
			}
			f.Handler().ServeHTTP(w, r)
		}))
		c := twitch.New(twitch.Config{ClientID: f.ClientID, ClientSecret: f.ClientSecret, Issuer: f.Issuer(), APIURL: proxy + "/helix"})
		tok, err := c.ExchangeCode(ctx, authorize(t, f, twitch.ScopeModerationRead), redirectURI, "")
		if err != nil {
			t.Fatal(err)
		}
		mods, trunc, err := c.WithToken(tok.AccessToken, me).GetModerators(ctx, 200)
		// 200/100 + 2 = 4 pages of 10.
		if err != nil || !trunc || len(mods) != 40 {
			t.Fatalf("len = %d, trunc = %v, err = %v", len(mods), trunc, err)
		}
	})

	t.Run("manage moderators scope is enough", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		f.SetModerators(me, fakeMods(2))
		mods, _, err := modUser(t, f, me, "channel:manage:moderators").GetModerators(ctx, 1000)
		if err != nil || len(mods) != 2 {
			t.Fatalf("= %v, %v", mods, err)
		}
	})

	t.Run("missing scope", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		_, _, err := modUser(t, f, me, twitch.ScopeReadRedemptions).GetModerators(ctx, 1000)
		if !errors.Is(err, twitch.ErrNeedsReauth) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("other broadcaster", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		_, _, err := modUser(t, f, twitchtest.OtherUserID, twitch.ScopeModerationRead).GetModerators(ctx, 1000)
		if !errors.Is(err, twitch.ErrNeedsReauth) {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("server error", func(t *testing.T) {
		f := twitchtest.New(t, twitchtest.Options{})
		f.FailNext(http.MethodGet, path, http.StatusInternalServerError, 1)
		_, _, err := modUser(t, f, me, twitch.ScopeModerationRead).GetModerators(ctx, 1000)
		if !errors.Is(err, twitch.ErrUnavailable) {
			t.Fatalf("err = %v", err)
		}
	})
}
