package auth

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"

	"auc/backend/internal/httpapi/dto"
	"auc/backend/internal/platform/httpx"
)

// accessCertsTimeout bounds a full Cloudflare Access JWKS fetch (connect + headers + body),
// so a stalled response body fails and releases go-oidc's shared refresh for a later retry.
var accessCertsTimeout = 10 * time.Second

// CFAccessHeader carries Cloudflare Access's application token on every request that passed
// Access (https://developers.cloudflare.com/cloudflare-one/identity/authorization-cookie/validating-json/).
const CFAccessHeader = "Cf-Access-Jwt-Assertion"

// AccessVerifier checks the Cloudflare Access JWT in front of the admin host
// (m5-design §7.2): RS256 with the team's keys, issuer https://{team}, aud = the
// application's audience tag, not expired.
type AccessVerifier struct {
	verifier *oidc.IDTokenVerifier
	logger   *slog.Logger
}

// NewAccessVerifier returns a verifier for teamDomain (e.g. myteam.cloudflareaccess.com) and
// aud. keys nil fetches the team's keys from https://{team}/cdn-cgi/access/certs, caching
// them and refetching when a token names an unknown key (Cloudflare rotates them); ctx bounds
// those fetches.
func NewAccessVerifier(ctx context.Context, teamDomain, aud string, keys oidc.KeySet, logger *slog.Logger) *AccessVerifier {
	issuer := "https://" + teamDomain
	if keys == nil {
		keyCtx := oidc.ClientContext(ctx, &http.Client{Timeout: accessCertsTimeout})
		keys = oidc.NewRemoteKeySet(keyCtx, issuer+"/cdn-cgi/access/certs")
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &AccessVerifier{
		verifier: oidc.NewVerifier(issuer, keys, &oidc.Config{ClientID: aud, SupportedSigningAlgs: []string{oidc.RS256}}),
		logger:   logger,
	}
}

// Verify checks one token.
func (a *AccessVerifier) Verify(ctx context.Context, token string) error {
	_, err := a.verifier.Verify(ctx, token)
	return err
}

// Middleware refuses requests without a valid token with 403. The token is Cloudflare's, so
// a request that reached the origin around Access (direct to the origin's address) fails.
func (a *AccessVerifier) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get(CFAccessHeader)
		if token == "" || len(token) > 8<<10 {
			httpx.WriteError(w, http.StatusForbidden, dto.CodeForbidden, "access denied")
			return
		}
		if err := a.Verify(r.Context(), token); err != nil {
			a.logger.WarnContext(r.Context(), "admin: Cloudflare Access token refused", "err", err, "request_id", httpx.RequestID(r.Context()))
			httpx.WriteError(w, http.StatusForbidden, dto.CodeForbidden, "access denied")
			return
		}
		next.ServeHTTP(w, r)
	})
}
