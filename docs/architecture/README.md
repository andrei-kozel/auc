# auc — Production Architecture

Status: proposed · Date: 2026-11-17 · Revised 2026-11-17 (owner decisions on hosting, billing,
privacy, integrations) · Source of truth for product behaviour: [`SPEC.md`](../../SPEC.md)

## Summary

auc is a global SaaS operated from Sweden, built as a **modular monolith in Go** (one binary, three
roles: `api`, `worker`, `ingest`) backed by **UpCloud Managed PostgreSQL** (Helsinki) as the only
durable store. Every live auction is owned by **exactly one goroutine (an actor) on exactly one
instance**, guarded by a Postgres lease with a fencing epoch; the actor orders all commands
(streamer, moderators, incoming bids, timer ticks), enforces permissions and plan limits, appends
them to an **append-only event log** (which gives undo and roll-back-to-a-point; viewer personal
data is referenced by id, so GDPR erasure never rewrites the log), and publishes the resulting
events. Privileged clients (streamer, moderators) use a **WebSocket** with sequence numbers and
resume; anonymous viewers never hold a socket — the public history (`/@handle`) and live board
(`/@handle/live`) are **pre-serialised JSON snapshots cached by Cloudflare**, so viewer spikes and
most layer-7 floods are absorbed at the edge, and the origin accepts traffic only from Cloudflare.
Integrations (Twitch channel points via EventSub first) run **server-side** and write to an
**idempotent inbox** (unique on `streamer, source, externalId`); AI checks (Claude, message text
only) run as **Postgres-backed jobs** with caches, a monthly per-streamer quota and a hard fallback
to the manual queue. **Paddle** is the merchant of record; its signed webhooks drive subscription
state, and Free/Pro limits are enforced on the server. The MVP is one UpCloud server plus the
managed database behind Cloudflare; the scale-out path adds Managed Valkey pub/sub, more `api`
servers and a database standby in stages (see [`roadmap.md`](roadmap.md)) without changing the
ownership model.

## Component diagram

```mermaid
flowchart LR
  subgraph Clients
    S[Streamer app<br/>Vue SPA, en/ru]
    M[Moderator app<br/>Vue SPA]
    P[Public pages<br/>/@handle, /@handle/live]
    AD[Admin area<br/>internal, own hostname]
  end

  subgraph Edge["Cloudflare (Free/Pro) — ADR-0009"]
    CDN[Static assets<br/>+ cached public JSON<br/>Smart Tiered Cache]
    WAF[WAF / rate rules /<br/>IP allow-lists for webhooks]
  end

  subgraph Origin["UpCloud Helsinki — SDN private network"]
    subgraph App["App server (Stage 1: 1 Cloud Server)"]
      RP[Caddy<br/>TLS, AOP, blue/green]
      subgraph Bin["auc binary (roles)"]
        API[api role<br/>REST + WS gateway<br/>+ webhooks + admin API]
        ACT[Auction engine<br/>1 actor per live auction<br/>permissions + plan limits]
        ING[ingest role<br/>integration listeners]
        WRK[worker role<br/>River jobs: AI, projections,<br/>billing, retention, erasure]
      end
      GT[GlitchTip<br/>self-hosted errors]
    end
    PG[(UpCloud Managed PostgreSQL<br/>events, snapshots, inbox,<br/>read models, jobs, leases,<br/>subscriptions)]
    RD[(Managed Valkey<br/>Stage 2+: pub/sub,<br/>shared rate limits)]
  end

  subgraph External
    TW[Twitch EventSub<br/>webhooks]
    TIP[Tip services, later:<br/>StreamElements, Streamlabs,<br/>Donation Alerts, ...]
    PAD[Paddle<br/>checkout + webhooks]
    LLM[Claude API<br/>message text only]
    CAT[Store / catalogue APIs<br/>Steam, TMDB, MAL, ...]
    GC[Grafana Cloud EU<br/>metrics + alerts]
    BK[(Off-UpCloud<br/>encrypted backups)]
  end

  S & M & AD -- HTTPS + WSS --> WAF --> RP --> API
  P -- HTTPS GET --> CDN -- cache miss --> RP
  S -- Paddle.js checkout --> PAD
  API <--> ACT
  ACT -- append events / snapshots --> PG
  ACT -. Stage 2+: publish .-> RD -.-> API
  TW -- signed webhooks --> WAF
  PAD -- signed webhooks --> WAF
  TIP --> ING
  API -- inbox / billing_events --> PG
  ING -- idempotent insert --> PG
  PG -- inbox / jobs --> WRK
  WRK --> LLM & CAT & PAD
  WRK -- enrichment result --> ACT
  WRK -- projections --> PG
  Bin -- remote_write metrics --> GC
  Bin -- scrubbed errors --> GT
  PG -. nightly pg_dump .-> BK
```

