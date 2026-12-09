package auth

import (
	"context"
	gocrypto "crypto"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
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
