// Package config loads runtime configuration from environment variables.
//
// Every variable is documented in /.env.example. In ENV=prod, Load refuses to
// start with development defaults or missing secrets (see Config.validateProd).
package config

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// Env is the deployment environment.
type Env string

const (
	EnvDev  Env = "dev"
	EnvProd Env = "prod"
)

// Role is a subsystem group that one process runs (ADR-0001).
type Role string

const (
	RoleAPI    Role = "api"
	RoleWorker Role = "worker"
	RoleIngest Role = "ingest"
)

// DefaultDatabaseURL is the local docker-compose database. Refused in prod.
const DefaultDatabaseURL = "postgres://auc:auc@localhost:5432/auc?sslmode=disable"

// Auction limits (docs/architecture/m1-design.md §2.1); the same values as
// auction.DefaultMaxBids and auction.DefaultMaxLots, kept here so config imports no domain code.
const (
	DefaultMaxBidsPerAuction = 10_000
	DefaultMaxLotsPerAuction = 2_000
)

// DefaultInviteTTL is how long a moderator invite link is valid (INVITE_TTL; SPEC: 24 hours).
const DefaultInviteTTL = 24 * time.Hour

// DefaultDBMaxConns is the pool size per process (DB_MAX_CONNS).
const DefaultDBMaxConns = 20

// MinDBMaxConns is the smallest DB_MAX_CONNS: a twitch.* job or a disconnect holds two pooled
// connections at once (its advisory lock's and a query's or the token lock's), and River and
// the HTTP handlers need one each beside it. A pool of 1 would stall them until they time out.
const MinDBMaxConns = 4

// DefaultTwitchIssuer is Twitch's OpenID Connect issuer.
const DefaultTwitchIssuer = "https://id.twitch.tv/oauth2"

// DefaultTwitchAPIURL is Twitch's Helix API.
const DefaultTwitchAPIURL = "https://api.twitch.tv/helix"

// DevEventSubSecret is the development EventSub secret (the fake Twitch uses it too).
// Refused in prod.
const DevEventSubSecret = "auc-dev-eventsub-secret"

// EventSubPath is where Twitch delivers EventSub webhooks (docs/architecture/m3-design.md §6.1).
const EventSubPath = "/webhooks/twitch"

