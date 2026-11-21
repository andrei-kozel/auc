package auth

import (
	"context"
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
	lastErr  time.Time
}

// NewOIDCProvider returns a provider; nothing is fetched until the first login.
func NewOIDCProvider(cfg OIDCConfig) *OIDCProvider {
	return &OIDCProvider{cfg: cfg}
}

// Name implements IdentityProvider.
func (p *OIDCProvider) Name() string { return p.cfg.Name }

func (p *OIDCProvider) discover(ctx context.Context) (*oidc.Provider, *oidc.IDTokenVerifier, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider != nil {
		return p.provider, p.verifier, nil
	}
	if time.Since(p.lastErr) < 5*time.Second {
		return nil, nil, errors.New("auth: provider discovery failed recently")
	}
	dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	prov, err := oidc.NewProvider(dctx, p.cfg.Issuer)
	if err != nil {
		p.lastErr = time.Now()
		return nil, nil, fmt.Errorf("auth: discover %s: %w", p.cfg.Issuer, err)
	}
	p.provider = prov
	p.verifier = prov.Verifier(&oidc.Config{ClientID: p.cfg.ClientID})
	return p.provider, p.verifier, nil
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
	if idt.Nonce != nonce {
		return Identity{}, errors.New("auth: id_token nonce mismatch")
	}
	var c idClaims
	if err := idt.Claims(&c); err != nil {
		return Identity{}, fmt.Errorf("auth: decode claims: %w", err)
	}
	name := c.PreferredUsername
	if name == "" {
		name = idt.Subject
	}
	// The access token is not stored: login needs only the identity.
	return Identity{Provider: p.cfg.Name, Subject: idt.Subject, DisplayName: name}, nil
}