## Components

| Component | Package (proposed) | Responsibility | MVP | Scale-out |
| --- | --- | --- | --- | --- |
| HTTP API | `internal/httpapi` | REST commands, history/dashboard queries, auth, webhooks, health | in-process | N stateless instances |
| WS gateway | `internal/realtime` | Privileged sockets: auth before upgrade, subscribe to an auction, resume by `seq`, back-pressure | in-process | on every `api` instance; cross-instance via Valkey pub/sub |
| Auction engine | `internal/auction` (pure domain) + `internal/auction/engine` (actor, registry, lease, store) | Single writer per live auction; validates permissions and plan entitlements; applies commands; appends events; timer; publishes | in-process | auctions spread across instances by lease; commands forwarded to owner |
| Ingest | `internal/ingest` + `internal/ingest/sources/*` | Webhook receivers (Twitch) and one listener per socket-based integration; idempotent inbox; backfill after gaps | in-process | separate `ingest` role, listeners spread by lease |
| Workers | `internal/jobs` (River) + `internal/enrich` + `internal/projection` | AI checks, catalogue lookups, read-model projections, Twitch refunds, billing sync, retention, erasure, CDN purges | in-process | separate `worker` role, horizontal |
| Read models | `internal/history`, `internal/dashboard` | Public history, popular lots, leaderboards, dashboard aggregates | Postgres tables | + standby read endpoint, materialised aggregates |
| Auth | `internal/auth` | Twitch OIDC login (Kick, VK ID later), sessions, handles, moderator invites & grants | — | — |
| Billing | `internal/billing` (+ `billing/plan`, pure) | Paddle webhook intake, subscription sync, entitlements | — | — |
| Privacy | `internal/privacy` | Retention jobs, erasure, access export, profanity filter, reports | — | — |
| Admin | `internal/admin` | Internal admin API: user lookup, plan/trial overrides, blocking, erasure, reports, audit log | — | — |
| Platform | `internal/platform/{db,redisx,httpx,obs,crypto}` | pgx pool, rate limiter, real-IP, middleware, metrics, token encryption | — | — |

Decisions are recorded as ADRs:

| ADR | Decision |
| --- | --- |
| [0001](adr/0001-modular-monolith-with-roles.md) | One Go binary, modular monolith, roles selected by env |
| [0002](adr/0002-postgresql-system-of-record.md) | PostgreSQL 17 on UpCloud Managed PostgreSQL (Helsinki) is the only durable store; provider PITR + off-provider dumps |
| [0003](adr/0003-single-writer-auction-actor.md) | One actor per live auction, Postgres lease + fencing epoch, commands forwarded to owner |
| [0004](adr/0004-event-log-undo-rollback.md) | Append-only event log, compensating undo, rollback-to-seq, snapshots; no personal data inline |
| [0005](adr/0005-realtime-transport-and-fanout.md) | `coder/websocket` for privileged clients; public live board via Cloudflare-cached HTTP snapshots |
| [0006](adr/0006-redis-deferred-ephemeral-only.md) | Redis/Valkey deferred to Stage 2 and used only for ephemeral data |
| [0007](adr/0007-integration-ingest-inbox.md) | Server-side leased listeners + idempotent inbox + backfill; Twitch EventSub first; held donations |
| [0008](adr/0008-ai-enrichment-pipeline.md) | Claude (Haiku first, eval decides) via official Go SDK; message text only; monthly AI-checked-bid quota |
| [0009](adr/0009-edge-hosting-ddos.md) | Cloudflare edge in front of a locked-down UpCloud Helsinki origin |
| [0010](adr/0010-zero-drop-deployments.md) | Drain-and-handoff deploys; timers stored as deadlines |
| [0011](adr/0011-auth-sessions-permissions.md) | Twitch OIDC (more later), no emails, server-side sessions, single-use 24 h invites, permissions in the actor |
| [0012](adr/0012-billing-paddle-plan-enforcement.md) | Paddle as merchant of record; verified idempotent webhooks; plan limits enforced server-side |
| [0013](adr/0013-personal-data-gdpr.md) | GDPR: minimisation, retention, erasure as pseudonymisation, processor register |

## Data flow

### 1. A command from the streamer or a moderator

