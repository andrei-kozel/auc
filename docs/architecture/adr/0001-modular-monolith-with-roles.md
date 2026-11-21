# ADR-0001: One Go binary, modular monolith, roles selected by environment

Status: accepted · Date: 2026-11-17

## Context

The product needs an HTTP API, WebSockets, a single-writer auction engine, long-lived integration
listeners and background workers (AI, projections, refunds). The team is small, the MVP must run on
one small server, and the owner wants a clear path to many users. Microservices would add network
hops, deploy coordination and distributed-transaction problems before we have any load.

## Decision

- One Go module (`auc/backend`) producing one binary. Subsystems are Go packages with explicit
  interfaces between them (`auction/engine`, `realtime`, `ingest`, `enrich`, `projection`, `auth`).
- The `ROLES` env var (`api`, `worker`, `ingest`; default all three) decides which subsystems start.
  The auction engine runs inside `api` (it must be near the sockets that use it most).
- Cross-role communication goes through Postgres (inbox, River jobs, leases) or, from Stage 2,
  Redis pub/sub — never through in-memory calls that would break when roles are split.
  Forwarding a command to a remote auction owner uses an internal HTTP endpoint (ADR-0003).
- Package rule: `internal/auction` (domain) imports nothing from the project; adapters import the
  domain, not the other way round.

## Alternatives considered

- **Microservices from day one** (gateway, auction, ingest, AI): independent scaling, but every
  boundary needs a protocol, retries and observability; not justified at MVP load.
- **Separate binaries per role**: same code split, more build and deploy artefacts. Roles via env
  give the same operational split with one image.
- **Actor framework (e.g. Proto.Actor, Ergo)**: clustering for free, but a large dependency and
  unfamiliar failure semantics; our need (one goroutine per auction + a lease) is ~300 lines.

## Consequences

- MVP = `ROLES=api,worker,ingest` on one host. Stage 2 runs `ingest` and `worker` as separate
  processes so API deploys don't restart integration connections (ADR-0007, ADR-0010).
- A bug in one subsystem can affect others in the same process; mitigated by per-subsystem
  goroutine supervisors with `recover`, bounded pools and separate DB pool limits per role.
- Splitting a role into its own service later is a deployment change, not a rewrite.
