# Security, DDoS and abuse protection

Revised 2026-11-17: Cloudflare + UpCloud specifics, Paddle webhooks, admin area, public reporting,
GDPR (ADR-0013), managed-database backups.

## Assets and threat model

| Asset | Why it matters |
| --- | --- |
| Live auction state and event log | Wrong winner / lost bids = streamer's public embarrassment and money disputes |
| Integration OAuth tokens and API keys (Twitch, later tip services) | Allow reading donations and creating/refunding Twitch rewards on the streamer's channel |
| Viewer personal data: nicknames, bid messages, per-person amounts | GDPR obligations (ADR-0013); per-person amounts are never public |
| Subscription state | Free/Pro entitlements; forged upgrades are direct revenue loss |
| Admin area | Can change plans, block users, run erasures — highest privilege |
| AI API key and quota | Direct money loss |
| Availability during live streams | The product's whole value is "it works while I'm live" |

| Actor | Goal | Main vectors |
| --- | --- | --- |
| DDoS attacker (rival, raid troll, extortion) | Take a streamer's auction or the whole site down live | Volumetric floods, L7 floods on public/search endpoints, WebSocket exhaustion, login floods |
| Scraper | Bulk-harvest public history / nicknames | High-rate crawling of `/api/public/*` |
| Malicious viewer | Manipulate a lot, inject content, burn AI quota, post abuse | Crafted messages (prompt injection, XSS payloads, huge text), offensive nicknames/lot names, tiny-amount spam, bid floods up to the 10,000 cap |
| Rogue / compromised moderator | Sabotage the auction | Mass delete/merge, undo others, rollback |
| Leaked invite link | Gain moderator access | Invite URL pasted in public chat or screenshot |
| Account takeover | Control a streamer account | Session theft, CSRF, OAuth misconfiguration, compromised Twitch account |
| Fake webhook sender | Inject fake bids or fake upgrades | Forged Twitch or Paddle webhooks, replayed Paddle events |
| Free-plan abuser | Get Pro features for free | Client-side limit bypass, racing requests, repeated trials with new Twitch accounts |
| Malicious reporter | Harass a streamer or flood the admin queue | Mass false reports |
| Insider / host compromise | Steal tokens or personal data | DB dump, logs, backups, error reports |

## DDoS protection — layered

### Layer 1: Cloudflare edge (ADR-0009)

