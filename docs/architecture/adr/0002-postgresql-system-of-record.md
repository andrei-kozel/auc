# ADR-0002: PostgreSQL 17 is the only durable store — UpCloud Managed PostgreSQL from day one

Status: accepted · Date: 2026-11-17 · **Revised 2026-11-17** (see note at the end)

## Context

We must store: the per-auction event log and snapshots, the bid inbox (idempotent on
`externalId`), auctions/lots/bids read models for history and dashboard, users, sessions,
moderator grants and invites, encrypted integration tokens, AI caches and usage counters,
subscription state from Paddle, background jobs, ownership leases, and the privacy/admin records
(erasure log, reports, admin audit log). Writes are modest (hundreds per second at peak, see
`capacity.md`); reads for public history and dashboards are relational and aggregate-heavy. The
team wants boring technology and the owner is a sole trader who should not spend evenings running
database backups.

## Decision

PostgreSQL 17 is the system of record for everything durable, run as **UpCloud Managed
PostgreSQL in Helsinki** (same zone as the app server, attached to the same SDN private network)
from day one. Driver: `jackc/pgx/v5` with `pgxpool`.

Provider facts this relies on (checked 2026-11-17):

- Managed Databases are offered in `fi-hel1` and `fi-hel2` (Helsinki)
  ([UpCloud availability](https://upcloud.com/docs/products/managed-postgresql/availability/)).
  The page's per-engine column did not render when fetched — **confirm PostgreSQL in the chosen
  Helsinki zone in the control panel**.
- Plans: *Developer* (1 vCPU, single node, 3-day backups) and *Standard / High Memory* (from
  2 vCPU / 8 GiB; 1, 2 or 3 nodes; 15-day "Regular" or 31-day "Extended" backups)
  ([configurations](https://upcloud.com/docs/products/managed-postgresql/configurations/)).
- Backups: daily full + WAL every 5 minutes, PITR within the retention window, stored in another
  location in the same region; a restore creates a **new** service with a new hostname
  ([backups](https://upcloud.com/docs/products/managed-postgresql/backups/)).
- Multi-node plans have a standby that is promoted on primary failure and the hostname moves to it;
  standbys serve read-only queries via a separate DNS name
  ([high availability](https://upcloud.com/docs/products/managed-postgresql/high-availability/)).
  No failover time is published.
- SDN private network attachment for Managed Databases
  ([changelog 2024-02-16](https://upcloud.com/docs/changelog/2024-02-16-managed-databases-sdn-support/)).
- **Unverified:** that version 17 is offered (a third-party listing shows 15–18,
  [Spare Cores](https://sparecores.com/database/upcloud/2x4xCPU-8GB-50GB)); that `pg_trgm` can be
  created without superuser; the plan's `max_connections`. Check all three before M0-06; if 17 is
  not offered, use the newest offered version (18 is fine, see alternatives).

Stage 1 plan: **Standard, 1 node, 2 vCPU / 8 GiB, Regular (15-day) backups** — not Developer
(3-day backups and 1 vCPU are too thin for a paid product). Move to a 2-node plan (automatic
failover + read-only standby endpoint) when paying customers make an hour of RTO unacceptable
(`roadmap.md`, Stage 2).

Core tables (abridged):

| Table | Key | Notes |
| --- | --- | --- |
| `auctions` | `id` | streamer, type, status (`draft/live/ended/archived`), visibility, winner |
| `auction_events` | `(auction_id, seq)` | `type`, `actor_id`, `payload jsonb`, `touches text[]`, `causation_id`, `created_at`; append-only; range-partitioned by `created_at` month once large. **No nicknames or bid messages inline** — payloads reference `participant_id` / `bid_id` (ADR-0013) |
| `auction_snapshots` | `(auction_id, seq)` | full state as `jsonb` every 200 events and on end/unload (same rule: ids, not names) |
| `auction_leases` | `auction_id` | `owner_instance`, `owner_addr`, `epoch bigint`, `expires_at` |
| `inbox` | `id`; **unique `(streamer_id, source, external_id)`** | normalised fields, `received_at`, `consumed_auction_id`, `consumed_seq`, `held` flag; raw provider payload kept ≤ 14 days |
| `participants` | `id`; unique `(streamer_id, source, source_user_key)` | display nickname, `erased_at`; the only place a viewer's nickname lives (ADR-0013) |
| `bid_texts` | `bid_id` | bid message text, `expires_at` = received + 12 months; deleted on erasure or expiry |
| `integration_connections` | `id` | provider, encrypted tokens, status, cursor for backfill, lease columns |
| `history_*`, `dashboard_*` | | projections written by workers from events of ended auctions |
| `ai_cache_*`, `ai_usage` | | ADR-0008 (monthly AI-checked-bid counter per streamer) |
| `subscriptions`, `billing_events` | | ADR-0012 (Paddle state, webhook dedupe) |
| `streamers` | `id`; unique `lower(handle)` | public handle, plan cache, settings |
| `users`, `user_logins`, `sessions`, `moderator_grants`, `moderator_invites` | | ADR-0011 |
| `erasure_requests`, `reports`, `admin_audit` | | ADR-0013, `security.md` |
| `river_job` etc. | | River job queue tables (transactional enqueue) |

Jobs: **River** (`riverqueue/river`), a Postgres-native Go job queue, so enqueuing a job and
inserting the inbox row commit in one transaction (no outbox needed), with retries, backoff,
unique jobs and a discarded ("dead letter") state we can inspect and retry. River's
LISTEN/NOTIFY wake-ups need a direct (session) connection — do not route River through a
transaction-mode pooler.

Migrations: plain SQL embedded in the binary, applied by `goose` with a dedicated migration role.

Backups (two independent layers):

1. **Provider PITR** (15 days) — the primary recovery tool for operator error and hardware loss.
2. **Nightly logical dump** (`pg_dump -Fc`, encrypted with `age` before upload) from the app
   server to object storage **outside UpCloud** (different provider and credentials, write-only
   key, versioning/object lock). Protects against account compromise, accidental service deletion
   and provider-level incidents. UpCloud Managed Object Storage lists S3 Object Lock as unsupported
   ([S3 compatibility](https://upcloud.com/docs/products/managed-object-storage/s3-standard-compatibility/)),
   which is a second reason to put this copy elsewhere. Retention 30 days (GDPR: ADR-0013 §Backups).

## Alternatives considered

- **Self-hosted Postgres on the app server with WAL-G** (the previous Stage 1 decision): cheapest,
  but the owner runs backups, upgrades and restore drills alone, and Postgres competes with the app
  for CPU during spikes. Superseded by the owner's decision.
- **EventStoreDB / Kafka as the event log**: purpose-built, but adds a second durable system,
  and our per-auction streams are short (thousands of events). A Postgres table with a composite
  primary key is enough.
- **MongoDB**: the lot/bid document shape fits, but history/dashboard queries are relational and
  aggregates are easier in SQL; transactions across inbox + events + jobs are simpler in one RDBMS.
- **Redis as primary state** with periodic persistence: fast, but durability and the
  "never lose a bid" rule make it the wrong home for the source of truth.
- **NATS JetStream / RabbitMQ for jobs**: good brokers, one more system to run and back up;
  River gives transactional enqueue for free.
- **PostgreSQL 18**: also fine; 17 matches the scaffold. Use whatever the managed service offers
  newest if 17 is unavailable; keep `docker-compose.yml` on the same major.

## Consequences

- No WAL-G, no backup sidecar, no Postgres tuning on our box; recovery = PITR restore to a new
  service + change `DATABASE_URL` (runbook in `security.md` §Backups). RTO ≈ 30–60 min at Stage 1
  (single node); minutes at Stage 2 (2-node failover, time unpublished — *measure*).
- Network round trip to the DB is now a private-network hop instead of a Unix socket: commit
  latency rises from ~1 ms to an expected 1–3 ms *(measure)*. The actor's group commit (ADR-0003)
  absorbs this.
- No superuser: extensions limited to what UpCloud allows; settings changed through the provider
  API, not `postgresql.conf`.
- Connection budget is set by the plan (`max_connections` unverified); pools per role (api 30,
  worker 15, ingest 10) must fit under it; UpCloud's built-in connection pools are available when
  instance count grows ([pool guide](https://upcloud.com/docs/guides/postgresql-connection-pool-api/)).
- Public/dashboard read load moves to the standby's read-only endpoint at Stage 2;
  `statement_timeout` per role protects the primary from runaway queries.
- Personal data lives in two tables (`participants`, `bid_texts`) so erasure and retention are a
  row update/delete, not an event-log rewrite (ADR-0013).

## Revised 2026-11-17

Was: "managed or self-hosted; MVP self-hosted on the same box with WAL archiving". Changed because
the owner chose UpCloud Helsinki with Managed PostgreSQL from day one. Also added the tables needed
by billing (ADR-0012), GDPR (ADR-0013), invites (ADR-0011) and handles, and a second, off-provider
backup layer.
