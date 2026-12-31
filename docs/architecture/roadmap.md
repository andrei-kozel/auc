# Roadmap: MVP on one UpCloud server, then scale in stages

Revised 2026-11-17: stages re-expressed on UpCloud Helsinki + Cloudflare; Managed PostgreSQL from
day one; Twitch channel points first; billing, privacy and admin work added; v1 drops video
requests, marble auction, lucky-bid wheel and the desktop app. Milestone ids (M0–M8) refer to the
project [`ROADMAP.md`](../../ROADMAP.md), which is the authority on product order.

The infrastructure is staged so that nothing is added before a measured need, but the **code
shape** (actor + lease, inbox, DTO split, participants table, entitlements in `Decide`, drain) is in
place from day one because it is expensive to retrofit.

## Stage 0 — foundations (before feature work)

Scaffold changes listed in [README → Review of the existing scaffold](README.md#review-of-the-existing-scaffold):

1. Config (`ENV`, `ROLES`, trusted proxies, secrets incl. Paddle/Cloudflare), router groups and
   middleware chain, `/readyz` with DB check and draining state, metrics on an internal port.
2. pgx pool, goose migrations, River set-up, first tables: `users`, `user_logins`, `sessions`,
   `streamers` (handle), `auctions`, `auction_events`, `auction_snapshots`, `auction_leases`,
   `inbox`, `participants`, `bid_texts`.
3. `internal/auction` pure domain with `Decide/Apply/Invert`, `Entitlements` input and property
   tests; `internal/billing/plan` pure entitlements table (Free/Pro) even before Paddle exists.
4. `engine` actor + registry + lease + fenced store; drain on shutdown.
5. `realtime` WS gateway (`coder/websocket`), protocol v1, resume; frontend WS client with
   backoff/jitter and `seq`-ordered store; `vue-i18n` with `en` and `ru`.
6. CI on GitHub Actions (private repo): `go test -race`, `go vet`, `govulncheck`, frontend
   lint/type-check/tests, image build to GHCR.
7. Twitch login (openid only, no email) and handle selection at signup.

## Stage 1 — MVP on one app server + managed database

**Infrastructure (UpCloud Helsinki, one zone)**

- One Cloud Server (4 vCPU / 8 GB) on an SDN private network, Docker Compose
  (`deploy/compose.prod.yml`): Caddy → `api-blue` / `api-green` (each `ROLES=api,worker,ingest`),
  GlitchTip, Grafana Alloy (metrics → Grafana Cloud EU), nightly backup job. No Postgres container,
  no Redis.
- **UpCloud Managed PostgreSQL**, Standard plan, 1 node, 2 vCPU / 8 GiB, 15-day PITR, attached to
  the private network, public access disabled, termination protection on (ADR-0002). Confirm
  PostgreSQL 17, `pg_trgm` and `max_connections` first (Q23).
- **Cloudflare** (Free for closed beta, Pro from the public launch) in front of all
  hostnames; origin firewall to Cloudflare ranges + Authenticated Origin Pulls; Cache Rule for
  `/api/public/*`; Smart Tiered Cache; WAF rules for webhooks; rate rules from `security.md`.
- Deploy (GitHub Actions → WireGuard/self-hosted runner): build & push image → start idle colour →
  wait `/readyz` → switch Caddy upstream → SIGTERM old colour (drain) → keep old image for rollback.
  After the switch, purge Cloudflare tag `html` (as `.github/workflows/staging.yml` does).
- Production Caddyfile (M5, m5-design §4.4), as in `deploy/staging/Caddyfile`: for
  `@public_html path /@* /privacy*` add `Cloudflare-CDN-Cache-Control "max-age=86400"` and
  `Cache-Tag "html"`; HTML keeps `Cache-Control: no-cache`, `/assets/*` stays immutable.
- Off-provider encrypted dumps to Azure storage in the EU; restore drill (PITR + dump) **before launch**.
- Monitoring: Grafana Cloud free tier alerts from README §Observability; GlitchTip with scrubbing;
  external uptime check + origin-refusal probe.

**Product (order per project ROADMAP; architecture-relevant notes only)**

1. Auction board: lots, bid records, pending queue, timer (server-side deadline), top-bid winner;
   10,000-bid cap in the actor.
2. Normal wheel (weighted; spin decided server-side and recorded in the event). All wheel formats
   are Free.
3. **Twitch channel points via EventSub webhooks** (M3): reward management, inbox, held donations
   when no auction is open, refunds.
4. Moderators: single-use 24 h invite links + import Twitch channel moderators; permission presets,
   action log, undo, rollback; moderator limit checked at acceptance (unlimited via `MAX_MODERATORS` until M9 sets Free 1; m4-design PD-11).
5. Public history `/@handle` and live board `/@handle/live` (projections, cached public API,
   nicknames opt-in, profanity filter, Report link), then the streamer dashboard (Pro).
   **Before M5 ships:** Q9 edge-TTL test and Q11 Russia page-load test.
6. AI checks: eval set (message text only) → model choice (Haiku default) → Pro quota number (Q12)
   → pipeline with caches, quota and manual fallback.
7. **Billing**: Paddle sandbox → webhooks, subscription sync, entitlements wired into the actor and
   command layer, trial (Q13), plan page; then live Paddle account.
8. **Privacy & admin** (before public launch, not after): retention jobs, erasure flow, access
   export, reports queue, admin area with audit log, privacy policy and DPAs signed; lawyer review
   in M8.
9. Then breadth: dropout/battle wheels, verifiable random (Pro), tip services in the settled order
   (StreamElements, Streamlabs, Donation Alerts, Kick, Ko-fi, DonatePay, VK Video Live, rest), Kick
   and VK ID login, linking several logins to one account.

**Exit criteria / triggers to start Stage 2** (any one):

- Sustained > 60 % CPU or > 70 % RAM on the app server during evening peak, or database CPU
  > 60 % at peak.
- Paying customers such that a 30–60 min database restore or an app-server outage during prime time
  is unacceptable (owner's call; likely the first trigger).
- Public live board regularly > 5,000 viewers on one auction and Q9 shows edge caching is not
  effective.
- Socket-based tip services with > 300 connected streamers (reconnect time after an ingest restart
  > 10 min).

## Stage 2 — redundancy, split roles, Valkey

In this order, each step independent:

1. **Database to 2 nodes** (Managed PostgreSQL multi-node plan): automatic failover; route public
   history and dashboard reads to the standby read-only endpoint (`DATABASE_READ_URL`). Resize the
   plan if CPU demands it.
2. **GlitchTip to its own small server** (frees the app server, keeps errors visible when the app
   server is the problem).
3. **Separate `ingest` + `worker` server.** API deploys stop restarting integration listeners.
   Ingest is deployed only when ingest code changes, with listener handoff.
4. **Managed Valkey node** (`REDIS_URL` set): cross-instance pub/sub, shared rate limits, public
   snapshot cache.
5. **2–3 `api` servers** behind UpCloud Managed Load Balancer (or HAProxy on a small server) that
   hashes the auction id for `/ws` and `/api/v1/auctions/{id}/*` — check that the managed LB can
   hash on a path segment; otherwise HAProxy. Internal forwarding to lease owners enabled.
   Cloudflare origin = the load balancer; Authenticated Origin Pulls terminate there or on each
   Caddy.
6. OpenTelemetry tracing across forward hops and jobs (Grafana Cloud Tempo free tier, if series and
   trace volume fit).
7. UpCloud connection pools for the `api` pools once instance count × pool size approaches the
   plan's `max_connections`.

## Stage 3 — high availability and large audiences

- Database: 3-node or larger plan; monthly partitions of `auction_events`; archive raw events of
  auctions ended > 12 months ago to object storage (bid messages are already gone by then).
- `api` autoscaling (VM groups or UpCloud Managed Kubernetes) with the same drain semantics
  (`preStop` hook = drain, `terminationGracePeriodSeconds` ≥ 40).
- Multi-shard ingest with fair-share listener leases; Twitch EventSub **conduit** with webhook
  shards.
- Public live board at large scale: edge caching verified at 1 s (plan upgrade if needed); if
  sub-second public pushes become a product requirement, introduce dedicated fan-out nodes or a
  managed pub/sub service (ADR-0005 alternatives).
- Second UpCloud zone (`fi-hel1` + `fi-hel2`) for app servers if UpCloud's managed DB and LB
  support cross-zone private networking (not verified); a second region only if latency data says
  so — the lease model works across regions but adds latency for remote owners, so pin each
  streamer's auctions to a home region. Nothing in Russia (owner decision).
- Self-run Prometheus/Grafana if the Grafana Cloud free tier is outgrown and paid tiers cost more
  than running it.

## Stage 4 — only if needed

- Dedicated real-time tier (Centrifugo or managed pub/sub) for > 100 k concurrent public sockets.
- Self-hosted or fine-tuned model for enrichment if AI volume makes per-token pricing dominant.
- Read-model store for analytics (ClickHouse) if dashboards outgrow Postgres aggregates.

## Not doing (and why)

- Microservices, Kafka, Kubernetes at Stage 1: no load justifies the operational cost (ADR-0001).
- Sockets for anonymous viewers: cost and DDoS surface (ADR-0005).
- Redis/Valkey as a source of truth: durability (ADR-0006).
- Self-hosted Postgres: replaced by UpCloud Managed PostgreSQL (ADR-0002).
- Russian hosting, Russian edge providers, ruble pricing, `.ru` domain, crypto payments: owner
  decision (ADR-0009, ADR-0012).
- Storing emails, email/password login: owner decision (ADR-0011).
- **Dropped from v1:** video requests, marble auction, lucky-bid wheel, desktop app. Nothing in the
  architecture depends on them; the wheel domain keeps formats pluggable so they can return.
- OBS overlays (fixed decision).