// Config holds runtime settings. Zero values are never used directly; Load fills defaults.
type Config struct {
	Env        Env
	Roles      []Role
	InstanceID string
	Version    string // set by main from the build, not from the environment
	LogLevel   slog.Level

	// HTTP
	HTTPAddr        string
	MetricsAddr     string // internal only; empty disables the metrics listener
	InternalAddr    string // private-network listener for /internal (owner forwarding); empty disables
	InternalSecret  string
	PublicBaseURL   *url.URL // where the SPA and API are reachable, e.g. https://auc.example
	AllowedOrigins  []string // exact origins allowed for state-changing requests and WebSockets
	TrustedProxies  []netip.Prefix
	ClientIPHeader  string // read only when the peer is a trusted proxy
	ShutdownTimeout time.Duration
	DrainDelay      time.Duration // time /readyz reports 503 before connections are closed

	// Limits
	WSMaxConns      int
	WSMaxPerIP      int
	RatePublicPerIP float64 // requests per second per client IP on /api/public
	RateAPIPerIP    float64 // requests per second per client IP on /api/v1 and /ws upgrades
	MaxBodyBytes    int64
	// MaxBidsPerAuction and MaxLotsPerAuction are the auction entitlements in M1 (plans
	// arrive with M9). They can only be lowered from the defaults, e.g. for limit tests.
	MaxBidsPerAuction int
	MaxLotsPerAuction int
	// MaxModerators is the number of active moderators a streamer may have until plans
	// arrive with M9 (PD-11); 0 = unlimited.
	MaxModerators int
	// InviteTTL is how long a moderator invite link is valid: 24 h, shorter in dev only.
	InviteTTL time.Duration

	// Storage
	DatabaseURL    string
	DBMaxConns     int32
	MigrateOnStart bool
	RedisURL       string // optional (Stage 2+); empty = in-process hub and limiter

	// Secrets
	EncryptionKey string // "kid:base64key[,kid:base64key...]"; first is active (security.md)

	// Twitch login (ADR-0011)
	TwitchClientID     string
	TwitchClientSecret string
	TwitchIssuer       string
	// TwitchPKCE adds PKCE to the code flow (ADR-0011). Twitch does not document PKCE, but
	// a real login with it on succeeded on 2026-11-21; the switch stays in case that changes.
	TwitchPKCE bool

	// Twitch channel points (docs/architecture/m3-design.md §7.4). The OAuth endpoints of the
	// connect flow are derived from TwitchIssuer ({issuer}/authorize, /token, /validate,
	// /revoke).
	//
	// TwitchEventSubSecrets verify EventSub webhooks: each is tried; the first signs new
	// subscriptions. Rotation = prepend a new one, resubscribe, drop the old one.
	TwitchEventSubSecrets []string
	// TwitchEventSubCallbackURL is the webhook callback given to Twitch; in prod https on
	// port 443 with path /webhooks/twitch.
	TwitchEventSubCallbackURL string
	TwitchAPIURL              string

	// PlanDefault is every user's plan when no admin override applies, until billing (M9)
	// arrives: pro or free (docs/architecture/m5-design.md §5.4, PD5-5). Prod must set it.
	PlanDefault string

	// Admin area (m5-design §7.2). AdminBaseURL is the admin host's origin; nil switches the
	// admin area off. CFAccessTeamDomain and CFAccessAUD, set together, make every /admin
	// request carry a valid Cloudflare Access JWT.
	AdminBaseURL       *url.URL
	CFAccessTeamDomain string
	CFAccessAUD        string

	// Cloudflare cache purge by tag (m5-design §4.3), set together; empty = the purge job only
	// deletes the queued tags (dev, staging without Cloudflare).
	CloudflareAPIToken string
	CloudflareZoneID   string

	// Turnstile for the public report and privacy request forms (m5-design §6.1), set
	// together. Dev defaults to Cloudflare's always-pass test keys; prod has no default (both
	// empty = the forms answer 503) and refuses the test keys.
	TurnstileSiteKey string
	TurnstileSecret  string

	// ErasureLogPath is an append-only NDJSON file outside PostgreSQL where completed
	// erasure batches are recorded (participant IDs and timestamps only) for post-restore
	// replay via `api privacy replay <path>` (m5-design §8.2, ADR-0013 §5).
	ErasureLogPath string

	AI

	// Title catalogue (docs/architecture/m6-design.md §4). CatalogContactURL is an address
	// where Wikimedia can reach the operator; it goes into the User-Agent of requests to
	// Wikidata. Empty = no import from Wikidata. SteamAPIKey empty = no import from Steam.
	CatalogContactURL string
	SteamAPIKey       string
}

// Plans (PLAN_DEFAULT).
const (
	PlanFree = "free"
	PlanPro  = "pro"
)

// Cloudflare's documented Turnstile test keys that always pass
// (https://developers.cloudflare.com/turnstile/troubleshooting/testing/), the dev defaults.
const (
	TurnstileTestSiteKey = "1x00000000000000000000AA"
	TurnstileTestSecret  = "1x0000000000000000000000000000000AA"
)

// AdminEnabled reports whether the admin area is configured.
func (c Config) AdminEnabled() bool { return c.AdminBaseURL != nil }

// AdminOrigin is the admin host's origin (scheme://host[:port]), or "" when the admin area
// is off. It is the only origin allowed for state-changing admin requests.
func (c Config) AdminOrigin() string {
	if c.AdminBaseURL == nil {
		return ""
	}
	return c.AdminBaseURL.Scheme + "://" + c.AdminBaseURL.Host
}

