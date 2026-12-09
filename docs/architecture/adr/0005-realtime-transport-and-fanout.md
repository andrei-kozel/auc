# ADR-0005: WebSocket (`coder/websocket`) for privileged clients; cacheable HTTP snapshots for public viewers

Status: accepted · Date: 2026-11-17 · **Revised 2026-11-17** (see note at the end)

## Context

Two very different audiences need live data:

- **Privileged clients** (streamer, moderators, dashboard): few per auction (1–20 with moderators, m4-design / capacity.md), need every
  event in order, low latency (< 200 ms), and send commands.
- **Public viewers** of the live board at `/@handle/live` (ships — owner decision, resolves old
  Q1): thousands to tens of thousands per auction, anonymous, read-only, need "roughly live" lot
  totals (unless the streamer hides them), chances and the timer — **never per-person amounts**;
  donor nicknames only if the streamer opted in. They already see the board on the stream with
  several seconds of stream delay, so 1–2 s freshness is enough.

Holding a socket per anonymous viewer makes the origin's memory and the broadcast path scale with
the audience *and* gives attackers a cheap way to exhaust the origin (open sockets from botnets).

## Decision

**Privileged path — WebSocket.**
- Library: `github.com/coder/websocket` (the maintained continuation of `nhooyr.io/websocket`):
  `context`-aware, concurrent-write safe, small API, permessage-deflate support (left **off** by
  default — CPU and memory per socket matter more than bandwidth for small JSON events).
- Protocol (JSON, versioned `v:1`): server → `hello{serverTime, connId}`, `snapshot{seq, state}`,
  `event{seq, ...}`, `ack{clientCmdId, seq}`, `error{clientCmdId, code}`; client → `subscribe
  {auctionId, afterSeq}`, `cmd{clientCmdId, expectSeq?, ...}`, app-level `ping`.
  Resume: if `afterSeq` is within the actor's in-memory tail (1,000 events) the server replays the
  missing events, otherwise sends a fresh snapshot.
- Per socket: one reader goroutine, one writer goroutine with a bounded queue (64 frames). Events
  are serialised **once per event** into a `[]byte` and the same slice is enqueued to every
  subscriber. Queue overflow ⇒ close with 4008 (resync); the client reloads the snapshot.
