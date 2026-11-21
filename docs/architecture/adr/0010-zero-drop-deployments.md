# ADR-0010: Drain-and-handoff deployments; timers stored as deadlines

Status: accepted · Date: 2026-11-17

## Context

Streamers deploy-proof expectations: a deploy during a live auction must not lose bids, reset or
pause the timer, or make the board flicker for longer than a reconnect. The scaffold already has
`SIGTERM` handling and `srv.Shutdown`, but `Shutdown` does not close or wait for hijacked
connections such as WebSockets ([net/http](https://pkg.go.dev/net/http#Server.Shutdown)), and
nothing yet persists actor state or releases leases.

## Decision

**Timers are data, not goroutines.** Timer state is `{running, endsAt}` or `{paused, remainingMs}`
in the auction state, changed only by events. Any owner that loads the auction re-arms a
`time.Timer` for `endsAt`; if `endsAt` already passed while ownership moved, it emits
`TimerEnded{at: endsAt}` immediately. Clients render `endsAt - (now + serverOffset)`. A deploy
therefore cannot add or lose time. Total-running-time counters are derived from
`TimerStarted/Paused` events.

**Ordered drain on SIGTERM** (`SHUTDOWN_TIMEOUT` 20 s → raise to 30 s):

1. Mark draining: `/readyz` returns 503; Caddy/LB stops sending new requests (health check every
   2 s, so wait 3 s).
2. Stop accepting new WebSocket upgrades and new actor activations (`ErrNotOwner` → caller retries
   elsewhere / after reconnect).
3. **Actors:** each actor finishes its current batch, writes a snapshot, then *releases* its lease
   (`expires_at = now()`, keep epoch) so the next instance acquires immediately instead of waiting
   for TTL.
4. **WebSockets:** send close 1012 (*Service Restart*) with a randomized reconnect hint (0–3 s) to
   spread the reconnect wave; clients resume with `afterSeq`.
5. **Ingest listeners** (only when the ingest role is in this process): for each connection,
   release the lease; the new instance connects, and only after it reports `subscribed` does the old
   one close (overlap is safe thanks to the inbox unique key, ADR-0007). With the Stage-2 split,
   ingest is not restarted on normal API deploys at all.
6. **Workers:** River stops fetching, waits for running jobs up to 15 s, then cancels; cancelled jobs
   are retried elsewhere (all jobs are idempotent).
7. `srv.Shutdown(ctx)` for remaining HTTP requests, close the DB pool, exit.

**MVP on one box — blue/green.** Two containers (`api-blue`, `api-green`) behind Caddy; deploy =
start the new colour, wait for its `/readyz`, switch Caddy's upstream (config reload is graceful),
then SIGTERM the old colour, which drains as above. Both colours briefly run; the lease guarantees
only one owns each auction, and handoff happens as the old one releases. Rollback = switch back.

**Stage 2+:** rolling deploy one instance at a time with the same drain; ingest and worker roles
deployed separately and less often.

**Schema changes:** expand/contract only (add nullable columns/tables first, deploy code that
writes both, backfill, then remove) so old and new versions run side by side during a deploy.
Event payload changes are versioned (ADR-0004) and the new version must read old events **and** the
old version must tolerate unknown fields until the deploy completes.

## Alternatives considered

- **Restart in place** (stop, start): seconds of downtime, sockets dropped, timer gaps if timers
  are goroutine-only.
- **Live migration of in-memory actor state between processes**: unnecessary, since state is
  rebuilt from snapshot + events in milliseconds.
- **Freeze deploys during live auctions**: impractical — some streamer is always live.

## Consequences

- A deploy costs each connected client one reconnect (≈ 1–3 s of stale board) and nothing else.
- Every subsystem must implement `Drain(ctx)`; this is part of the definition of done.
- Requires a deploy script (or CI job) that performs the colour switch and health checks; covered in
  `roadmap.md` Stage 1.

## Revised 2026-11-21 (M2)

Was: "the old version must tolerate unknown fields until the deploy completes". Unknown *fields*
are tolerated, but an unknown **event type** makes the old binary refuse to load that auction, so a
rollback after the new type was written would strand live auctions. Rule added: **a new event
type ships in two deploys** — first a release that can read and apply it with the commands that
write it switched off, then the release (or config flip) that writes it. For M2 the switch is
`WHEEL_ENABLED` ([`m2-design.md`](../m2-design.md) §4): `false` on the first production deploy,
`true` on the next.