```mermaid
sequenceDiagram
  participant C as Client (WS)
  participant G as api: WS gateway
  participant A as Auction actor (owner)
  participant DB as Postgres
  participant F as Fan-out (local hub / Valkey)
  C->>G: {"cmd":"moveBid","bidId":..,"lotId":..,"clientCmdId":"c-17","expectSeq":412}
  G->>G: rate limit (per conn, per user), size limit
  G->>A: mailbox <- command (local) or POST /internal/... to owner
  A->>A: check permission (grant version) + plan entitlements, validate against current state
  A->>DB: INSERT events (seq 413) WHERE lease epoch = mine  (group commit)
  DB-->>A: ok
  A->>A: apply to in-memory state
  A-->>G: ack {clientCmdId, seq:413}
  A->>F: publish event 413 (privileged) + mark public snapshot dirty
  F-->>C: event 413 to every privileged subscriber
```

Rules:
- An event is **persisted before it is acknowledged or broadcast**. A crash loses at most commands
  that were never acknowledged; clients retry them with the same `clientCmdId` (deduplicated by the
  actor for 10 minutes).
- `expectSeq` is optional optimistic concurrency for destructive UI actions (e.g. "delete lot"
  confirmed on a stale screen) — the actor rejects with `conflict` and the current `seq`.
- Clients never compute authoritative state; Pinia applies the server's events in `seq` order and
  re-fetches a snapshot on any gap.
- Limits that span auctions (Free: one live auction) are checked in the command layer inside a
  transaction that locks the streamer row, before the actor starts (ADR-0012).

### 2. A bid arrives (Twitch channel points; tip services follow the same path)

```mermaid
sequenceDiagram
  participant TW as Twitch EventSub
  participant H as api: /webhooks/twitch
  participant DB as Postgres
  participant W as worker (River)
  participant A as Auction actor
  TW->>H: redemption {id, user_id, user_login, user_input, reward cost} + HMAC headers
  H->>H: verify signature + timestamp, dedupe message id
  H->>DB: INSERT participants (upsert) + inbox ... ON CONFLICT (streamer_id, source, external_id) DO NOTHING
  H->>DB: (same tx) bid_texts row + River job inbox.deliver(inbox_id)
  H-->>TW: 2xx
  W->>W: (M6) plan gate, AI identify + score on message text only (quota, cache, timeout)
  W->>A: engine.Deliver(inbox row)
  A->>DB: INSERT BidQueued (+ auto BidMoved / LotAdded) + UPDATE inbox SET state='delivered', consumed_seq (one tx)
```

The inbox row is consumed exactly once because the events and the guarded inbox update
(`state = 'pending'`) are written in one transaction by the fenced owner ([`m3-design.md`](m3-design.md)
§4–§6). If the actor is down, the River job retries; a periodic job re-enqueues pending rows whose
job was lost. With **no live auction**, or beyond the 10,000-per-auction cap, a channel-point
redemption is **refunded at once** (product owner, 2026-11-22; ADR-0007 revised) — nothing is
held for a later auction.

### 3. Public pages

`/@handle` (history) and `/@handle/live` (live board) are SPA routes in their own small chunk; their
data comes from `GET /api/public/s/{handle}/...` endpoints that read **read-model tables** (history)
or the actor's in-memory public snapshot (live), return redacted DTOs (never per-person amounts or
messages; lot totals unless hidden; nicknames only if the streamer opted in; profanity-filtered
unless the streamer switched it off), and carry cache headers designed for Cloudflare: browser
`Cache-Control` plus `Cloudflare-CDN-Cache-Control` (`max-age=60, stale-while-revalidate=600` for
history; `max-age=1` for the live snapshot, rebuilt by the actor at most twice a second). A single
Cache Rule makes `/api/public/*` eligible for caching (JSON is not cached by default). Details and
sources in ADR-0005; the 1 s TTL is still to be tested (Q9). Each public page has a Report link.

### 4. A subscription changes

Paddle.js checkout (SPA) → Paddle → signed webhook to `/webhooks/paddle` (Paddle IPs only) →
verify, insert `billing_events` (dedupe on event id), enqueue, `200` within 5 s → worker fetches
the subscription from Paddle's API, upserts `subscriptions`, recomputes entitlements and sends
`PlanChanged` to the streamer's live actors (ADR-0012).

## Scaling model

| Tier | Unit of scale | How it scales | Hard limit / what breaks first |
| --- | --- | --- | --- |
| Edge | Cloudflare PoPs | provider | Whether a 1 s origin TTL caches on Free/Pro (Q9); 1–2 edge rate rules on Free/Pro |
| `api` | stateless instance | add UpCloud servers behind a load balancer; WS sockets distributed | WS memory (~100 KB/socket incl. proxy, to be measured) |
| Auction engine | live auction | auctions spread across instances by lease; a single auction is single-threaded | One auction ≈ thousands of commands/s — far above any real auction; 10,000-bid cap bounds state |
| Ingest | integration connection | webhooks are stateless (Twitch); socket listeners spread by lease | Twitch EventSub subscription limits at launch; **provider rate limits** once socket-based tip services ship (Donation Alerts: 60 req/min per application) |
| Workers | job | add workers; per-queue concurrency | AI provider rate limits; global AI spend cap |
| Postgres | one managed primary | larger plan first; 2-node plan → standby read endpoint; partition `auction_events` by month | Plan's `max_connections`; analytical dashboard queries → precomputed aggregates |
| Valkey (Stage 2+) | one managed node | pub/sub + counters only; losing it degrades, never corrupts | Single-node pub/sub bandwidth (far above needs) |

