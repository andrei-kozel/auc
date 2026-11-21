package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// ProviderTwitch is the provider name stored in user_logins.
const ProviderTwitch = "twitch"

// IdentityProvider runs the OAuth 2.0 / OpenID Connect authorization code flow against one
// login provider. Kick and VK ID arrive later as further implementations (ADR-0011).
type IdentityProvider interface {
	Name() string
	// AuthCodeURL is where the browser goes to log in.
	AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error)
	// Exchange trades the code for a verified identity.
	Exchange(ctx context.Context, code, nonce, verifier string) (Identity, error)
}

// OIDCConfig configures an OpenID Connect provider.
type OIDCConfig struct {
	Name         string
	Issuer       string
	ClientID     string
	ClientSecret string
	RedirectURL  string
	UsePKCE      bool
	// ExtraAuthParams are added to the authorization URL (Twitch needs "claims" to include
	// preferred_username in the ID token).
	ExtraAuthParams map[string]string
}

// TwitchConfig returns the configuration for Twitch's OIDC login. Only the openid scope:
// no email, no channel permissions (those are asked for separately when the streamer
// connects channel points, M3).
func TwitchConfig(issuer, clientID, clientSecret, redirectURL string, usePKCE bool) OIDCConfig {
	return OIDCConfig{
		Name: ProviderTwitch, Issuer: issuer, ClientID: clientID, ClientSecret: clientSecret,
		RedirectURL: redirectURL, UsePKCE: usePKCE,
		ExtraAuthParams: map[string]string{"claims": `{"id_token":{"preferred_username":null}}`},
	}
}

// OIDCProvider implements IdentityProvider with go-oidc. Discovery is lazy and retried, so
// the server starts even when the provider is briefly unreachable.
type OIDCProvider struct {
	cfg OIDCConfig

	mu       sync.Mutex
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	lastErr  error
	lastErrT time.Time
	running  chan struct{} // closed when the discovery in progress ends; nil when none runs
}

// NewOIDCProvider returns a provider; nothing is fetched until the first login.
func NewOIDCProvider(cfg OIDCConfig) *OIDCProvider {
	return &OIDCProvider{cfg: cfg}
}

// Name implements IdentityProvider.
func (p *OIDCProvider) Name() string { return p.cfg.Name }

// discover returns the provider metadata, fetching it once. Concurrent callers share one
// fetch, which runs without holding p.mu; each caller stops waiting when its own ctx ends.
func (p *OIDCProvider) discover(ctx context.Context) (*oidc.Provider, *oidc.IDTokenVerifier, error) {
	for {
		p.mu.Lock()
		if p.provider != nil {
			prov, v := p.provider, p.verifier
			p.mu.Unlock()
			return prov, v, nil
		}
		if p.lastErr != nil && time.Since(p.lastErrT) < 5*time.Second {
			err := p.lastErr
			p.mu.Unlock()
			return nil, nil, err
		}
		if p.running == nil {
			p.running = make(chan struct{})
			// Detached from the caller's cancellation so one impatient caller does not fail
			// the fetch for everyone waiting on it; bounded by its own timeout.
			go p.fetch(context.WithoutCancel(ctx), p.running)
		}
		done := p.running
		p.mu.Unlock()

		select {
		case <-done:
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
}

func (p *OIDCProvider) fetch(ctx context.Context, done chan struct{}) {
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	prov, err := oidc.NewProvider(dctx, p.cfg.Issuer)

	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.lastErr, p.lastErrT = fmt.Errorf("auth: discover %s: %w", p.cfg.Issuer, err), time.Now()
	} else {
		p.provider = prov
		p.verifier = prov.Verifier(&oidc.Config{ClientID: p.cfg.ClientID})
	}
	p.running = nil
	close(done)
}

func (p *OIDCProvider) oauth2Config(prov *oidc.Provider) *oauth2.Config {
	ep := prov.Endpoint()
	ep.AuthStyle = oauth2.AuthStyleInParams // Twitch: client_secret_post only
	return &oauth2.Config{
		ClientID: p.cfg.ClientID, ClientSecret: p.cfg.ClientSecret, RedirectURL: p.cfg.RedirectURL,
		Endpoint: ep, Scopes: []string{oidc.ScopeOpenID},
	}
}

// AuthCodeURL implements IdentityProvider.
func (p *OIDCProvider) AuthCodeURL(ctx context.Context, state, nonce, verifier string) (string, error) {
	prov, _, err := p.discover(ctx)
	if err != nil {
		return "", err
	}
	opts := []oauth2.AuthCodeOption{oidc.Nonce(nonce)}
	if p.cfg.UsePKCE {
		opts = append(opts, oauth2.S256ChallengeOption(verifier))
	}
	for k, v := range p.cfg.ExtraAuthParams {
		opts = append(opts, oauth2.SetAuthURLParam(k, v))
	}
	return p.oauth2Config(prov).AuthCodeURL(state, opts...), nil
}

// idClaims are the only claims we read. There is no email field on purpose: even if a
// provider sends one, it is never decoded (ADR-0011).
type idClaims struct {
	PreferredUsername string `json:"preferred_username"`
}

// Exchange implements IdentityProvider.
func (p *OIDCProvider) Exchange(ctx context.Context, code, nonce, verifier string) (Identity, error) {
	prov, idv, err := p.discover(ctx)
	if err != nil {
		return Identity{}, err
	}
	var opts []oauth2.AuthCodeOption
	if p.cfg.UsePKCE {
		opts = append(opts, oauth2.VerifierOption(verifier))
	}
	ectx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tok, err := p.oauth2Config(prov).Exchange(ectx, code, opts...)
	if err != nil {
		return Identity{}, fmt.Errorf("auth: exchange code: %w", err)
	}
	raw, ok := tok.Extra("id_token").(string)
	if !ok || raw == "" {
		return Identity{}, errors.New("auth: token response has no id_token")
	}
	idt, err := idv.Verify(ectx, raw)
	if err != nil {
		return Identity{}, fmt.Errorf("auth: verify id_token: %w", err)
	}
	// An empty expected nonce would accept a token without one (M0 M1, M1 review L1).
	if nonce == "" || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(nonce)) != 1 {
		return Identity{}, errors.New("auth: id_token nonce mismatch")
	}
	if idt.Subject == "" {
		// An empty sub would merge every such login into one account.
		return Identity{}, errors.New("auth: id_token has no subject")
	}
	var c idClaims
	if err := idt.Claims(&c); err != nil {
		return Identity{}, fmt.Errorf("auth: decode claims: %w", err)
	}
	name := c.PreferredUsername
	if name == "" {
		name = idt.Subject
	}
	name = truncateRunes(name, maxDisplayNameRunes)
	// The access token is not stored: login needs only the identity.
	return Identity{Provider: p.cfg.Name, Subject: idt.Subject, DisplayName: name}, nil
}

// maxDisplayNameRunes caps the provider display name we store (Twitch's are at most 25).
const maxDisplayNameRunes = 64

func truncateRunes(s string, n int) string {
	i := 0
	for pos := range s {
		if i == n {
			return s[:pos]
		}
		i++
	}
	return s
}
