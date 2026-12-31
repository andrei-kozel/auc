package auth

import (
	"context"
	gocrypto "crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// m5-design §7.2, §12.2: the Cloudflare Access JWT is checked when configured (valid,
// expired, wrong aud, wrong issuer, wrong key, missing).
func TestAccessVerifier(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	const team, aud = "myteam.cloudflareaccess.com", "aud-tag-123"
	v := NewAccessVerifier(context.Background(), team, aud,
		&oidc.StaticKeySet{PublicKeys: []gocrypto.PublicKey{&key.PublicKey}}, nil)

	sign := func(k *rsa.PrivateKey, iss string, audience string, exp time.Time) string {
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: k}, (&jose.SignerOptions{}).WithType("JWT"))
		if err != nil {
			t.Fatal(err)
		}
		tok, err := jwt.Signed(signer).Claims(jwt.Claims{Issuer: iss, Audience: jwt.Audience{audience},
			Subject: "admin@example.com", IssuedAt: jwt.NewNumericDate(time.Now().Add(-time.Minute)),
			Expiry: jwt.NewNumericDate(exp)}).Serialize()
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	iss := "https://" + team
	soon := time.Now().Add(time.Hour)
	handler := v.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	for name, tt := range map[string]struct {
		token string
		want  int
	}{
		"valid":        {sign(key, iss, aud, soon), 204},
		"expired":      {sign(key, iss, aud, time.Now().Add(-time.Minute)), 403},
		"wrong aud":    {sign(key, iss, "other-app", soon), 403},
		"wrong issuer": {sign(key, "https://evil.cloudflareaccess.com", aud, soon), 403},
		"wrong key":    {sign(other, iss, aud, soon), 403},
		"missing":      {"", 403},
		"garbage":      {"not.a.jwt", 403},
	} {
		r := httptest.NewRequest("GET", "/admin/api/me", nil)
		if tt.token != "" {
			r.Header.Set(CFAccessHeader, tt.token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tt.want {
			t.Errorf("%s: %d, want %d", name, w.Code, tt.want)
		}
	}
}

// A stalled Access JWKS response body must time out and release the shared refresh so a
// later request can fetch rotated keys.
func TestAccessVerifierRemoteKeySetTimeout(t *testing.T) {
	orig := accessCertsTimeout
	accessCertsTimeout = 120 * time.Millisecond
	t.Cleanup(func() { accessCertsTimeout = orig })

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwksBody, err := json.Marshal(jose.JSONWebKeySet{
		Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: string(jose.RS256), Use: "sig"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	unblock := make(chan struct{})
	t.Cleanup(func() { close(unblock) })
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cdn-cgi/access/certs" {
			http.NotFound(w, r)
			return
		}
		if calls.Add(1) == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("{"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			select {
			case <-unblock:
			case <-r.Context().Done():
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBody)
	}))
	t.Cleanup(srv.Close)

	// Wire NewAccessVerifier's remote key set with the test server's TLS transport + timeout.
	team := strings.TrimPrefix(srv.URL, "https://")
	client := srv.Client()
	client.Timeout = accessCertsTimeout
	keyCtx := oidc.ClientContext(context.Background(), client)
	v := NewAccessVerifier(context.Background(), team, "aud-1",
		oidc.NewRemoteKeySet(keyCtx, srv.URL+"/cdn-cgi/access/certs"), nil)

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k1"}},
		(&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		t.Fatal(err)
	}
	tok, err := jwt.Signed(signer).Claims(jwt.Claims{
		Issuer:   srv.URL,
		Audience: jwt.Audience{"aud-1"},
		Subject:  "admin@example.com",
		Expiry:   jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}).Serialize()
	if err != nil {
		t.Fatal(err)
	}

	if err := v.Verify(context.Background(), tok); err == nil {
		t.Fatal("first verify with stalled body should time out")
	}
	// go-oidc reports the failed fetch a moment before it lets go of it, so a verify right
	// after can still get that error. The next one must fetch again.
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := v.Verify(context.Background(), tok)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a later verify should fetch the keys again and succeed: %v", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
