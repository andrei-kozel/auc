package privacy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TurnstileVerifyURL is Cloudflare's siteverify endpoint (m5-design §6.1).
const TurnstileVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

// Turnstile errors: a token that did not verify (400 turnstile_failed) and Cloudflare not
// answering (503; never accept unverified).
var (
	ErrTurnstileFailed      = errors.New("privacy: turnstile token did not verify")
	ErrTurnstileUnavailable = errors.New("privacy: turnstile unavailable")
)

// maxTurnstileToken is Cloudflare's documented maximum token length.
const maxTurnstileToken = 2048

// Turnstile verifies widget tokens with the secret key. The client's IP is not sent
// (siteverify's remoteip is optional): nothing about the sender leaves the server.
type Turnstile struct {
	secret string
	url    string
	client *http.Client
}

// NewTurnstile returns a verifier. verifyURL "" is TurnstileVerifyURL (tests point it at a
// fake); client nil uses a client with a 5 s timeout.
func NewTurnstile(secret, verifyURL string, client *http.Client) *Turnstile {
	if verifyURL == "" {
		verifyURL = TurnstileVerifyURL
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &Turnstile{secret: secret, url: verifyURL, client: client}
}

// Enabled reports whether a secret is configured.
func (t *Turnstile) Enabled() bool { return t != nil && t.secret != "" }

// Verify checks one token. An empty or oversized token fails without a call.
func (t *Turnstile) Verify(ctx context.Context, token string) error {
	if !t.Enabled() {
		return ErrTurnstileUnavailable
	}
	if token == "" || len(token) > maxTurnstileToken {
		return ErrTurnstileFailed
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	form := url.Values{"secret": {t.secret}, "response": {token}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTurnstileUnavailable, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrTurnstileUnavailable, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: siteverify answered %d", ErrTurnstileUnavailable, resp.StatusCode)
	}
	var body struct {
		Success    bool     `json:"success"`
		ErrorCodes []string `json:"error-codes"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&body); err != nil {
		return fmt.Errorf("%w: decode: %v", ErrTurnstileUnavailable, err)
	}
	if body.Success {
		return nil
	}
	for _, c := range body.ErrorCodes {
		// Our own configuration or Cloudflare's trouble, not the visitor's token.
		if c == "missing-input-secret" || c == "invalid-input-secret" || c == "internal-error" {
			return fmt.Errorf("%w: %s", ErrTurnstileUnavailable, c)
		}
	}
	return ErrTurnstileFailed
}