Numbers and sizing are in [`capacity.md`](capacity.md).

## Concurrency model in Go (engine)

- `engine.Registry` maps `auctionID → *Actor`. `Registry.Get(ctx, id)` returns the local actor,
  loading it (acquire lease → load latest snapshot → replay events after it) or
  returns `ErrNotOwner{owner}` so the caller forwards.
- `Actor` = one goroutine + bounded mailbox (`chan envelope`, cap 256). Each envelope carries the
  command, the actor identity (user id, role, grant version), `clientCmdId` and a reply channel.
  Senders use `select` with the request context: a full mailbox returns `busy` (HTTP 503 /
  WS `retry`) for interactive commands; inbox delivery never blocks a request because the inbox is
  durable and simply re-delivered.
- The loop drains up to 64 envelopes or 5 ms per batch, validates and applies them in memory to a
  scratch copy, writes all resulting events in **one** transaction (group commit), then acks and
  publishes. On a write failure the scratch copy is discarded and every command in the batch gets
  an error.
- The domain package `internal/auction` is **pure**: `Apply(state, event) state` and
  `Decide(state, cmd, entitlements) ([]Event, error)`. No I/O, no clocks (time is passed in). Undo,
  rollback, replay and tests all use the same functions.
- Timer: state holds `endsAt` (wall-clock deadline, UTC) or `remaining` when paused; the actor
  arms a `time.Timer` for `endsAt` and emits `TimerEnded` itself. Clients render from `endsAt`
  plus a server-time offset measured on connect.
- Idle actors (no command for 30 min and timer not running) write a snapshot, release the lease
  and exit. Memory therefore follows *live* auctions, not all auctions.

## Failure modes

| Failure | Effect | Mitigation |
| --- | --- | --- |
| Owner instance crashes | Its auctions stop for ≤ lease TTL (10 s) | Lease expires; next command or inbox row on any instance reacquires with a higher epoch and replays; clients reconnect with backoff + jitter and resume by `seq` |
| Split brain (old owner paused by GC/VM, still alive) | Two writers | Fencing: every event insert is conditional on `auction_leases.epoch = my_epoch`; the stale owner's write fails and it shuts its actor down |
| Managed Postgres unavailable (failover, maintenance, outage) | No writes; actors cannot ack | Actors reject commands (`unavailable`) and retry the batch; pgx pool reconnects to the same hostname (UpCloud moves it to the new primary on multi-node plans); webhook receivers return 5xx so Twitch/Paddle retry; listeners buffer briefly then rely on provider backfill (ADR-0007); public pages served stale from Cloudflare. Single-node Stage 1: restore via PITR to a new service (RTO ≈ 30–60 min) |
| Valkey down (Stage 2+) | Cross-instance fan-out stops | Clients detect missing heartbeats/`seq` gaps and poll `/events?after=`; rate limiting falls back to per-instance limits |
| Integration provider down / token revoked | No bids from that source | Listener backs off (exponential, capped 5 min), surfaces status to the streamer's UI, backfills on recovery |
| AI provider slow / down / quota used up | No auto-scoring | Circuit breaker; bids go to the manual queue after the per-bid deadline; never lost |
| Paddle down or webhooks failing | Upgrades not reflected | Paddle retries for ~2 days; nightly reconciliation; "refresh subscription" button; existing entitlements unchanged, live auctions unaffected |
| WS client too slow | Unbounded memory | Per-connection send queue (64 messages); overflow → close with 4008 "resync"; client reloads snapshot |
| Viewer spike / L7 flood on public pages | Origin overload | Cloudflare caching + Smart Tiered Cache, edge rate rules, origin only reachable from Cloudflare, per-route concurrency limits with `503 + Retry-After`, `stale-if-error` |
| Cloudflare throttled by Russian ISPs | Slow/broken loads for users in Russia | Accepted risk; small public bundles; test before M5 (Q11) |
| Bad deploy | Errors | Blue/green on one server; actors hand off cleanly; roll back by switching proxy upstream (ADR-0010) |
| Data loss / operator error | — | Provider PITR (15 days) + nightly encrypted `pg_dump` off UpCloud, quarterly restore drill (`security.md` §Backups) |

