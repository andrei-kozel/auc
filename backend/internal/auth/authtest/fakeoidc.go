// Package authtest provides a fake OpenID Connect provider that behaves like Twitch's for
// the parts auc uses: discovery, JWKS, an authorize endpoint that consents immediately, and
// a token endpoint that checks client_secret_post and PKCE and returns an RS256 ID token.
//
// The ID token always carries an email claim, so tests can prove it is dropped (ADR-0011).
package authtest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

// LeakedEmail is the email the fake provider puts in every ID token.
const LeakedEmail = "must-not-be-stored@example.com"

// Provider is a fake OIDC provider.
type Provider struct {
	Server       *httptest.Server // set by New; nil for a provider served by NewProvider
	ClientID     string
	ClientSecret string

	issuer string
	key    *rsa.PrivateKey

	mu          sync.Mutex
	subject     string
	username    string
	codes       map[string]grant
	lastAuthURL url.Values
	tokenCalls  int
}

type grant struct {
	nonce, challenge, method, redirect string
}

// New starts a provider on a test server; it stops when the test ends.
func New(t testing.TB) *Provider {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	p, err := NewProvider("http://" + srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	srv.Config.Handler = p.Handler()
	srv.Start()
	p.Server = srv
	t.Cleanup(srv.Close)
	return p
}

// NewProvider returns a provider that will be reachable at issuer; serve Handler there.
// Used by tests and by the development command cmd/devoidc.
func NewProvider(issuer string) (*Provider, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	return &Provider{ClientID: "test-client", ClientSecret: "test-secret", issuer: issuer, key: key,
		codes: map[string]grant{}, subject: "12345", username: "Cool_Streamer"}, nil
}

// Handler serves discovery, JWKS, authorize and token.
func (p *Provider) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("GET /keys", p.jwks)
	mux.HandleFunc("GET /authorize", p.authorize)
	mux.HandleFunc("POST /token", p.token)
	return mux
}

// Issuer is the issuer URL to configure (TWITCH_ISSUER).
func (p *Provider) Issuer() string { return p.issuer }

// SetUser sets the identity the next login returns.
func (p *Provider) SetUser(subject, preferredUsername string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.subject, p.username = subject, preferredUsername
}

// LastAuthorizeQuery returns the query of the latest authorize request.
func (p *Provider) LastAuthorizeQuery() url.Values {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.lastAuthURL
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]any{
		"issuer":                                p.Issuer(),
		"authorization_endpoint":                p.Issuer() + "/authorize",
		"token_endpoint":                        p.Issuer() + "/token",
		"jwks_uri":                              p.Issuer() + "/keys",
		"response_types_supported":              []string{"code"},
		"subject_types_supported":               []string{"public"},
		"id_token_signing_alg_values_supported": []string{"RS256"},
		"token_endpoint_auth_methods_supported": []string{"client_secret_post"},
		"scopes_supported":                      []string{"openid"},
		"claims_supported":                      []string{"sub", "preferred_username", "email", "nonce"},
	})
}

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &p.key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
}

// authorize consents immediately and redirects back with a code.
func (p *Provider) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("client_id") != p.ClientID || q.Get("response_type") != "code" {
		http.Error(w, "bad client or response_type", http.StatusBadRequest)
		return
	}
	code := randHex()
	p.mu.Lock()
	p.lastAuthURL = q
	p.codes[code] = grant{nonce: q.Get("nonce"), challenge: q.Get("code_challenge"), method: q.Get("code_challenge_method"), redirect: q.Get("redirect_uri")}
	p.mu.Unlock()

	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil {
		http.Error(w, "bad redirect_uri", http.StatusBadRequest)
		return
	}
	bq := back.Query()
	bq.Set("code", code)
	bq.Set("state", q.Get("state"))
	back.RawQuery = bq.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound)
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f := r.PostForm
	// client_secret_post: credentials in the body, as Twitch requires.
	if f.Get("client_id") != p.ClientID || f.Get("client_secret") != p.ClientSecret {
		tokenError(w, "invalid_client")
		return
	}
	p.mu.Lock()
	p.tokenCalls++
	g, ok := p.codes[f.Get("code")]
	delete(p.codes, f.Get("code")) // single use
	subject, username := p.subject, p.username
	p.mu.Unlock()
	if !ok || f.Get("redirect_uri") != g.redirect {
		tokenError(w, "invalid_grant")
		return
	}
	if g.challenge != "" {
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if g.method != "S256" || base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge {
			tokenError(w, "invalid_grant")
			return
		}
	}

	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: p.key}, (&jose.SignerOptions{}).WithHeader("kid", "k1").WithType("JWT"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	now := time.Now()
	idToken, err := jwt.Signed(signer).Claims(jwt.Claims{
		Issuer: p.Issuer(), Subject: subject, Audience: jwt.Audience{p.ClientID},
		IssuedAt: jwt.NewNumericDate(now), Expiry: jwt.NewNumericDate(now.Add(15 * time.Minute)),
	}).Claims(map[string]any{
		"nonce": g.nonce, "preferred_username": username,
		"email": LeakedEmail, "email_verified": true,
	}).Serialize()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{
		"access_token": "access-" + randHex(), "token_type": "bearer", "expires_in": 3600,
		"id_token": idToken, "scope": []string{"openid"},
	})
}

func tokenError(w http.ResponseWriter, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": code})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func randHex() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