// CFAccessEnabled reports whether admin requests must carry a Cloudflare Access JWT.
func (c Config) CFAccessEnabled() bool { return c.CFAccessTeamDomain != "" }

// CloudflarePurgeEnabled reports whether the purge job calls Cloudflare.
func (c Config) CloudflarePurgeEnabled() bool { return c.CloudflareAPIToken != "" }

// TurnstileEnabled reports whether reports and privacy requests can be verified.
func (c Config) TurnstileEnabled() bool { return c.TurnstileSecret != "" }

// isTurnstileTestKey matches Cloudflare's test site keys and secrets ([123]x00…[A-F]{2}).
func isTurnstileTestKey(k string) bool {
	if len(k) < 4 || (k[0] != '1' && k[0] != '2' && k[0] != '3') || k[1] != 'x' {
		return false
	}
	return strings.Trim(k[2:len(k)-2], "0") == ""
}

// Has reports whether the process runs the given role.
func (c Config) Has(r Role) bool { return slices.Contains(c.Roles, r) }

// IsProd reports whether the process runs in production.
func (c Config) IsProd() bool { return c.Env == EnvProd }

// SecureCookies reports whether cookies must carry the Secure attribute (and may use the
// __Host- prefix). True whenever the public URL is https, which is always the case in prod.
func (c Config) SecureCookies() bool { return c.PublicBaseURL.Scheme == "https" }

// Load reads configuration from the environment.
func Load() (Config, error) {
	return load(os.LookupEnv)
}

type lookupFunc func(string) (string, bool)