## Observability

- **Metrics**: Prometheus format from the binary on an internal port (`METRICS_ADDR`, never through
  the edge), shipped to **Grafana Cloud free tier (EU region)** by Grafana Alloy (or Prometheus
  agent) with `remote_write`. The free tier is limited to **10k active series and 14 days
  retention** ([pricing](https://grafana.com/pricing/)), so labels are bounded: no per-streamer,
  per-auction, per-user or per-IP labels — per-streamer figures (AI usage, bids) live in Postgres
  and the admin area. Budget ≈ 1,500 series at Stage 1 (Go runtime, HTTP by route class, WS, actor,
  ingest by provider, River by queue, AI, Postgres pool); a CI check counts series from a test
  scrape. Move to self-run Prometheus/Grafana only if the free tier is outgrown.
  Series: WS sockets (by kind), accept rate, send-queue overflows; actors live, mailbox depth p99,
  batch size, event commit latency; lease acquisitions/losses; inbox lag (oldest unconsumed row
  age), ingest connections by state, provider errors/429s; River queue depth & job latency per
  queue; AI calls, tokens, cost, cache hit ratio, quota rejections; Paddle webhook verify failures,
  billing sync drift; HTTP rate-limit rejections by rule; Postgres pool saturation; retention/erasure
  job counts.
- **Errors**: self-hosted **GlitchTip** (Sentry-protocol; the Go and Vue Sentry SDKs work against
  it) on the app server at Stage 1, own Postgres database on the managed instance (separate DB and
  role; whether the GlitchTip version needs its own Redis/Valkey container is not checked) — moved
  to its own small server at Stage 2. Scrubbing in the SDK `BeforeSend`: drop request
  bodies, cookies, headers, query strings and IPs; user = internal id; nicknames/messages never
  attached. GlitchTip sends no alerts by email (we have none to send to) — alerts go to the same
  channel as Grafana's (open question: which channel; a Telegram/Discord webhook is the usual
  choice for one operator).
- **Logs**: `log/slog` JSON (already in the scaffold) with `request_id`, `auction_id`,
  `streamer_id`, `instance_id`, `role`; IPs truncated at write time; 14-day local rotation; never
  tokens, invite tokens, bid messages or nicknames at info level (ADR-0013).
- **Tracing**: OpenTelemetry later (Stage 2); until then `request_id`/`clientCmdId` correlation.
- **Alerts** (MVP set, in Grafana Cloud): inbox lag > 30 s; any listener in `error` > 5 min for
  > 5 % of streamers; event commit p99 > 200 ms; lease churn; 5xx > 1 %; app server disk > 80 %;
  database storage > 80 %; off-provider backup age > 26 h; AI spend > daily global cap × 0.8;
  Paddle signature failures; billing jobs discarded; retention job not run in 26 h.
- External uptime check on `/healthz` through Cloudflare (Grafana Cloud synthetic checks or any
  external checker), plus a probe that the origin IP **refuses** direct connections.

## Review of the existing scaffold

> **Status (2026-11-21, M0-04):** applied. Items 1–9 and 11 are in the code; what is
> deliberately left for later and where it lands:
>
> | Left out | Lands in |
> | --- | --- |
> | Auction engine: actor, registry, leases, snapshots, owner forwarding, WS snapshot/resume by `seq` (the pure domain package exists) | M1-01…M1-04 |
> | `/admin/api` on its own hostname, separate admin Vite entry | M5-08 |
> | Public routes `/@handle`, `/@handle/live` in the SPA (the `/api/public/s/{handle}` endpoint exists) | M5-01, M5-02 |
> | GlitchTip (compose profile, Go/Vue SDKs with scrubbing) | M8-04 |
> | `deploy/compose.prod.yml`, image push to GHCR, deploy job | Stage 1 deploy (`roadmap.md`) |
> | `make loadtest`, `make dev-scale` (Redis + two `api` instances) | M8-01, Stage 2 |
> | Paddle, Anthropic, Cloudflare and tip-service settings | their milestones (listed in `.env.example`) |
>
> Differences from the text below: TypeScript types are generated with **tygo** from
> `internal/httpapi/dto` and `internal/realtime/protocol.go` (CI fails if stale); `ENCRYPTION_KEY`
> holds a key ring (`kid:base64[,kid:base64…]`); PKCE is switchable (`TWITCH_PKCE`) because
> Twitch does not document PKCE support. A real Twitch login with PKCE on succeeded on
> 2026-11-21 (Twitch may also just ignore the parameters; it does not say).

What is good and stays: Go stdlib `net/http` with method patterns, `slog` JSON, graceful shutdown
skeleton, `ReadHeaderTimeout`/`MaxHeaderBytes`, distroless non-root image, feature-folder layout in
the frontend, `int64` points, bids as records.

Concrete changes (in order of importance; nobody should start the engine before 1–4):

1. **`internal/auction`** — keep `model.go` as the *domain state*, and add `command.go`,
   `event.go` (typed events with `Seq`, `At`, `Actor`, `Touches []EntityRef`, `Before/After`),
   `decide.go`, `apply.go`, `undo.go`, `wheel.go` (pure). Add to the model: `Auction` (id, streamer,
   type, status, settings snapshot, timer `{state, endsAt, remainingMs}`, `NextLotNumber`,
   `Pending []Bid`, `BidCount`), lot fields `Pinned`, `LockedPercent *float64`, bid fields
   `InboxID`, `ParticipantID` (**replacing the inline nickname/message in events and snapshots**,
   ADR-0004/0013), `SplitGroupID`, `Enrichment *Enrichment`. Cache lot totals in the actor's state
   instead of recomputing `Total()` per read; keep `Total()` for tests/invariants.
   `Decide` takes an `Entitlements` value (ADR-0012). Generate IDs server-side (UUIDv7; sortable,
   no coordination).
   Do **not** serialise domain types to clients directly: add `internal/httpapi/dto` with
   *privileged* and *public* DTOs (public strips per-person `amount`, `title`, `originalAmount`,
   `currency`, `externalId`, message; nicknames only when the streamer opted in) — a leaked field
   here is a privacy bug.
2. **`internal/ws/hub.go`** — replace with `internal/realtime` (`hub.go`, `conn.go`,
   `protocol.go`): `coder/websocket`, an exact `Origin` match against `ALLOWED_ORIGINS` (full
   scheme://host) *before* auth and `Accept`, then auth from session cookie, `conn.SetReadLimit(16<<10)`, one writer goroutine per socket fed by a
   bounded queue, ping every 25 s, resume protocol `{"type":"subscribe","auctionId":..,"afterSeq":N}`.
3. **`cmd/api/main.go`** —
   - `http.Server.Shutdown` "does not attempt to close nor wait for hijacked connections such as
     WebSockets" ([net/http docs](https://pkg.go.dev/net/http#Server.Shutdown)); register
     `srv.RegisterOnShutdown(hub.Drain)` and implement the ordered drain from ADR-0010
     (readyz → 503, stop ingest + release leases, stop actors with snapshot + lease release, close
     sockets with 1012 *Service Restart*, then close the pool).
   - `ReadTimeout`/`WriteTimeout` of 15 s are set on the connection before a WebSocket upgrade;
     the WS handler must clear them (`http.NewResponseController(w).SetReadDeadline(time.Time{})`
     and `SetWriteDeadline(time.Time{})`) before `Accept`, and rely on per-message deadlines
     instead. Verify with a test that a socket survives > 15 s idle.
   - Read `ROLES` and start only the enabled subsystems; expose metrics on `METRICS_ADDR`
     (internal) instead of the public mux.
   - Add an `admin grant <user>` CLI subcommand (the only way to create an admin).
4. **`internal/config`** — add `ENV` (`dev|prod`; in `prod` refuse to start with default DSNs, a
   missing `ENCRYPTION_KEY` or Paddle sandbox keys), `ROLES` (default `api,worker,ingest`),
   `INSTANCE_ID` (default hostname), `PUBLIC_BASE_URL`, `ADMIN_BASE_URL`, `ALLOWED_ORIGINS`,
   `TRUSTED_PROXY_CIDRS` (Cloudflare ranges) + `CLIENT_IP_HEADER` (`CF-Connecting-IP`; ignored
   unless the peer is trusted), `METRICS_ADDR`, `DATABASE_URL` (managed instance, `sslmode=verify-full`
   with the provider CA), `ENCRYPTION_KEY` (base64 32 bytes, with key id for rotation),
   `TWITCH_CLIENT_ID/SECRET`, `TWITCH_EVENTSUB_SECRET`, `PADDLE_ENV`, `PADDLE_API_KEY`,
   `PADDLE_WEBHOOK_SECRET`, `PADDLE_PRICE_MONTHLY/YEARLY`, `ANTHROPIC_API_KEY`, `AI_MODEL`
   (default Haiku), `AI_GLOBAL_DAILY_CAP_USD`, `AI_PRO_MONTHLY_QUOTA`, `CLOUDFLARE_API_TOKEN` +
   `CLOUDFLARE_ZONE_ID` (purge only), `GLITCHTIP_DSN`, `WS_MAX_CONNS`, `WS_MAX_PER_IP`. Tip-service
   secrets (`DONATIONALERTS_*`, …) arrive with their adapters. Make `REDIS_URL` optional: empty
   means in-process hub and limiter (MVP).
5. **`internal/httpapi/router.go`** — route groups `/api/public/s/{handle}/*` (anonymous,
   cacheable, strict limits, never `Set-Cookie`), `/api/v1/*` (session), `/ws`,
   `/webhooks/{twitch,paddle}` (signature-verified, no cookies, raw body), `/admin/api/*` (only on
   `ADMIN_BASE_URL` host, admin role, audited), `/internal/*` (owner forwarding; private network
   only, shared-secret header), plus middleware chain: recover → request id → real IP → access log
   (Info, sampled for public, IP truncated, invite tokens redacted) → rate limit →
   `http.MaxBytesReader` (64 KB default) → handler. `/readyz` must check the pool and report
   `draining`.
6. **New packages** — `internal/platform/db` (pgx v5 pool, `statement_timeout` per role:
   2 s for public queries), `internal/migrations` (embedded SQL run by `goose` on start in MVP, a
   separate `migrate` command later), `internal/jobs` (River), `internal/ingest`, `internal/enrich`,
   `internal/projection`, `internal/auth`, `internal/billing`, `internal/privacy`, `internal/admin`.
   Dependencies to add: `github.com/jackc/pgx/v5`, `github.com/riverqueue/river` (+ `riverpgxv5`),
   `github.com/coder/websocket`, `github.com/pressly/goose/v3`, `golang.org/x/oauth2`,
   `golang.org/x/time/rate`, `github.com/prometheus/client_golang`,
   `github.com/anthropics/anthropic-sdk-go`, `github.com/getsentry/sentry-go` (GlitchTip),
   `github.com/PaddleHQ/paddle-go-sdk` (or hand-rolled verifier), and in Stage 2
   `github.com/redis/go-redis/v9`.
7. **`backend/Dockerfile`** — `COPY go.mod go.sum ./` once dependencies exist; pin the builder
   and distroless images by digest; inject version via `-ldflags "-X main.version=..."` and expose
   it on `/healthz` (needed to verify blue/green switches).
8. **`docker-compose.yml`** (local dev) — keep Postgres 17 for development (same major as the
   managed service), add a healthcheck and `command: postgres -c max_connections=100`; move `redis`
   under `profiles: ["scale"]` (ADR-0006); add a `glitchtip` profile. Add
   `deploy/compose.prod.yml` with Caddy + `api-blue` / `api-green` + GlitchTip + Alloy +
   `backup` (nightly `pg_dump` | `age` | upload) — **no Postgres container in production**
   (ADR-0002) — see `roadmap.md`.
9. **Frontend** — `src/shared/api/ws.ts`: one socket per tab, exponential backoff with full jitter
   (0.5 s → 30 s), resume with `afterSeq`, server-time offset, handles close codes 1012 (reconnect
   soon), 4008 (resync), 4401 (re-login), 4403 (permission revoked). `features/auction/store.ts`
   applies events strictly in `seq` order and refetches the snapshot on a gap. Public routes
   `/@:handle` and `/@:handle/live` lazy-loaded in their own small chunk (matters for Russian
   users, ADR-0009), never open a socket, include the Report link. Add `features/billing`
   (Paddle.js loaded only on the plan page), `features/invite` (`/invite/:token`), handle picker in
   onboarding, `vue-i18n` with `en` and `ru` from day one, and a separate `admin` entry point
   (own Vite input, served only on the admin host, never linked from the app). Remove the
   `stores/counter.ts` sample. Replace the hand-mirrored `types.ts` with types generated from an
   OpenAPI document produced by the backend (or `tygo` from Go DTOs) so public/privileged DTOs
   cannot drift.
10. **`Makefile`** — add `migrate`, `loadtest` (k6 or a small Go client) and `dev-scale`
    (compose profile with Redis and two `api` instances) targets.
11. **CI (GitHub Actions, private repo)** — `go test -race`, `go vet`, `govulncheck`, frontend
    lint/type-check/tests, image build and push to a private registry (GHCR), deploy job over SSH
    via WireGuard or a self-hosted runner on the private network (no public SSH on the origin).
    Secrets in GitHub environments with required reviewers for `production`.

## Open questions

Resolved by the owner on 2026-11-17 and removed from this list: Q1 (public live board ships),
Q2 (global audience, Cloudflare + UpCloud Helsinki), Q3 (Claude, Haiku first, eval decides,
quota by count), Q4 (donations held for the next auction by default), Q5 (retention and erasure,
ADR-0013).

Product / owner decisions:

- **Q6. Public API tokens** (SPEC "Public API"): offered or not, and on which plan? If yes they get
  their own rate tier.
- **Q12. Pro monthly AI-checked-bid quota and the trial allowance** — set after the eval
  (ADR-0008 §6). Constraint: quota × cost per uncached bid must stay well below €4 minus Paddle's
  fee.
- **Q13. Trial and downgrade semantics** — app-side trial without card (proposed) or Paddle-managed
  trial; on downgrade, which moderator/integration stays active, and whether a Free account with
  two live auctions (started while Pro) keeps both until they end (proposed: yes, ADR-0012 §6).
  Since M4 (m4-design §2.1, 2026-12-08) grants are `pending` or `active` and only active ones count
  toward the limit; the limit comes from config `MAX_MODERATORS` (unlimited) until M9. M9 adds a
  `suspended` status for grants over the limit after a downgrade; which ones stay active is still
  this question.
- **Q14. Bids beyond the 10,000-per-auction cap** — decided for channel points (2026-11-22, m3-design
  §11): refunded at once. Money donations: decided with the first tip service.
- **Q15. Verifying erasure requests for free-text donor names** (tip services let anyone type any
  name). Twitch-sourced identities can prove themselves by Twitch login; for the rest, who decides
  and on what evidence? Lawyer input in M8.
- **Q16. Held donations' lifetime** — moot for channel points (nothing is held; refunded at once,
  m3-design §11). Revisit only if money donations are held when the first tip service ships.
- **Q17. Handle changes** — allowed? How often? Redirect from the old handle and how long the old
  one stays reserved (proposed 90 days).
- **Q18. Lot totals on public history** — the live board shows totals unless hidden; does the same
  setting and default apply to history pages?
- **Q19. Admin access path** — proposed: separate hostname behind Cloudflare Access (one-time PIN to
  the admin's own address, held by Cloudflare, not us) plus the admin role; alternative WireGuard
  only. Twitch-only login means we cannot enforce 2FA ourselves.
- **Q20. Alert channel** for Grafana and GlitchTip with no email (Telegram/Discord webhook, phone
  push via Grafana OnCall/IRM free tier?).
- **Q21. Off-UpCloud backup destination** (EU object storage with object lock/versioning; needs its
  own DPA, which is not in the settled list).
- **Q22. Cloudflare Free or Pro at public launch** — recommendation Pro (skippable bot rules,
  managed WAF rules, 2 rate rules with 1-minute windows); Free is fine for a closed beta if Bot
  Fight Mode stays off.

Technical, to verify early:

- **Q7. Donation Alerts limits** (now relevant only when the DA adapter is built): is
  `POST /api/v1/centrifuge/subscribe` counted against the 60 requests/minute per application limit
  ([API docs](https://www.donationalerts.com/apidoc))? If yes, reconnecting 2,000 listeners takes
  > 30 min — see ADR-0007; ask DA for a raised limit before that adapter ships.
- **Q8. Catalogue sources**: IMDb has no free public API; Kinopoisk and HowLongToBeat have only
  unofficial ones. Choose sources with acceptable terms (e.g. TMDB with IMDb ids, Steam store API,
  MAL/Shikimori APIs) — legal/terms review needed.
- **Q9. Does a 1-second edge TTL work on Cloudflare Free/Pro?** Proposed setting (ADR-0005): one
  Cache Rule marking `/api/public/*` eligible with "use origin cache-control", and the TTL from
  `Cloudflare-CDN-Cache-Control: max-age=1` — not an Edge TTL override (plan minimum 2 h Free /
  1 h Pro). Test before M5 ships: poll the live endpoint from two regions at 10 req/s for 5 min;
  pass if `CF-Cache-Status: HIT` ≥ 90 %, `Age` ≤ 2 s and origin sees ≤ ~2 req/s for that URL.
  Fallback: 5 s TTL/poll for big auctions, Cache Response Rules, or Business plan.
- **Q10. WebSocket memory per connection** through Caddy + Go — measure with a load test before
  committing to the numbers in `capacity.md`.
- **Q11. Page load from Russia through Cloudflare** (accepted risk): measure `/@handle` and
  `/@handle/live` from Russian vantage points (e.g. RIPE Atlas probes or a paid checker with RU
  nodes) on at least two ISPs before M5 ships; record time-to-interactive and whether responses
  > 16 KB stall. Outcome informs bundle budgets, not the provider choice.
- **Q23. UpCloud facts not confirmed by docs**: PostgreSQL 17 offered in the chosen Helsinki zone,
  `pg_trgm` allowed, `max_connections` of the Stage 1 plan, failover time on 2-node plans, Managed
  Valkey in Helsinki.
