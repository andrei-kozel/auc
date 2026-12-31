# ADR-0009: Cloudflare edge in front of a locked-down UpCloud origin in Helsinki

Status: accepted · Date: 2026-11-17 · **Revised 2026-11-17** (see note at the end)

## Context

The owner wants DDoS protection and scale on a small budget. Volumetric (L3/L4) attacks cannot be
absorbed by a single server; they must be stopped upstream. Layer-7 floods target the
cheapest-to-send, most-expensive-to-serve endpoints (search, history, WebSocket upgrades, auth).
Streaming communities are frequent DDoS targets (rival streamers, raids).

Audience (settled, resolves old Q2): a **global** SaaS operated from Sweden; English and Russian UI;
Russian-speaking users are welcome but nothing targets Russia — no Russian hosting, no ruble
pricing, no `.ru` domain. From June 2025 Russian ISPs throttled Cloudflare traffic (reported 16 KB
cap per connection) ([The Record](https://therecord.media/cloudflare-russia-restricting-access-crackdown),
[Mediazona](https://zona.media/article/2025/06/19/cloudflare),
[Security Boulevard](https://securityboulevard.com/2025/06/russian-throttling-of-cloudflare-renders-many-websites-barely-usable/));
2026 reports describe it as ongoing but intermittent and the current state is **not verified**.
The owner accepts this risk, with a page-load test from Russia before M5 ships (open question Q11).

## Decision

1. **Cloudflare (Free or Pro at launch; recommendation: Pro before public launch, see below)** proxies
   all public hostnames. Static SPA assets (hashed filenames) are served with
   `Cache-Control: public, max-age=31536000, immutable`; `index.html` with `max-age=60`.
2. **Origin: one UpCloud Cloud Server in Helsinki** (Stage 1: 4 vCPU / 8 GB) in the same zone as
   the Managed PostgreSQL service (ADR-0002), joined to an SDN private network; Caddy as reverse
   proxy (TLS with a Cloudflare Origin CA certificate, simple blue/green upstream switch); Docker
   Compose.
3. **Origin lock-down — origin accepts only Cloudflare.** UpCloud firewall (and host `nftables` as
   a second layer) allows TCP 443 only from Cloudflare's published ranges
   ([IP list](https://www.cloudflare.com/ips/)), refreshed by a weekly job that fails loudly on
   change; Caddy additionally requires **Authenticated Origin Pulls** (Cloudflare's client
   certificate) so a request from another Cloudflare customer's zone is rejected too. Alternative
   with no inbound ports at all: `cloudflared` tunnel — keep as the fallback if firewall management
   becomes error-prone. SSH only over WireGuard or the UpCloud console; the origin IP is never
   published (fresh IP at launch, no historical DNS A record, no origin IP in error pages, outbound
   mail not sent from the origin).
4. **Trusted client IP.** The app reads `CF-Connecting-IP` only when the TCP peer is in
   `TRUSTED_PROXY_CIDRS` (the same Cloudflare list); otherwise uses the peer.
5. **Edge rules.** Plan limits shape this ([rate limiting rules](https://developers.cloudflare.com/waf/rate-limiting-rules/)):
   Free = **1** rate-limiting rule, 10-second period, IP only; Pro = **2** rules, periods up to
   1 minute. So the edge carries one or two coarse rules (auth + WS upgrades + search on one
   expression; public API cache misses on the second) and the fine-grained per-IP/user/streamer
   limits live in the app (`security.md`). **Bot Fight Mode (Free) cannot be skipped by WAF custom
   rules** ([docs](https://developers.cloudflare.com/bots/get-started/bot-fight-mode/)), so on Free it
   must stay **off** or it will challenge Twitch EventSub and Paddle webhooks; Pro's Super Bot Fight
   Mode can be skipped for `/webhooks/*`. Challenges never on `/webhooks/*` or on `/ws` and
   `/api/v1/*` for authenticated sessions. "Under attack" playbook in `security.md`.
6. **Cacheable public data** (ADR-0005). Cloudflare does **not** cache JSON by default — caching is
   by file extension ([default cache behaviour](https://developers.cloudflare.com/cache/concepts/default-cache-behavior/)) —
   so a **Cache Rule** marks `/api/public/*` as *eligible for cache* with Edge TTL "use cache-control
   header if present, bypass if not". The TTL itself comes from the origin, because the Edge Cache
   TTL *override* has plan minimums (Free 2 h, Pro 1 h, Business 1 s,
   [edge TTL](https://developers.cloudflare.com/cache/how-to/edge-browser-cache-ttl/)), while origin
   `Cache-Control` is honoured on Free/Pro/Business by default
   ([origin cache control](https://developers.cloudflare.com/cache/concepts/cache-control/)).
   Header recipe and the test for the 1 s live board: ADR-0005 §Edge headers and open question Q9.
   **Smart Tiered Cache** is on (available on Free) so cache misses funnel through one upper-tier
   data centre to the origin ([tiered cache](https://developers.cloudflare.com/cache/how-to/tiered-cache/)).
7. **Purge.** Streamer privacy actions (hide auction, private page, hide nicknames, erasure) purge
   by prefix `/api/public/s/{handle}/` and by URL for HTML; purge by prefix/tag is available on all
   plans since April 2025 with plan-dependent rate limits
   ([changelog](https://developers.cloudflare.com/changelog/post/2025-04-01-purge-for-all/)).
   Purges are queued as River jobs and coalesced per handle to respect those limits.
8. The application depends only on generic features (a trusted client-IP header, cache headers,
   WebSocket proxying), so moving off Cloudflare stays a configuration change.

**Free vs Pro.** Free is acceptable for closed beta. Before public launch, Pro (managed WAF rules,
skippable Super Bot Fight Mode, 2 rate rules with 1-minute windows) is the recommendation; Business
only if the 1 s live-board TTL cannot be achieved with origin headers (Q9). Decided
2026-12-31: Pro from the public launch.

## Alternatives considered

- **No edge, origin-only rate limiting**: cannot survive any volumetric attack.
- **Russian DDoS-protection CDN (DDoS-Guard, Qrator, StormWall) or a second geo-DNS edge for
  Russia**: considered while the audience was undecided; rejected because nothing targets Russia
  and these add payment/sanctions/legal complexity for a Swedish sole trader.
- **Hetzner / OVH / hyperscaler origin**: Hetzner and OVH were the earlier examples; UpCloud chosen
  by the owner (EU/Nordic provider, managed PostgreSQL in Helsinki, DPA available). Hyperscalers
  with cloud WAF/Shield: strong but expensive and heavy to operate; Stage 4 option.
- **Serverless/edge functions for public pages**: very scalable, but splits the codebase and the
  data path; the cache-header approach gets most of the benefit.

## Consequences

- MVP hosting cost: one UpCloud server + Managed PostgreSQL + Cloudflare plan + off-provider
  backup storage.
- Origin must never be reachable directly; a firewall misconfiguration is a critical finding
  (checked by an external probe that must get a connection refusal/timeout on the origin IP).
- WebSockets through the edge can be terminated during edge maintenance; the client reconnect +
  resume protocol (ADR-0005) is mandatory, not optional.
- Russian users may see slow or broken loads; mitigations within our control are small initial
  bundles (route-level code splitting, public pages in their own small chunk), HTTP/2 and few
  requests per page. If the Q11 test fails badly, the owner accepts it or reopens this ADR.

## Revised 2026-11-17

Was: shape accepted, provider pending old open question Q2 (audience geography), with a branch for
a Russian edge provider. Changed because the owner settled: global SaaS from Sweden, Cloudflare in
front of everything (Free/Pro to start), UpCloud Helsinki origin that only accepts Cloudflare, and
the Russia throttling risk accepted with a test before M5. Added plan-specific Cloudflare limits
found while verifying (1–2 rate rules, Bot Fight Mode not skippable on Free, JSON not cached
without a Cache Rule).

## Revised 2026-12-09 (M5)

Made concrete for M5 ([`m5-design.md`](../m5-design.md) §4, §10):

- **Purge by tag**, not by prefix: public responses carry `Cache-Tag: s:{handle}` (and `live` on
  the live board); writers queue tags in a `cdn_purges` table in their transaction, and one River
  job sends at most one purge call per 15 s with up to 100 tags. Checked 2026-12-09: tag, prefix,
  host and purge-everything calls are limited to 5 per minute on Free (5 per second on Pro), bucket
  25, 100 operations per call ([purge](https://developers.cloudflare.com/cache/how-to/purge-cache/)).
- **HTML of public routes** (`/@…`, `/privacy…`) is edge-cached too (a second Cache Rule;
  `Cloudflare-CDN-Cache-Control: max-age=86400`, browser `no-cache`, `Cache-Tag: html`), purged by
  the deploy job. Was: `index.html` with `max-age=60` only.
- The Russia check (Q11) is scripted in the repo (`scripts/ru-probe.sh`, a public bundle budget
  in CI); the measurement from Russian networks is a manual step.