- All hostnames proxied by Cloudflare with always-on L3/4/7 mitigation. **The origin accepts only
  Cloudflare**: UpCloud firewall + `nftables` allow 443 only from
  [Cloudflare's ranges](https://www.cloudflare.com/ips/), and Caddy requires Authenticated Origin
  Pulls. Origin IP never published; an external probe alerts if the origin answers directly.
- Static assets fully cached; public JSON cached via one Cache Rule + origin
  `Cloudflare-CDN-Cache-Control` (ADR-0005); history keeps `stale-while-revalidate` and
  `stale-if-error` so the edge serves during origin trouble. Smart Tiered Cache on.
- **Edge rate limiting is coarse by plan**: Free = 1 rule, 10 s window, IP only; Pro = 2 rules,
  windows up to 1 minute ([docs](https://developers.cloudflare.com/waf/rate-limiting-rules/)).
  Proposed rules:

| Plan | Rule | Expression | Limit per IP | Action |
| --- | --- | --- | --- | --- |
| Free | 1 | `/auth/*` or `/ws` or `/api/public/*/search` or `/invite/*` | 15 / 10 s | block 10 s (only option on Free) |
| Pro | 1 | same as above | 40 / 1 min | block 10 min |
| Pro | 2 | `/api/public/*` (counts cache misses only, where the plan allows) | 120 / 1 min | managed challenge |

  Everything finer (per user, per streamer, per auction, per route class) is enforced in the app
  (Layer 3).
- WAF custom rules (counted against the plan's custom-rule allowance, not verified): allow
  `/webhooks/paddle` only from Paddle's published IPs
  ([list](https://developer.paddle.com/webhooks/about/respond-to-webhooks)) and skip bot checks for
  it; skip bot checks for `/webhooks/twitch` (Twitch publishes no stable IP list — HMAC is the
  control); block methods other than GET/HEAD on `/api/public/*`; block bodies > 1 MB.
- **Bot protection:** on Free, Bot Fight Mode cannot be skipped per path
  ([docs](https://developers.cloudflare.com/bots/get-started/bot-fight-mode/)) and would challenge
  webhooks — keep it **off** on Free; on Pro use Super Bot Fight Mode with a skip rule for
  `/webhooks/*`. Never challenge `/ws` or `/api/v1/*` mid-session (would break the live app).
- "Under attack" runbook: Under Attack Mode for HTML routes only (Configuration/Page rule
  excluding `/webhooks/*`, `/ws`, `/api/v1/*`), raise public JSON `max-age` to 60 s via config,
  disable public search, keep authenticated streamers working.

### Layer 2: origin reverse proxy (Caddy)

- TLS with a Cloudflare Origin CA certificate, Authenticated Origin Pulls (client cert required),
  HTTP/2, request header/body size limits (`max_header_size 64KB`, body 1 MB except import
  endpoints at 5 MB), read/write timeouts, `X-Request-Id`.
- Only Cloudflare IPs accepted (firewall); health checks from localhost.

### Layer 3: application

- **Real client IP** only from `CF-Connecting-IP` when the peer is in `TRUSTED_PROXY_CIDRS`.
  Full IPs exist only in memory (rate limiter keys); logs get truncated IPs (ADR-0013).
- **Rate limiters** (token bucket / GCRA; in process at Stage 1, Valkey at Stage 2+), keyed by:
  - IP (anonymous): public reads 10 req/s burst 30; search 1 req/s burst 5; reports 5/hour;
    privacy requests 3/day; invite page 10/min.
  - user (session): 20 req/s burst 60 REST; WS 20 msgs/s burst 40 per socket.
  - streamer/auction: commands 50/s per auction (protects the actor from a rogue moderator script),
    AI re-runs 10/min, exports 5/hour, invites created 20/day
    and at most 10 open.
  - auction × user (M4, m4-design §6.5): the heavy (clear/load), undo and spin buckets are kept per
    user, with the per-auction bucket at 3× as a ceiling that the streamer's own use never counts
    toward, so a moderator cannot use up the streamer's undo; rollback burst 2 then 1/10 s;
    rollback preview and state-at-seq 1/2 s; log reads 5/s; invite preview and accept 10/min per
    IP and per user.
  - provider per application (outbound): ADR-0007.
- **Concurrency limits / load shedding** per route class with priority: webhooks & ingest >
  privileged commands > privileged reads > public reads. Each class has its own semaphore; full ⇒
  `503` + `Retry-After` (edge serves stale for history). Separate DB pools per role so a public
  flood cannot starve the actors.
- **Request hygiene:** `http.MaxBytesReader` everywhere, strict JSON decoding
  (`DisallowUnknownFields` on commands), `statement_timeout` 2 s for public queries, keyset
  pagination only (no `OFFSET`), page size ≤ 50, search needs ≥ 3 characters and uses `pg_trgm`
  indexes, date ranges capped (≤ 1 year per query).
- **WebSocket limits:** `Origin` must exactly match an `ALLOWED_ORIGINS` entry (scheme
  included; empty or `null` refused), checked first, then an authenticated session is required
  *before* upgrade (anonymous viewers get no sockets); max 10 sockets per user and 20 per IP
  (IPv6 grouped by /64); `WS_MAX_CONNS` per instance;
  accept rate limit 200/s per instance; read limit 16 KB per message; per-socket outbound queue 64
  (overflow ⇒ close 4008); ping 25 s, read deadline 60 s; subscribe only to auctions the user has a
  grant for.
- **Expensive operations** are never reachable anonymously: AI runs only for Pro streamers' bids or
  by permitted moderators within quota; wheel draws need the streamer or a moderator who may pick the winner
  and are rate limited (the seed of a verifiable draw stays on the server until the result); imports/exports are size- and rate-limited.
- **Abuse cap:** 10,000 bids per auction for every plan, enforced by the actor; excess channel-point
  redemptions are refunded at once (m3-design §11; money donations decided with the first tip service).

### Public history scraping

Public history is public by design, so the strategy is *make bulk reads cheap and bounded*
rather than *try to hide data*:

- All list/detail endpoints are cacheable and served from projections; identical queries collapse
  at the edge.
- No per-person amounts, no bid messages in public DTOs (enforced in `httpapi/dto`, tested per
  field). **Donor nicknames are off by default** and appear only if the streamer opted in. Lot
  totals shown unless the streamer hides them.
- Keyset pagination, ≤ 50 items per page, no "export all" for anonymous users.
- Nickname search exists only on pages that opted in to nicknames; per-IP limit 1/s, minimum
  length, cached results, and it can be disabled per streamer or globally under attack.
- `robots.txt` allows only the HTML pages; the JSON API is `Disallow`. Respectful crawlers stay
  out; the rest hit rate limits.
- Streamer controls: hide an auction, make the page private, hide nicknames, remove one nickname —
  these purge Cloudflare's cache for that handle by prefix (available on all plans since April 2025,
  with plan-dependent purge rate limits;
  [changelog](https://developers.cloudflare.com/changelog/post/2025-04-01-purge-for-all/)); purges
  are coalesced per handle in a River job.

## Application security

- **Auth & sessions:** ADR-0011 (Twitch OIDC + PKCE, no email scope, `__Host-` cookie, server-side
  sessions without IPs, Origin checks, no tokens in JS).
- **Authorization:** every command checked by the auction actor against the moderator grant **and
  the plan entitlements**; managing moderators is streamer-only; per-field DTO filtering by
  permission.
- **Plan enforcement:** server-side only (ADR-0012): cross-auction limits in locked transactions,
  in-auction limits in the actor, integration and moderator limits at connect/accept time; the UI
  merely hides. Trial is granted once per account and per linked Twitch id.
- **Moderator invites:** single-use, 24 h, token hashed at rest, never logged, `noindex`,
  `Referrer-Policy: no-referrer`; streamer sees pending invites and can revoke; acceptance shows the
  streamer's handle and the permission preset before confirming. The token travels in the URL
  fragment (`/invite#t=…`, never sent to a server) and in POST bodies, never in a path or query
  (ADR-0011, revised M4). Twitch moderator import uses a one-time `moderation:read` consent and
  revokes the token at once; nothing is stored.
- **Rogue moderator containment:** every action logged with actor; *Undo others* and rollback
  (ADR-0004; rollback needs its own *Roll back* permission); per-auction and per-user command
  rate limits; streamer can revoke instantly (the moderator's subscriptions to that auction end
  with `error{forbidden}`, the next command is refused); "bulk destructive" commands (clear all, load)
  require the *Delete* permission and are rate-limited; merging needs *Group lots* and can be undone; removing channel-point
  bids, with or without refund, requires *Refunds* (M4 product decision), so the Helper and
  Moderator presets cannot spend viewers' points.
- **Untrusted bid content:** nicknames and messages are stored raw, length-capped (nickname 64,
  message 500 chars), rendered as text only (Vue `{{ }}`, never `v-html`); the rules panel's
  rich text is sanitised server-side with an allow-list (e.g. `bluemonday`) and rendered with a
  strict CSP. Links added by the AI are built from catalogue
  ids only; people can add any http(s) link to a lot, and pages show its real host next to it.
- **Profanity filter:** on lot names and nicknames in public DTOs (en + ru word lists, normalised
  for leetspeak/homoglyphs), on by default, streamer can switch it off; raw values are kept so the
  switch is instant (ADR-0013 §6).
- **Prompt injection:** ADR-0008 §7 — the model has no tools or side effects, outputs are schema-
  validated, amounts never come from the model, and only the message text is sent.
- **Twitch webhooks:** HMAC-SHA256 over `message-id + timestamp + body` with constant-time
  compare, reject timestamps older than 10 minutes, dedupe message ids (inbox unique key also
  protects), body limit 64 KB, verification before JSON parsing.
- **Paddle webhooks** (ADR-0012): edge IP allow-list + app re-check of the source IP; raw body
  (≤ 256 KB) verified before parsing: `Paddle-Signature` `ts`/`h1`, HMAC-SHA256 over
  `ts:rawBody` with the destination secret, constant-time compare, accept any matching `h1`
  (rotation), reject outside a 5 s timestamp tolerance
  ([Paddle docs](https://developer.paddle.com/webhooks/signature-verification)); dedupe by event id;
  respond `200` within 5 s and process asynchronously; **state is re-read from Paddle's API**, so a
  replayed or reordered event cannot grant anything Paddle does not currently say. Separate secrets
  for sandbox and live; `ENV=prod` refuses sandbox keys.
- **Donation spam with tiny amounts:** streamer setting "minimum amount for a bid" and "minimum
  amount for AI"; below threshold → pending queue without AI.
- **Headers:** CSP (`default-src 'self'`, `connect-src` for our API/WS, `img-src 'self' data: https:` — catalogue images and, from M2, the wheel centre image, which a streamer may hot-link from any https host and which only privileged clients render; no image proxy for now,
  `script-src`/`frame-src` additionally for Paddle.js **only on the plan page**), HSTS,
  `X-Content-Type-Options`, `Referrer-Policy: strict-origin-when-cross-origin`,
  `frame-ancestors 'none'`.
- **Dependencies & CI:** private GitHub repo; GitHub Actions runs `govulncheck` (backend job)
  and `npm audit --audit-level=high` (frontend job; high and critical fail the build, moderate
  ones are reported), both also in `make ci`; Dependabot weekly for Go modules, npm, the
  Dockerfile and GitHub Actions; actions pinned by full commit SHA with the version in a comment;
  images pinned by digest (Dockerfile bases and the CI Postgres service, the latter bumped by
  hand); distroless non-root runtime (already in the scaffold); production deploy job behind a
  GitHub environment with required reviewers; repository secrets scoped to that environment;
  branch protection on `main`.
- **Internal endpoints:** `/internal/*` and `/metrics` bound to the private interface only;
  shared-secret header for owner forwarding; never routed by the edge.

## Admin area

Internal tool with its own role, never linked from the product or public pages.

- **Access path:** separate hostname (`ADMIN_BASE_URL`) served by the same binary but a separate
  route group and SPA entry, with Cloudflare Access (Zero Trust) in front so
  unauthenticated requests never reach the origin, *plus* the `admin` role on our side (set only by
  a server CLI). Decided 2026-12-31 (PD5-19). Admin sessions:
  8-hour absolute lifetime, re-login for destructive actions (erasure, blocking).
- **Functions:** user lookup (by handle, Twitch login or internal id — no email exists), plan and
  trial changes (`plan_overrides` with reason and expiry), blocking (account → sessions revoked,
  actors stopped, public pages show "unavailable", integrations paused), privacy requests (erasure,
  access export; ADR-0013), reports queue, billing anomalies from Paddle sync.
- **Audit log:** every admin read of personal data and every write goes to `admin_audit` (admin id,
  action, target, reason, before/after summary, time), append-only for the app role (no
  UPDATE/DELETE grant), kept 2 years. Viewing the audit log is itself audited.
- **Least data:** admin views show truncated data by default (e.g. bid messages collapsed) and
  reveal on click (audited).

## Reports (public Report link)

- Every public page (`/@handle`, `/@handle/live`, auction detail) has a Report link → small form
  (category: offensive content, impersonation, personal data, other; free text ≤ 1,000 chars;
  target = handle/auction/lot/nickname reference captured automatically).
- Anonymous submission; protected by Cloudflare Turnstile on the form (does not affect webhooks or
  the app) and per-IP limits (in memory only — the reporter's IP is not stored).
- Reports land in `reports` with status; the admin queue groups duplicates per target; actions
  (hide lot name, hide nickname, contact streamer in-app, block) are audited. Mass-report
  protection: a target is never auto-hidden by report count alone.
- Personal-data reports ("remove my nickname") are routed to the privacy-request flow.

## Secrets

| Secret | Storage | Rotation |
| --- | --- | --- |
| `ENCRYPTION_KEY` (data key for integration tokens and sealed cookies; format `kid:base64(32 bytes)[,kid:…]`, first = active, generated with `api keygen`) | root-only env file on the app server (MVP), outside the database and outside backups; a KMS/Vault later | key id in each ciphertext; rotate yearly by prepending a new key, re-encrypt in background (`Keyring.NeedsRotation`), then drop the old key |
| Integration OAuth refresh tokens, API keys | Postgres, AES-256-GCM encrypted with `ENCRYPTION_KEY`, AAD = connection id | provider refresh; revoke on disconnect |
| Twitch client secret, EventSub secret | env/secret file | on compromise; EventSub secret per subscription can be rotated by resubscribing |
| `PADDLE_API_KEY`, `PADDLE_WEBHOOK_SECRET` | env/secret file; separate sandbox/live | yearly or on compromise (Paddle supports multiple `h1` during rotation) |
| `ANTHROPIC_API_KEY` | env/secret file; workspace spend limit set in the provider console as a second cap | quarterly |
| `CLOUDFLARE_API_TOKEN` | env/secret file; scoped to cache purge on one zone only | yearly |
| DB credentials | env/secret file; separate roles: `auc_app` (DML), `auc_migrate` (DDL), `auc_readonly` (standby/analytics), `glitchtip`; TLS `verify-full` to the managed instance; database IP access limited to the private network | quarterly |
| Backup encryption (`age` recipient key) | public key on the server; private key offline (owner's password manager + paper) | on compromise |
| GitHub Actions deploy key / registry token | GitHub environment secrets (production, required reviewers) | yearly |
| Grafana Cloud / GlitchTip tokens | env/secret file | yearly |
| Session tokens, invite tokens | only SHA-256 hashes stored | — |

Never in logs or error reports: tokens, cookies, `Authorization` headers, invite tokens, full IPs,
bid messages and nicknames (ADR-0013). The logging middleware redacts by header name and path
pattern; GlitchTip's `BeforeSend` scrubs request data.

## Backups and recovery

- **Provider PITR**: UpCloud Managed PostgreSQL — daily full + WAL every 5 minutes, PITR within
  15 days (Regular backups on Standard plans), stored in another location in the same region; a
  restore creates a new service ([backups](https://upcloud.com/docs/products/managed-postgresql/backups/)).
  **RPO ≈ 5 min.**
- **Independent copy**: nightly `pg_dump -Fc`, encrypted with `age`, uploaded with a write-only key
  to EU object storage at a different provider with versioning/object lock, 30-day retention
  (Azure storage, EU region). Protects against UpCloud account compromise or accidental service deletion.
- **RTO**: Stage 1 ≈ 30–60 min (PITR restore to a new service, switch `DATABASE_URL`, redeploy);
  Stage 2+ minutes (2-node automatic failover; time not published by UpCloud — *measure* in
  staging).
- **Restore runbook** includes re-applying the independent durable erasure log (`ERASURE_LOG_PATH`,
  containing participant IDs and timestamps only, stored outside the primary database alongside
  backups) via `api privacy replay <erasure-log-path>` and running the retention job before the
  restored database takes traffic (ADR-0013 §5, `m5-design.md` §8.2).
- Quarterly automated restore drill: PITR into a scratch service and the latest dump into a local
  Postgres; verify row counts and that the last live auction replays to the same state as its last
  snapshot.
- App server: no state worth backing up beyond config (in git) and secrets (owner's password
  manager); GlitchTip data is disposable. Valkey holds nothing that needs backing up (ADR-0006).
- Termination protection enabled on the managed database service.

## Privacy

Full design in [ADR-0013](adr/0013-personal-data-gdpr.md). Summary of controls relevant to
security: no emails anywhere; integration tokens encrypted; IPs only in memory or truncated in
14-day logs; bid messages deleted after 12 months; erasure = nickname → "Anonymous" + messages
deleted, amounts kept, logged; only message text to the AI provider; processors under DPA (UpCloud,
Cloudflare, Anthropic, Paddle, Grafana Labs, plus the backup storage provider). The SPEC notes the
original stores no donation statistics on its servers; **our version does** (bid records are the
product), and the privacy policy must say so. Lawyer review of the policy, legal bases, controller
roles and transfers is part of M8.