func load(lookup lookupFunc) (Config, error) {
	e := envReader{lookup: lookup, errs: new([]error)}
	cfg := Config{
		Env:                Env(e.str("ENV", string(EnvDev))),
		InstanceID:         e.str("INSTANCE_ID", hostname()),
		HTTPAddr:           e.str("HTTP_ADDR", ":8080"),
		MetricsAddr:        e.str("METRICS_ADDR", "127.0.0.1:9091"),
		InternalAddr:       e.str("INTERNAL_ADDR", ""),
		InternalSecret:     e.str("INTERNAL_SECRET", ""),
		ClientIPHeader:     e.str("CLIENT_IP_HEADER", "CF-Connecting-IP"),
		ShutdownTimeout:    e.duration("SHUTDOWN_TIMEOUT", 30*time.Second),
		WSMaxConns:         e.int("WS_MAX_CONNS", 10_000),
		WSMaxPerIP:         e.int("WS_MAX_PER_IP", 20),
		RatePublicPerIP:    e.float("RATE_PUBLIC_PER_IP", 10),
		RateAPIPerIP:       e.float("RATE_API_PER_IP", 30),
		MaxBodyBytes:       int64(e.int("MAX_BODY_BYTES", 64<<10)),
		MaxBidsPerAuction:  e.int("MAX_BIDS_PER_AUCTION", DefaultMaxBidsPerAuction),
		MaxLotsPerAuction:  e.int("MAX_LOTS_PER_AUCTION", DefaultMaxLotsPerAuction),
		MaxModerators:      e.int("MAX_MODERATORS", 0),
		InviteTTL:          e.duration("INVITE_TTL", DefaultInviteTTL),
		DatabaseURL:        e.str("DATABASE_URL", DefaultDatabaseURL),
		MigrateOnStart:     e.bool("MIGRATE_ON_START", true),
		RedisURL:           e.str("REDIS_URL", ""),
		EncryptionKey:      e.str("ENCRYPTION_KEY", ""),
		TwitchClientID:     e.str("TWITCH_CLIENT_ID", ""),
		TwitchClientSecret: e.str("TWITCH_CLIENT_SECRET", ""),
		TwitchIssuer:       e.str("TWITCH_ISSUER", DefaultTwitchIssuer),
		TwitchPKCE:         e.bool("TWITCH_PKCE", true),
		TwitchAPIURL:       strings.TrimSuffix(e.str("TWITCH_API_URL", DefaultTwitchAPIURL), "/"),
	}

	switch cfg.Env {
	case EnvDev, EnvProd:
	default:
		e.fail("ENV", fmt.Errorf("must be dev or prod, got %q", cfg.Env))
	}

	defaultDrain := time.Duration(0)
	if cfg.Env == EnvProd {
		defaultDrain = 3 * time.Second // the proxy health-checks every 2 s (ADR-0010)
	}
	cfg.DrainDelay = e.duration("DRAIN_DELAY", defaultDrain)

	if err := cfg.LogLevel.UnmarshalText([]byte(e.str("LOG_LEVEL", "info"))); err != nil {
		e.fail("LOG_LEVEL", err)
	}

	cfg.Roles = parseRoles(e, e.str("ROLES", "api,worker,ingest"))

	base, err := url.Parse(e.str("PUBLIC_BASE_URL", "http://localhost:5173"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" ||
		base.User != nil || base.RawQuery != "" || base.ForceQuery || base.Fragment != "" || base.Opaque != "" {
		e.fail("PUBLIC_BASE_URL", fmt.Errorf("must be an http(s) URL such as https://example.com, without credentials, query or fragment"))
		base = &url.URL{Scheme: "http", Host: "localhost:5173"}
	}
	base.Path = strings.TrimSuffix(base.Path, "/")
	cfg.PublicBaseURL = base

	cfg.AllowedOrigins = parseOrigins(e, e.str("ALLOWED_ORIGINS", base.Scheme+"://"+base.Host))
	if len(cfg.AllowedOrigins) == 0 {
		e.fail("ALLOWED_ORIGINS", errors.New("must list at least one origin"))
	}
	cfg.TrustedProxies = parsePrefixes(e, e.str("TRUSTED_PROXY_CIDRS", ""))

	cfg.TwitchEventSubSecrets = parseEventSubSecrets(e, e.str("TWITCH_EVENTSUB_SECRET", DevEventSubSecret))
	cfg.TwitchEventSubCallbackURL = e.str("TWITCH_EVENTSUB_CALLBACK_URL", base.String()+EventSubPath)
	if u, err := url.Parse(cfg.TwitchEventSubCallbackURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") ||
		u.Host == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		e.fail("TWITCH_EVENTSUB_CALLBACK_URL", errors.New("must be an http(s) URL without credentials, query or fragment"))
	}
	if u, err := url.Parse(cfg.TwitchAPIURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		e.fail("TWITCH_API_URL", errors.New("must be an http(s) URL without credentials, query or fragment"))
	}

	cfg.loadM5(&e)
	cfg.loadAI(&e)
	cfg.loadCatalog(&e)

	if cfg.WSMaxConns <= 0 {
		e.fail("WS_MAX_CONNS", errors.New("must be positive"))
	}
	if cfg.WSMaxPerIP <= 0 {
		e.fail("WS_MAX_PER_IP", errors.New("must be positive"))
	}
	if cfg.MaxBodyBytes <= 0 {
		e.fail("MAX_BODY_BYTES", errors.New("must be positive"))
	}
	if cfg.MaxBidsPerAuction <= 0 || cfg.MaxBidsPerAuction > DefaultMaxBidsPerAuction {
		e.fail("MAX_BIDS_PER_AUCTION", fmt.Errorf("must be between 1 and %d", DefaultMaxBidsPerAuction))
	}
	if cfg.MaxLotsPerAuction <= 0 || cfg.MaxLotsPerAuction > DefaultMaxLotsPerAuction {
		e.fail("MAX_LOTS_PER_AUCTION", fmt.Errorf("must be between 1 and %d", DefaultMaxLotsPerAuction))
	}
	if cfg.MaxModerators < 0 || cfg.MaxModerators > math.MaxInt32 {
		e.fail("MAX_MODERATORS", fmt.Errorf("must be between 0 (unlimited) and %d", math.MaxInt32))
	}
	if cfg.InviteTTL <= 0 || cfg.InviteTTL > DefaultInviteTTL {
		e.fail("INVITE_TTL", fmt.Errorf("must be positive and at most %s", DefaultInviteTTL))
	}
	// Checked before the int32 conversion, so a huge value cannot wrap to a valid one.
	// 20 since M3: the inbox and twitch job queues, the webhook and the engine share it
	// (each sized from it: inbox workers half, twitch a fifth, webhook in-flight half).
	// At least MinDBMaxConns: a Twitch job or disconnect holds two at once.
	if n := e.int("DB_MAX_CONNS", DefaultDBMaxConns); n < MinDBMaxConns || n > math.MaxInt32 {
		e.fail("DB_MAX_CONNS", fmt.Errorf("must be between %d and %d", MinDBMaxConns, math.MaxInt32))
	} else {
		cfg.DBMaxConns = int32(n)
	}
	if cfg.ShutdownTimeout <= 0 {
		e.fail("SHUTDOWN_TIMEOUT", errors.New("must be positive"))
	}
	// The readiness wait is the first drain step: it must leave time for the others.
	if cfg.DrainDelay < 0 || (cfg.ShutdownTimeout > 0 && cfg.DrainDelay >= cfg.ShutdownTimeout) {
		e.fail("DRAIN_DELAY", errors.New("must be at least 0 and shorter than SHUTDOWN_TIMEOUT"))
	}
	if cfg.InternalAddr != "" && len(cfg.InternalSecret) < 32 {
		e.fail("INTERNAL_SECRET", errors.New("must be at least 32 characters when INTERNAL_ADDR is set"))
	}

	if cfg.Env == EnvProd {
		cfg.validateProd(&e)
	}
	return cfg, e.err()
}

// loadM5 reads the plan, admin area, Cloudflare and Turnstile settings (m5-design §4.3, §5.4,
// §6.1, §7.2). PublicBaseURL must be set already.
func (c *Config) loadM5(e *envReader) {
	plan := e.str("PLAN_DEFAULT", "")
	switch plan {
	case PlanFree, PlanPro:
		c.PlanDefault = plan
	case "":
		c.PlanDefault = PlanPro
		if c.Env == EnvProd {
			e.fail("PLAN_DEFAULT", errors.New("must be set explicitly in prod (pro until billing arrives, m5-design PD5-5)"))
		}
	default:
		c.PlanDefault = PlanPro
		e.fail("PLAN_DEFAULT", fmt.Errorf("must be pro or free, got %q", plan))
	}

	if raw := e.str("ADMIN_BASE_URL", ""); raw != "" {
		u, err := url.Parse(strings.TrimSuffix(raw, "/"))
		switch {
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" ||
			u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "":
			e.fail("ADMIN_BASE_URL", errors.New("must be an origin such as https://admin.example.com, without path, credentials, query or fragment"))
		case strings.EqualFold(u.Hostname(), c.PublicBaseURL.Hostname()):
			// Host routing and the separate admin cookie both rely on a different host name.
			e.fail("ADMIN_BASE_URL", errors.New("must use a different host name than PUBLIC_BASE_URL"))
		default:
			u.Host = strings.ToLower(u.Host)
			c.AdminBaseURL = u
		}
	}

	c.CFAccessTeamDomain = strings.ToLower(e.str("CF_ACCESS_TEAM_DOMAIN", ""))
	c.CFAccessAUD = e.str("CF_ACCESS_AUD", "")
	if (c.CFAccessTeamDomain == "") != (c.CFAccessAUD == "") {
		e.fail("CF_ACCESS_TEAM_DOMAIN", errors.New("CF_ACCESS_TEAM_DOMAIN and CF_ACCESS_AUD are set together"))
	}
	if c.CFAccessTeamDomain != "" {
		if u, err := url.Parse("https://" + c.CFAccessTeamDomain); err != nil || u.Host != c.CFAccessTeamDomain ||
			u.Port() != "" || u.Path != "" || u.User != nil || !strings.Contains(u.Host, ".") {
			e.fail("CF_ACCESS_TEAM_DOMAIN", errors.New("must be a host name such as myteam.cloudflareaccess.com, without scheme or path"))
		}
		if c.AdminBaseURL == nil {
			e.fail("CF_ACCESS_TEAM_DOMAIN", errors.New("needs ADMIN_BASE_URL (Access protects the admin host)"))
		}
	}
	if c.CFAccessAUD != "" && !printableToken(c.CFAccessAUD, 256) {
		e.fail("CF_ACCESS_AUD", errors.New("must be the application's audience tag (printable, no spaces, ≤ 256 characters)"))
	}

	c.CloudflareAPIToken = e.str("CLOUDFLARE_API_TOKEN", "")
	c.CloudflareZoneID = strings.ToLower(e.str("CLOUDFLARE_ZONE_ID", ""))
	if (c.CloudflareAPIToken == "") != (c.CloudflareZoneID == "") {
		e.fail("CLOUDFLARE_API_TOKEN", errors.New("CLOUDFLARE_API_TOKEN and CLOUDFLARE_ZONE_ID are set together"))
	}
	if c.CloudflareAPIToken != "" && !printableToken(c.CloudflareAPIToken, 256) {
		e.fail("CLOUDFLARE_API_TOKEN", errors.New("must be printable ASCII without spaces, at most 256 characters"))
	}
	if c.CloudflareZoneID != "" && !isHex(c.CloudflareZoneID, 32) {
		e.fail("CLOUDFLARE_ZONE_ID", errors.New("must be the 32-character hex zone id"))
	}

	c.TurnstileSiteKey = e.str("TURNSTILE_SITE_KEY", "")
	c.TurnstileSecret = e.str("TURNSTILE_SECRET", "")
	if c.TurnstileSiteKey == "" && c.TurnstileSecret == "" && c.Env != EnvProd {
		c.TurnstileSiteKey, c.TurnstileSecret = TurnstileTestSiteKey, TurnstileTestSecret
	}
	if (c.TurnstileSiteKey == "") != (c.TurnstileSecret == "") {
		e.fail("TURNSTILE_SECRET", errors.New("TURNSTILE_SITE_KEY and TURNSTILE_SECRET are set together"))
	}
	if c.TurnstileSiteKey != "" && !printableToken(c.TurnstileSiteKey, 256) {
		e.fail("TURNSTILE_SITE_KEY", errors.New("must be printable ASCII without spaces, at most 256 characters"))
	}
	if c.TurnstileSecret != "" && !printableToken(c.TurnstileSecret, 256) {
		e.fail("TURNSTILE_SECRET", errors.New("must be printable ASCII without spaces, at most 256 characters"))
	}

	c.ErasureLogPath = strings.TrimSpace(e.str("ERASURE_LOG_PATH", ""))
}

// loadCatalog reads the title catalogue's settings (m6-design §4, §5).
func (c *Config) loadCatalog(e *envReader) {
	c.CatalogContactURL = e.str("CATALOG_CONTACT_URL", "")
	if c.CatalogContactURL != "" {
		u, err := url.Parse(c.CatalogContactURL)
		web := err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil
		mail := err == nil && u.Scheme == "mailto" && strings.Contains(u.Opaque, "@")
		if !printableToken(c.CatalogContactURL, 256) || !web && !mail {
			e.fail("CATALOG_CONTACT_URL", errors.New("must be an http(s) or mailto: URL where the operator can be reached, without credentials"))
		}
	}
	c.SteamAPIKey = e.str("STEAM_API_KEY", "")
	if c.SteamAPIKey != "" && !printableToken(c.SteamAPIKey, 256) {
		e.fail("STEAM_API_KEY", errors.New("must be printable ASCII without spaces, at most 256 characters"))
	}
}

// printableToken reports whether s is 1..maxLen printable ASCII characters without spaces.
func printableToken(s string, maxLen int) bool {
	if s == "" || len(s) > maxLen {
		return false
	}
	for _, c := range []byte(s) {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// validateProd refuses development defaults and missing secrets in production.
func (c Config) validateProd(e *envReader) {
	if c.DatabaseURL == DefaultDatabaseURL {
		e.fail("DATABASE_URL", errors.New("the development default is not allowed in prod"))
	}
	if err := requireVerifiedTLS(c.DatabaseURL); err != nil {
		e.fail("DATABASE_URL", err)
	}
	if c.EncryptionKey == "" {
		e.fail("ENCRYPTION_KEY", errors.New("required in prod"))
	}
	if c.PublicBaseURL.Scheme != "https" {
		e.fail("PUBLIC_BASE_URL", errors.New("must be https in prod"))
	}
	for _, o := range c.AllowedOrigins {
		if !strings.HasPrefix(o, "https://") {
			e.fail("ALLOWED_ORIGINS", fmt.Errorf("%q must be https in prod", o))
		}
	}
	// The worker role calls Twitch too (subscriptions, rewards, redemption statuses): without
	// the credentials its Twitch jobs would be dropped as done (M3 review M5).
	if (c.Has(RoleAPI) || c.Has(RoleWorker)) && (c.TwitchClientID == "" || c.TwitchClientSecret == "") {
		e.fail("TWITCH_CLIENT_ID", errors.New("TWITCH_CLIENT_ID and TWITCH_CLIENT_SECRET are required for the api and worker roles in prod"))
	}
	if c.TwitchIssuer != DefaultTwitchIssuer {
		e.fail("TWITCH_ISSUER", errors.New("may only be overridden in dev"))
	}
	if c.TwitchAPIURL != DefaultTwitchAPIURL {
		e.fail("TWITCH_API_URL", errors.New("may only be overridden in dev"))
	}
	// SPEC: invite links are valid for 24 hours; dev and tests may shorten them.
	if c.InviteTTL != DefaultInviteTTL {
		e.fail("INVITE_TTL", errors.New("may only be changed in dev"))
	}
	// The api role verifies with it; the worker role signs new subscriptions with it.
	if (c.Has(RoleAPI) || c.Has(RoleWorker)) && slices.Contains(c.TwitchEventSubSecrets, DevEventSubSecret) {
		e.fail("TWITCH_EVENTSUB_SECRET", errors.New("required for the api and worker roles in prod; the development default is not allowed"))
	}
	if c.AdminBaseURL != nil && c.AdminBaseURL.Scheme != "https" {
		e.fail("ADMIN_BASE_URL", errors.New("must be https in prod"))
	}
	// The always-pass test keys would accept any bot (m5-design §6.1).
	if isTurnstileTestKey(c.TurnstileSiteKey) || isTurnstileTestKey(c.TurnstileSecret) {
		e.fail("TURNSTILE_SECRET", errors.New("Cloudflare's Turnstile test keys are not allowed in prod"))
	}
	// Twitch calls back only on https port 443 (m3-design §5).
	if u, err := url.Parse(c.TwitchEventSubCallbackURL); err == nil &&
		(u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") || u.Path != EventSubPath) {
		e.fail("TWITCH_EVENTSUB_CALLBACK_URL", fmt.Errorf("must be https on port 443 with path %s in prod", EventSubPath))
	}
}

// parseEventSubSecrets splits the comma list of EventSub secrets; each must be 10..100
// printable ASCII characters (Twitch's rule), and the values are never echoed in errors.
func parseEventSubSecrets(e envReader, raw string) []string {
	var out []string
	for i, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		ok := len(s) >= 10 && len(s) <= 100
		for _, c := range []byte(s) {
			if c < 0x21 || c > 0x7e {
				ok = false
			}
		}
		if !ok {
			e.fail("TWITCH_EVENTSUB_SECRET", fmt.Errorf("secret %d must be 10 to 100 printable ASCII characters without spaces", i+1))
			continue
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}

// requireVerifiedTLS fails closed unless every host the driver may connect to (the primary
// and each fallback) uses TLS with certificate and host-name verification, which is what
// sslmode=verify-full yields. It parses the string exactly as the driver does, so key=value
// DSNs and repeated parameters are judged by their effective value. sslmode=verify-ca is
// refused too: it does not check the host name.
func requireVerifiedTLS(dsn string) error {
	cfg, err := pgconn.ParseConfig(dsn)
	if err != nil {
		// The parse error can quote the password; never include it.
		return errors.New("is not a valid PostgreSQL connection string")
	}
	verified := func(t *tls.Config) bool {
		return t != nil && !t.InsecureSkipVerify && t.ServerName != ""
	}
	if !verified(cfg.TLSConfig) {
		return errors.New("must use sslmode=verify-full in prod")
	}
	for _, fb := range cfg.Fallbacks {
		if !verified(fb.TLSConfig) {
			return errors.New("must use sslmode=verify-full for every host in prod")
		}
	}
	return nil
}

func parseRoles(e envReader, raw string) []Role {
	var roles []Role
	for part := range strings.SplitSeq(raw, ",") {
		r := Role(strings.TrimSpace(part))
		switch r {
		case "":
			continue
		case RoleAPI, RoleWorker, RoleIngest:
			if !slices.Contains(roles, r) {
				roles = append(roles, r)
			}
		default:
			e.fail("ROLES", fmt.Errorf("unknown role %q (want api, worker, ingest)", r))
		}
	}
	if len(roles) == 0 {
		e.fail("ROLES", errors.New("at least one role is required"))
	}
	return roles
}

func parseOrigins(e envReader, raw string) []string {
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		o := strings.TrimSuffix(strings.TrimSpace(part), "/")
		if o == "" {
			continue
		}
		u, err := url.Parse(o)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" ||
			u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
			e.fail("ALLOWED_ORIGINS", fmt.Errorf("%q is not an origin like https://example.com", o))
			continue
		}
		out = append(out, u.Scheme+"://"+u.Host)
	}
	return out
}

func parsePrefixes(e envReader, raw string) []netip.Prefix {
	var out []netip.Prefix
	for part := range strings.SplitSeq(raw, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			e.fail("TRUSTED_PROXY_CIDRS", err)
			continue
		}
		out = append(out, p.Masked())
	}
	return out
}

func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "unknown"
	}
	return h
}

