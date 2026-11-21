# ADR-0003: One actor per live auction, owned through a Postgres lease with a fencing epoch

Status: accepted · Date: 2026-11-17

## Context

A live auction is edited concurrently by the streamer, several moderators, incoming bids (which
may arrive in bursts of hundreds per second when channel points are spammed), AI results and the
server-side timer. Operations are not commutative (move bid → merge lots → undo), the log must
have a total order for undo and rollback, and lot numbers must be sequential. With several backend
instances we must guarantee one order per auction without global locks.

## Decision

1. **Single writer.** Each live auction is owned by one goroutine (`engine.Actor`) on one
   instance. All mutations go through its mailbox; it assigns a gap-free `seq` per auction.
2. **Ownership by lease.** `auction_leases(auction_id, owner_instance, owner_addr, epoch,
   expires_at)`. Acquire with one statement:
   `INSERT ... ON CONFLICT (auction_id) DO UPDATE SET owner=..., epoch=auction_leases.epoch+1,
   expires_at=now()+'10s' WHERE auction_leases.expires_at < now() OR auction_leases.owner_instance=$me
   RETURNING epoch`. The owner renews every 3 s (batched per instance: one `UPDATE ... WHERE
   owner_instance=$me AND auction_id = ANY($ids)`).
3. **Fencing.** Every event insert is conditional on the epoch:
   `INSERT INTO auction_events ... SELECT ... WHERE EXISTS (SELECT 1 FROM auction_leases WHERE
   auction_id=$1 AND epoch=$2 AND owner_instance=$me)`; zero rows inserted ⇒ the actor lost
   ownership and stops immediately. The `(auction_id, seq)` primary key is a second guard.
4. **Routing.**
   - MVP (one instance): everything is local.
   - Stage 2+: an instance receiving a command looks up the owner (lease row, cached 2 s). If it
     is not local, it forwards over `POST http://{owner_addr}/internal/auctions/{id}/commands`
     (private network, shared-secret header, 2 s timeout); on `ErrNotOwner`/timeout it re-reads the
     lease, and if the lease is expired it acquires it itself.
   - To make forwarding rare, the load balancer routes privileged WebSockets and
     `/api/v1/auctions/{id}/*` by consistent hash of the auction id (HAProxy `balance hdr`/`uri`
     hashing, or Caddy `lb_policy uri_hash` on a path-derived key). Hashing is only an optimisation;
     the lease is the source of truth.
5. **Activation.** An actor starts on first command, first subscriber, or first inbox delivery
   for a live auction; it loads the latest snapshot + later events, then sweeps unconsumed inbox
   rows. Idle actors unload after 30 min without commands with the timer stopped.
6. **Back-pressure.** Mailbox capacity 256. Interactive commands use `select` with the request
   context and fail fast with `busy` when full. Inbox delivery is pull-based from durable storage,
   so bursts of bids queue in Postgres, not in memory. The actor processes batches (≤ 64 commands
   or 5 ms) with one group-commit transaction.
7. **Idempotency.** Commands carry `clientCmdId`; the actor keeps an LRU of the last 10 minutes
   and returns the original result for duplicates. Inbox rows are consumed in the same transaction
   as their `BidReceived` event.

## Alternatives considered

- **Optimistic concurrency directly in Postgres** (each request loads the aggregate, checks the
  version, writes): no in-memory state, but every bid re-reads the aggregate, the timer needs a
  separate scheduler, and hot auctions produce retry storms under bursts.
- **`SELECT ... FOR UPDATE` per auction row**: serialises correctly but holds DB connections
  while validating; a burst of 200 bids/s on one auction would exhaust the pool.
- **Redis/Redlock or etcd leases**: works, but adds a dependency for coordination we can do in
  the database that already fences the writes (and Redlock's safety without fencing is disputed).
- **Cluster actor frameworks / Orleans-style virtual actors**: elegant, but heavy for one
  aggregate type.
- **Sticky routing only (no lease)**: breaks during LB rebalancing or deploys — two instances
  could both think they own an auction.

## Consequences

- A single auction is limited by one goroutine — thousands of commands per second, far beyond any
  real auction, so per-auction sharding is never needed.
- Failover time after an owner crash ≤ lease TTL (10 s) + load time (snapshot + ≤ 200 events,
  tens of ms). The timer does not lose time because it is a deadline (ADR-0010).
- Instance-pause split brain is safe thanks to fencing; the stale owner fails its next write.
- Internal forwarding needs a private network and an auth secret; covered in `security.md`.

## Revised 2026-11-21

Refined for M1 ([`m1-design.md`](../m1-design.md) §4); the decision itself stands.

- **Fencing check:** the commit transaction starts with `SELECT 1 FROM auction_leases WHERE
  auction_id=$1 AND owner_instance=$me AND epoch=$e FOR SHARE` (zero rows ⇒ fenced, roll back, stop
  the actor) instead of `INSERT ... WHERE EXISTS`. The share lock makes a concurrent acquire wait
  until the batch commits, so a new owner always loads every committed event. The `(auction_id,
  seq)` primary key stays as the second guard.
- **Idempotency survives handoff:** `auction_events.client_cmd_id` is stored, and a loading actor
  seeds its 10-minute LRU from the tail, so a retry after a restart or deploy returns the original
  result instead of applying twice.
- **Batching:** no artificial wait; a batch is whatever is queued (≤ 64) when the previous commit
  ends. Commands are applied to the live state in place; a failed commit reloads the actor from
  snapshot + events (instead of deep-copying the state per batch).
- **Subscriptions are served by the actor** between batches, so a snapshot or replay is always
  followed by exactly the next events.
- **M1 has no forwarding:** a command that finds the lease held elsewhere retries the acquire for
  up to 3 s (blue/green handoff), then answers 503 `unavailable`; clients retry with the same
  `clientCmdId`.
- Package path is `internal/engine` (the README's `internal/auction/engine` is superseded).