- Ping every 25 s (keeps intermediaries from closing idle sockets — Cloudflare closes idle
  WebSockets and may restart edge servers, terminating them
  ([docs](https://developers.cloudflare.com/network/websockets/))); read deadline 60 s.
- Commands may also be sent over REST (`POST /api/v1/auctions/{id}/commands`) for scripts and the
  public API; both end in the same actor mailbox.

**Public path — HTTP, edge-cached.**
- The actor marks the public view dirty on relevant events; a per-auction ticker (500 ms)
  rebuilds the redacted public snapshot when dirty, serialises it once, stores gzip and brotli
  variants plus an `ETag` (`"{auctionId}-{seq}"`) in memory.
- `GET /api/public/s/{handle}/live` returns it (headers below). The client polls every 2 s with
  `If-None-Match`; visibility-hidden tabs poll every 15 s. The SPA route is `/@handle/live`;
  `/@handle` is the history page and reads `/api/public/s/{handle}/history...`.
- The public snapshot DTO contains: lots (name, total unless hidden, chance %), timer
  (`endsAt`/paused remaining, server time), auction status, and — only if the streamer enabled the
  donor list — per-lot nickname lists. It never contains per-person amounts, bid messages,
  external ids or currencies. A per-field test guards this (`httpapi/dto`).
- Origin cost is O(upper-tier PoPs) requests per second per auction when the CDN caches it, and an
  in-memory byte copy when it does not.

**Edge headers (Cloudflare, resolves how to set the TTL; effectiveness is still open question Q9).**
Cloudflare honours origin `Cache-Control` on Free/Pro by default, but **`s-maxage` disables
`stale-while-revalidate` and `stale-if-error`** there
([origin cache control](https://developers.cloudflare.com/cache/concepts/cache-control/)), and JSON
is only cached when a Cache Rule makes the path eligible
([default behaviour](https://developers.cloudflare.com/cache/concepts/default-cache-behavior/)).
So:

| Response | `Cache-Control` (browser, passed through) | `Cloudflare-CDN-Cache-Control` (edge only, not forwarded) |
| --- | --- | --- |
| Live snapshot | `public, max-age=1` | `max-age=1, stale-if-error=60` |
| History lists/details | `public, max-age=30` | `max-age=60, stale-while-revalidate=600, stale-if-error=86400` |
| Anything personalised | `private, no-store` | — |

`Cloudflare-CDN-Cache-Control` takes precedence over `Cache-Control` for Cloudflare's decision and
is not sent downstream ([CDN-Cache-Control](https://developers.cloudflare.com/cache/concepts/cdn-cache-control/)).
Public endpoints never send `Set-Cookie` (Cloudflare does not cache those). One Cache Rule:
`starts_with(http.request.uri.path, "/api/public/")` → eligible for cache, Edge TTL "use
cache-control header if present, bypass cache if not", cache key ignores query strings except an
allow-list (`cursor`, `type`). Rejected option: Cache Rule *Edge TTL override* — plan minimums
(Free 2 h, Pro 1 h) make a 1 s override impossible below Business. Option kept in reserve: *Cache
Response Rules* (2026) can rewrite `s-maxage` at the edge on any plan
([changelog](https://developers.cloudflare.com/changelog/post/2026-03-24-cache-response-rules)),
but that moves caching policy out of the code.
Unverified and covered by the Q9 test: that a 1-second `max-age` actually yields HITs on Free/Pro,
and that `stale-while-revalidate` is honoured in `Cloudflare-CDN-Cache-Control` (the docs page does
not mention it).

**Cross-instance fan-out (Stage 2+).**
- The owner publishes each privileged event (already serialised) to Redis pub/sub channel
  `auc:ev:{auctionId}`; every `api` instance with local subscribers for that auction subscribes
  (reference-counted). Pub/sub is at-most-once; correctness comes from `seq`: a subscriber that
  sees a gap fetches `GET /api/v1/auctions/{id}/events?afterSeq=` (served by the owner or Postgres).
- Public snapshots are served only by the owner instance (via internal forwarding on a cache miss)
  or, at Stage 3, written to Redis with a 5 s TTL so any instance can serve them.

## Alternatives considered

- **`gorilla/websocket`**: proven and maintained again, but no `context` support and
  single-writer rules must be enforced by hand. Either would work; `coder/websocket` fits the
  context-heavy actor code better.
- **Centrifugo** (standalone real-time server) or **Socket.IO-like** layers: solves fan-out,
  presence and history at scale, but adds a separate stateful system and duplicates our `seq`
  resume logic. Revisit only if public viewers must get sub-second pushes at > 100 k sockets.
- **Server-Sent Events for public viewers**: one-way and simple, but still one long-lived
  connection per viewer at the origin, and most CDNs do not fan out SSE.
- **WebSocket for everyone**: simplest client code, worst DDoS and memory profile.
- **Managed pub/sub (Ably, Pusher)**: offloads public fan-out entirely; costs scale per
  connection/message, and adds a vendor in the hot path. Keep as Stage 4 option.

## Consequences

- Privileged socket count stays small (≈ live auctions × 3) and predictable; WS capacity planning
  is easy (`capacity.md`).
- The public live board is 1–2 s behind; acceptable because the stream itself is delayed.
- Two client code paths (socket store vs polled snapshot) — the public one is a ~50-line
  composable.
- If the CDN plan cannot cache a 1 s TTL (open question Q9) the poll interval is raised to 5 s for
  big auctions (with `max-age=5`) or the origin serves from memory with per-IP limits; both are
  config changes.

## Revised 2026-11-17

Was: the public live board conditional on old open question Q1, endpoint keyed by channel, and
`s-maxage` + `stale-while-revalidate` in one `Cache-Control`. Changed because the owner settled that
the live board ships at `/@handle/live` with lot totals (hideable), chances and timer, nicknames
opt-in; and because verification showed `s-maxage` disables stale serving on Cloudflare, so edge
policy moved to `Cloudflare-CDN-Cache-Control` plus one Cache Rule for eligibility.

## Revised 2026-11-21

Was: commands over the socket (`cmd` → `ack`), one `event` message per event, `subscribed` ack.
Changed for M1 ([`m1-design.md`](../m1-design.md) §6):

- **Commands go over REST only** (`POST /api/v1/auctions/{id}/commands`, returns `{seq,
  firstSeq}` after commit). The socket is server → client plus `subscribe`/`unsubscribe`. The WS
  `cmd` message stays a later option.
- **Server messages:** `hello`, `snapshot{seq, state}` (sent on subscribe when there is no usable
  `afterSeq`), `events{events[]}` (one frame per commit batch, each event carrying a small fixed
  vocabulary of state *ops* computed by diffing state before/after, so clients need no domain
  logic), `error`, `settings`. `subscribed` and `event` are removed. Batching per commit keeps a busy
  batch (up to ~190 events) within the 64-frame send queue.
- **Resync** is a re-subscribe without `afterSeq` (the server sends a snapshot), not a REST call.
- Each live auction's actor owns its subscriber set in M1; the hub keeps sockets, limits and
  per-socket subscriptions. Cross-instance fan-out (Stage 2) is unchanged in principle.

## Revised 2026-11-21 (M2)

Added for the wheel ([`m2-design.md`](../m2-design.md) §7):

- The auction state carries the latest spin; a `spin` op replaces it (new spin, or its
  `current` flag flipping after a lot change). Snapshots include it, so a tab that subscribes or
  resumes mid-spin animates from the current progress using `startAtMs` on the server clock.
- Spins on the streamer's own wheel list are not auction events: they are pushed with a user-level
  message `wheel{version, spin?}` to every socket of the streamer (no subscription), and late tabs
  read the latest spin from `GET /api/v1/wheel`.

## Revised 2026-12-09 (M5)

Made concrete for the public pages ([`m5-design.md`](../m5-design.md) §3, §4; product decisions
there are pending the product owner):

- **History headers:** `Cache-Control: public, max-age=30` and `Cloudflare-CDN-Cache-Control:
  max-age=3600, stale-if-error=86400`, plus `Cache-Tag: s:{handle}`; every change that can alter a
  public response queues a tag purge in its own transaction. Was: edge `max-age=60,
  stale-while-revalidate=600` — a revalidation is a backend hit, and "repeat visits served from
  Cloudflare with no backend hit" is M5's *Done when*.
- **Cache key:** the query-string allow-list is `type, from, to, nickname, cursor`; the origin
  answers any other or non-canonical query with 400 before touching the database.
- **Live snapshot:** built lazily on request inside the actor and reused for 500 ms at least (at
  most two builds per second per auction), not by a 500 ms ticker; it carries the top 100 lots
  and a count of the rest; `ETag` is `"{auctionId}-{seq}-{rulesVersion}"`. With no live auction
  the endpoint answers `state: "none"` with a 5 s TTL.