// envReader collects every invalid variable so one start-up attempt reports all problems.
// errs is a pointer so copies of the reader share one error list.
type envReader struct {
	lookup lookupFunc
	errs   *[]error
}

func (e *envReader) fail(key string, err error) {
	*e.errs = append(*e.errs, fmt.Errorf("%s: %w", key, err))
}

func (e envReader) err() error {
	return errors.Join(*e.errs...)
}

func (e *envReader) str(key, fallback string) string {
	if v, ok := e.lookup(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return fallback
}

func (e *envReader) int(key string, fallback int) int {
	raw := e.str(key, "")
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		e.fail(key, err)
		return fallback
	}
	return v
}

func (e *envReader) float(key string, fallback float64) float64 {
	raw := e.str(key, "")
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
		e.fail(key, fmt.Errorf("must be a positive number, got %q", raw))
		return fallback
	}
	return v
}

func (e *envReader) bool(key string, fallback bool) bool {
	raw := e.str(key, "")
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		e.fail(key, err)
		return fallback
	}
	return v
}

func (e *envReader) duration(key string, fallback time.Duration) time.Duration {
	raw := e.str(key, "")
	if raw == "" {
		return fallback
	}
	v, err := time.ParseDuration(raw)
	if err != nil || v < 0 {
		e.fail(key, fmt.Errorf("must be a non-negative duration such as 30s, got %q", raw))
		return fallback
	}
	return v
}
