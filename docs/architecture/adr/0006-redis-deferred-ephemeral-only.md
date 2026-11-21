# ADR-0006: Redis is deferred to Stage 2 and holds only ephemeral data

Status: accepted (replaces the docker-compose placeholder's implied "always on") · Date: 2026-11-17

## Context

`docker-compose.yml` starts Redis 7 by default. On a single instance, every job Redis could do —
pub/sub, rate-limit counters, caches — is done faster in process. Each extra system needs
monitoring, memory limits and an upgrade story.

## Decision

- **MVP (one instance): no Redis.** In-process hub, in-process rate limiter (sharded maps with
  idle eviction), in-process LRU caches. `REDIS_URL` empty ⇒ in-process implementations.
- **Stage 2 (≥ 2 `api` instances): add one Redis-compatible node** for exactly three things:
  1. pub/sub for cross-instance event fan-out (ADR-0005);
  2. shared rate-limit counters (GCRA via a Lua script / `go-redis/redis_rate`) for limits that must
     be global (per user, per streamer, per IP on auth endpoints);
  3. short-TTL caches (public snapshots, owner lookups).
- **Never** used for anything whose loss loses data: no queues, no leases, no sessions.
  `maxmemory-policy allkeys-lru`, no persistence required.
- Either Redis 7.x or Valkey (BSD-licensed fork) is acceptable; pick whichever the host offers
  managed. On UpCloud that is **Managed Valkey** (listed alongside Managed PostgreSQL and MySQL in
  UpCloud's database docs, [configurations](https://upcloud.com/docs/products/managed-postgresql/configurations/);
  plan sizes and Helsinki availability not verified). Attach it to the same SDN private network.
  Client: `github.com/redis/go-redis/v9` (works with both).
  *(Revised 2026-11-17: hosting settled on UpCloud Helsinki; decision otherwise unchanged.)*

## Alternatives considered

- **Redis from day one**: one less migration later, but an unused dependency to run and secure.
- **NATS (core) for pub/sub**: excellent fan-out with subject wildcards and no memory concerns,
  but Redis also covers rate limits and caches; one system for three uses wins.
- **Postgres LISTEN/NOTIFY for fan-out**: no extra system, but payloads are capped (8000 bytes),
  notifications serialise through the primary and hold a connection per listener; fine for job
  wake-ups (River uses it), not for event fan-out.

## Consequences

- Compose: move `redis` to `profiles: ["scale"]`; `make dev-scale` runs Redis + two `api`
  instances so the multi-instance paths are tested before production needs them.
- Code must hide Redis behind interfaces (`realtime.Broker`, `ratelimit.Store`, `cache.Store`) with
  in-process implementations — required anyway for tests.
- Redis outage at Stage 2+ degrades (slower resync via polling, per-instance limits) but never
  corrupts or loses bids.
