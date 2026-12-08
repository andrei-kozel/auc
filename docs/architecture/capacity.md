# Capacity plan

All numbers are **planning assumptions**, not measurements. Each one marked *(measure)* must be
replaced by a load-test result before the stage it belongs to goes live. The goal is to know what
breaks first and to have the next step ready before it does.

Revised 2026-11-17: Stage 1 now runs on one UpCloud Cloud Server plus UpCloud Managed PostgreSQL
in Helsinki behind Cloudflare; Twitch channel points (webhooks) is the launch integration, so the
Donation Alerts rate limit is no longer the first wall; the public live board ships; AI is a Pro
feature with a monthly quota.

## Load assumptions

| Quantity | Stage 1 (MVP, one app server) | Stage 2 | Stage 3 | Notes |
| --- | --- | --- | --- | --- |
| Registered streamers | 2,000 | 10,000 | 50,000 | |
| Pro (incl. trial) share | 10 % | 15 % | 20 % | drives AI volume; guess until there is data |
| Concurrent **live** auctions (evening peak) | 300 | 1,500 | 5,000 | ~15 % of active streamers live at peak |
| Privileged WebSockets (streamer + mods + dashboard tabs) | 1,000 | 5,000 | 15,000 | ≈ 3 per live auction, rounded up; designed for up to 20 per auction (streamer + moderators, each ≤ 10 sockets per account) since M4 ([m4-design](m4-design.md)) |
| Twitch EventSub subscriptions (webhook) | 8,000 | 40,000 | 200,000 | 4 per connected streamer (redemption add + update, our rewards' update + remove) + 1 app-wide `user.authorization.revoke`; all free (user-authorised); no sockets ([m3-design](m3-design.md) §5.3) |
| Socket-based tip-service listeners | 0 at launch → 500 | 5,000 | 30,000 | arrive with StreamElements/Streamlabs/DA adapters (later milestones) |
| Bids/s, sustained peak (all auctions) | 15 | 75 | 250 | 1 bid per 20 s per live auction |
| **Big-streamer spike**: bids/s into one auction | 200 for 60 s | 200 | 500 | channel-point spam after "last 30 seconds!"; capped at 10,000 bids per auction |
| Events written/s at peak | 50 (spike 450) | 250 | 800 (spike 1,500) | ≈ 2 events per bid + commands |
| Public live board viewers, total | 5,000 | 50,000 | 500,000 | ships at `/@handle/live` |
| Public live board viewers on **one** auction | 5,000 | 20,000 | 50,000 | 100 k-viewer stream, 5–20 % open the page |
| Public history requests/s (avg / spike) | 20 / 1,000 | 100 / 5,000 | 500 / 20,000 | spike = link posted in a big chat |
| AI-eligible bids/s (Pro streamers' bids) | 1.5 | 10 | 50 | ~ Pro share × bids/s, ×1.2 for re-runs |

## Per-tier sizing

### WebSockets (privileged)

- Memory per socket (Go: 2 goroutines with small stacks, read/write buffers, 64-frame queue
  pointers; Caddy proxy buffers): planning figure **100 KB** *(measure)*.
  1,000 sockets ≈ 100 MB; 15,000 ≈ 1.5 GB across all `api` instances.
- Per-instance ceiling `WS_MAX_CONNS` = 20,000 (≈ 2 GB) with an accept rate limit of 200/s per
  instance so a reconnect wave after a deploy is spread over ~5 s at Stage 2 sizes.
- Broadcast cost: an event is serialised once (~300–500 B) and the same buffer is written to each
  subscriber. Worst case big spike: 200 bids/s × 2 events × 10 subscribers × 500 B ≈ 2 MB/s —
  trivial for the server; the **client** is the bottleneck. Above 50 events/s per auction the
  gateway switches that auction to `batch` frames every 100 ms, and the Pinia store applies a batch
  per animation frame (SPEC already disables animations above 100 lots).
- All sockets pass through Cloudflare, which closes idle WebSockets and may restart edge servers
  ([docs](https://developers.cloudflare.com/network/websockets/)); pings every 25 s and resume
  make this invisible.

### Public live board

- Snapshot: 500 lots × ~80 B (name, total unless hidden, chance, optional nickname count/top
  nicknames when opted in) ≈ 40 KB JSON, ≈ 8 KB brotli *(measure)*. Rebuilt at most every 500 ms
  when dirty.
- 20,000 viewers polling every 2 s = **10,000 req/s** for one URL.
  - **With edge caching (`max-age=1`) and Smart Tiered Cache:** misses funnel through one upper-tier
    data centre ([tiered cache](https://developers.cloudflare.com/cache/how-to/tiered-cache/)), so the
    origin sees on the order of 1–2 req/s per live URL. Negligible.
  - **Without edge caching:** 10,000 req/s × 8 KB ≈ 80 MB/s ≈ 640 Mbit/s from one origin —
    saturates the app server's network together with other traffic; CPU ≈ 2–4 cores behind Caddy
    *(measure)*. Mitigations in order: fix caching (Q9), raise the poll interval and `max-age` for
    that auction (5 s), cap anonymous concurrency per auction and serve stale.
- This is why public viewers do not get sockets (ADR-0005).

### Auction engine

- One actor per live auction; memory per actor ≈ state (≤ 10,000 bids by the abuse cap × ~200 B ≈
  2 MB worst case; typical 50–200 KB) + 1,000-event tail (~400 KB) + participant names. 300 actors
  ≈ 150 MB typical.
- Throughput per actor: bounded by the group commit (one transaction per ≤ 64 commands or 5 ms).
  With the database on the private network instead of the same box, commit latency is expected at
  ~2–4 ms *(measure)* ⇒ still well over a thousand commands/s per actor. The 500 bids/s spike uses
  < 50 % of that; group commit is what keeps it there.
- Load time on failover/deploy: snapshot (≤ 2 MB JSON) + ≤ 200 events ⇒ ≤ 100 ms over the network
  *(measure)*.
- Two audiences since M4 (amounts masked for moderators without *View amounts*): a commit batch
  is serialised at most twice, the masked copy only when such a moderator is subscribed.
- **Rollback (M4)** is the most expensive single operation. Preparing `state(N)` reads the log
  from the nearest snapshot ≤ N, or from seq 1: worst case at the 10,000-bid cap ≈ 50,000 events ×
  ~1 KB ≈ 50 MB read and decoded, 0.5–2 s, ~15 MB of states in memory *(measure: m4-design §10.2
  benchmark, budget p99 < 3 s, heap < 200 MB)*. It runs outside the actor (the auction keeps
  serving), at most 1 per auction and 2 per instance at a time, rate-limited per user. The
  resulting `RolledBack` event is ≤ ~6 MB (full before and after of changed lots), takes a heavy
  token and reaches clients as one `reset`. Next step if the budget is missed: keep a snapshot
  every 2,000 events while an auction is live (pruned at end).

### Postgres (UpCloud Managed)

- Stage 1 plan: Standard, 1 node, 2 vCPU / 8 GiB, 15-day PITR
  ([plans](https://upcloud.com/docs/products/managed-postgresql/configurations/)). Writes at Stage 1
  peak ≈ 450 small rows/s in batched transactions + inbox + jobs — small for this size *(measure)*.
- Writes at Stage 3 peak ≈ 1,500 events/s + inbox + jobs ≈ a few thousand rows/s: an 8 vCPU class
  primary.
- Storage growth: ~500 B per event incl. indexes; Stage 1 ≈ 3 M events/month ≈ 1.5 GB/month, plus
  `bid_texts` (≈ 150 B × bids, deleted after 12 months, so it plateaus); Stage 3 ≈ 25 GB/month →
  monthly partitions, snapshot pruning, archiving raw events of auctions ended > 12 months ago
  (read models keep the history). Start with 50–100 GiB storage; alert at 80 %.
- Read pressure: public history and dashboards read **projection tables** with covering indexes;
  heavy aggregates (leaderboards, heatmaps, popular lots) are precomputed by workers when an
  auction ends and on a nightly job, so a request is an indexed read.
- Connections: pools per role (api 30, worker 15, ingest 10) + GlitchTip 10 + admin headroom must
  fit under the plan's `max_connections` (**not verified**, Q23). Beyond that: UpCloud connection
  pools for `api` ([guide](https://upcloud.com/docs/guides/postgresql-connection-pool-api/)); River
  keeps a direct session connection for LISTEN/NOTIFY.

### Ingest

- **Twitch EventSub webhooks (launch):** one HTTPS request per redemption through Cloudflare;
  the 500 bids/s spike = 500 small POSTs/s — verification + one insert transaction each, cheap.
  Edge rate rules must exclude `/webhooks/*`. Subscription creation is rate-limited by Twitch's
  API limits and a cost budget per application; "there is no cost for subscriptions that require a
  user to authorize your application", and at most 3 subscriptions may share the same type and
  condition ([EventSub](https://dev.twitch.tv/docs/eventsub/manage-subscriptions/)) — channel-points
  subscriptions are of that kind, so the cost budget should not bind. Conduits (up to 20,000 shards) are the Stage 3
  shape ([conduits](https://dev.twitch.tv/docs/eventsub/handling-conduit-events/)).
- **Socket-based tip services (later):** one outbound socket per connected streamer; ~50 KB each.
  Donation Alerts allows 60 API requests/min per application; a cold reconnect costs 1–3 requests
  (socket token, possibly channel subscribe, backfill), so **2,000 DA listeners ≈ 33–100 minutes**
  to reconnect. When the DA adapter ships: ingest as a separate, rarely restarted process, cached
  socket tokens if long-lived *(verify)*, reconnect priority for live auctions, a quota increase
  from DA (Q7). Each other adapter's limits are catalogued when it is built.

### Workers / AI

- 1.5 AI-eligible bids/s with 60–80 % cache hits ⇒ < 1 LLM call/s at Stage 1, 10–20/s at Stage 3.
  Check the Anthropic rate-limit tier (requests and tokens per minute) before Stage 2.
- Cost envelope: quota × uncached cost per bid per Pro streamer (ADR-0008 §6); the global daily cap
  bounds a bug or abuse at a fixed sum.
- River throughput is far above these numbers; worker concurrency 16 per process for `enrich`
  (I/O-bound), 4 for `projection`, 2 for `billing`, 1 for `privacy` (erasure/retention).

### Edge

- Static assets and cached public JSON: Cloudflare absorbs spikes; origin budget for uncached public
  API ≈ 500 req/s per `api` instance with `statement_timeout=2s` and a concurrency limit of 64
  in-flight public DB queries per instance (`503 + Retry-After` beyond, served stale by the edge
  where `stale-if-error` applies).
- Edge rate limiting is coarse on Free/Pro (1 or 2 rules,
  [limits](https://developers.cloudflare.com/waf/rate-limiting-rules/)); fine-grained limits are in
  the app and cost origin CPU under attack — another reason caching must work.

### Observability budget

- Grafana Cloud free tier: 10k active series, 14-day retention ([pricing](https://grafana.com/pricing/)).
  Planned ≈ 1,500 series at Stage 1, ≈ 3,000 at Stage 2 (more instances × same metrics). No
  high-cardinality labels. Outgrowing it means a paid tier or self-run Prometheus/Grafana.

## Hardware per stage (UpCloud Helsinki)

| Stage | App tier | Postgres | Valkey | Other | Expected headroom |
| --- | --- | --- | --- | --- | --- |
| 1 | 1 Cloud Server, 4 vCPU / 8 GB, same zone as the DB, SDN private network — Caddy + api(blue/green, all roles) + GlitchTip + Alloy + backup job | Managed, Standard 1 node, 2 vCPU / 8 GiB, 15-day PITR | none | Cloudflare Free/Pro; off-provider backup bucket | ~3–5× the Stage 1 assumptions *(measure)* |
| 2 | 2–3 `api` servers (4 vCPU / 8 GB) behind UpCloud Managed Load Balancer (or HAProxy on a small server) with auction-id hashing; 1 `ingest+worker` server; GlitchTip on its own small server | Managed, **2 nodes** (automatic failover, standby read endpoint), 4–8 vCPU | Managed Valkey, 1 small node | | |
| 3 | 4–10 `api`, 2–3 `ingest`, 2–4 `worker` (VM groups or UpCloud Managed Kubernetes) | Managed, 2–3 nodes, larger plan, partitioned events | small primary + replica | | |

Plan names, prices, Managed Load Balancer features (hashing by path) and Managed Valkey availability
in Helsinki are **not verified** here; check in the UpCloud control panel when each stage starts.

## What breaks first (in order) and the next step

1. **Public live board without effective Cloudflare caching** — one big streamer posting the link
   (~5–10 k viewers) saturates the single app server's bandwidth/CPU. Next step: verify the 1 s TTL
   (Q9) before M5; fallback to 5 s for big auctions; Business plan only if needed.
2. **Single app server** — CPU contention during a big-streamer spike (WS + actors + public misses +
   GlitchTip on one box), and it is a single point of failure: UpCloud host maintenance or a crash
   stops every live auction until it is back. Next step: Stage 2 (second `api` server + load
   balancer + Valkey); move GlitchTip off the box first because it is the cheapest win.
3. **Managed Postgres plan size and connections** — 2 vCPU is smaller than the previous "same box"
   design; dashboard projections and nightly aggregates compete with the event write path, and the
   plan's `max_connections` caps pool sizes. Next step: precomputed aggregates, resize the plan,
   then the 2-node plan with reads on the standby endpoint.
4. **Single-node database RTO** — not a throughput limit, but once paying customers depend on it,
   30–60 minutes of PITR restore is the biggest availability risk. Next step: 2-node plan.
5. **AI provider rate limits / cost per Pro streamer** — caches, batch re-scoring, tier increase,
   model per eval, quota size.
6. **Socket-based tip-service provider limits** (Donation Alerts 60 req/min per application) —
   only once those adapters ship; separate ingest process, quota increase, reconnect priority.
7. **Grafana Cloud free-tier series limit** — operational, not user-facing; keep label discipline.
8. **WebSocket count per instance** (only at Stage 3) → more `api` instances; sockets are
   independent.

## Load-test plan (before each stage)

- `loadtest/ws`: Go client opening N privileged sockets across M auctions through Cloudflare,
  measuring connect-time, event latency (server timestamp → client), memory per socket on the
  server.
- `loadtest/bids`: fake Twitch EventSub sender (signed webhooks) and a fake provider adapter
  injecting bids at configurable rates, including the 200 bids/s single-auction spike and a run past
  the 10,000-bid cap; asserts no inbox row unconsumed or lost after the run and lot totals == sum of
  bids.
- `k6` scenarios for public history/live endpoints through Cloudflare (cache HIT ratio, `Age`) and
  directly against a staging origin (uncached cost).
- Chaos: kill the owner instance mid-spike; deploy (blue/green switch) mid-spike; make the database
  unreachable for 30 s (firewall rule on the app server) and trigger a managed failover on a 2-node
  staging plan; stop Valkey (Stage 2). Assert: no lost bids, timer continuity within 1 s, all
  clients converge to the same `seq`.
