# ADR-0007: Server-side leased integration listeners, idempotent inbox, backfill after gaps

Status: accepted · Date: 2026-11-17 · **Revised 2026-11-17** (see note at the end)

## Context

Bids must keep arriving when no browser is open (SPEC "Technical architecture"), be ingested
exactly once per payment (`externalId`), and survive instance restarts and deploys.

Integration order (settled): **M3 = Twitch channel points via EventSub**; then StreamElements,
Streamlabs, Donation Alerts, Kick, Ko-fi, DonatePay, VK Video Live, then the rest. Free plan:
Twitch channel points + **one** tip service; Pro: all integrations (ADR-0012).

Each provider has a different delivery model and limits:

- **Donation Alerts**: per-streamer WebSocket to Centrifugo
  (`wss://centrifugo.donationalerts.com/connection/websocket`), authenticated with a
  `socket_connection_token` from `GET /user/oauth`, then `POST /api/v1/centrifuge/subscribe` for
  the private channel `$alerts:donation_<user_id>`; every donation has a unique `id`; API limit
  **60 requests per minute per application** ([DA API docs](https://www.donationalerts.com/apidoc)).
- **Twitch EventSub**: WebSocket transport is per user token — max **3** connections with enabled
  subscriptions, **300** enabled subscriptions per connection, keepalive 10–600 s, a `reconnect`
  message ~30 s before Twitch closes a socket
  ([Twitch docs](https://dev.twitch.tv/docs/eventsub/handling-websocket-events/)). Webhook
  transport and **conduits** (app access token, up to **20,000 shards** per conduit, 5 conduits per
  client) are designed for server-side apps
  ([conduits](https://dev.twitch.tv/docs/eventsub/handling-conduit-events/)).
- StreamElements, Streamlabs, Ko-fi, DonatePay and others: socket, webhook or polling APIs, each
  with its own limits — **to be catalogued per adapter before it is built** (not verified here).

## Decision

1. **Inbox first.** Every adapter normalises a payment to `IncomingBid{streamerID, source,
   externalID, nickname, message, amount, originalAmount, currency, receivedAt, raw}` and calls
   `inbox.Insert`, which does
   `INSERT ... ON CONFLICT (streamer_id, source, external_id) DO NOTHING RETURNING id` and, if a row
   was inserted, enqueues a River job (`enrich` or `route`) **in the same transaction**. Duplicates
   from reconnects, backfills, webhook retries or two overlapping listeners are harmless.
   Ack to the provider (where applicable) only after commit.
2. **Persistent listeners with leases.** A `Supervisor` in the `ingest` role owns listeners for
   `integration_connections` rows. Ownership uses the same lease + epoch pattern as ADR-0003
   (columns on the connection row, TTL 30 s, renewed every 10 s). Each instance takes at most its
   fair share (`ceil(total / live ingest instances)`, instances discovered via a heartbeat table) so
   listeners rebalance after scale-out or a crash.
3. **Backfill after any gap.** Each connection stores `last_seen_external_id/at`. After a
   (re)connect, the listener calls the provider's "recent donations" endpoint (DA:
   `GET /api/v1/alerts/donations`) and inserts anything newer — the inbox makes this idempotent.
4. **Global provider rate limiters.** A per-provider token bucket shared by all listeners (in
   process for MVP; Redis-backed at Stage 2) — for Donation Alerts 1 request/s total for the whole
   application. Reconnects are queued through it with jitter, priority to streamers with a live
   auction. Consequence to note: if the subscribe call counts toward the 60/min limit (open question
   Q7), reconnecting N listeners takes ≈ 2N seconds (token + subscribe) — 2,000 streamers ≈ 67 min.
   Therefore **ingest must not restart on ordinary deploys** once socket-based providers are live
   (Stage 2 runs it as a separate, rarely-deployed process; ADR-0010) and we request a raised limit
   from DA before the DA adapter ships (no longer a launch blocker: Twitch, the launch integration,
   is webhook-based).
5. **Twitch (first integration, M3):** use **EventSub webhooks** (app access token) for
   `channel.channel_points_custom_reward_redemption.add` etc., delivered to
   `/webhooks/twitch` → HMAC-SHA256 verification of `Twitch-Eventsub-Message-*` headers, 10-minute
   replay window, dedupe on message id, then inbox insert (`externalId` = redemption id). Webhooks are
   stateless, so restarts and deploys need no handoff; Twitch retries failed deliveries. Move to a
   **conduit** with webhook shards when subscription counts warrant it. EventSub WebSocket is not
   used server-side (3 connections per user token is fine, but one socket per streamer is the
   scaling shape we want to avoid).
6. **Token custody.** OAuth refresh tokens are stored AES-256-GCM encrypted (`ENCRYPTION_KEY` with
   key id); refresh is proactive (at 80 % of lifetime) and serialised per connection; a revoked
   token flips the connection to `needs_reauth` and notifies the streamer.
7. **Delivery to the auction.** The River job resolves the streamer's current live auction and
   delivers `inbox_id` to its actor (local or forwarded). **No open auction** (resolves old Q4):
   per the streamer setting `noAuctionDonations` = `hold` (default) the row is marked `held` and
   swept into the next auction's pending queue when it starts; = `ignore` the row is kept for
   the record (amount, for the dashboard) but never delivered. Held rows are visible in the
   streamer UI. The 12-month message retention (ADR-0013) still applies to held rows.
8. **Plan gate at connect time.** Connecting an integration checks the plan (Free: Twitch channel
   points + one tip service) in the same transaction that inserts the connection. A downgrade
   pauses connections beyond the limit (status `paused_plan`) rather than deleting them; paused
   listeners do not ingest, so no bid is accepted and then lost (ADR-0012).
9. **Minimal storage.** Adapters keep only the fields of `IncomingBid`; the provider's raw payload
   is stored for debugging for 14 days and then nulled by a cleanup job. The nickname goes to
   `participants`, the message to `bid_texts` (ADR-0013); provider fields we do not need (donor
   email, IP, etc., where a provider sends them) are dropped in the adapter.

## Alternatives considered

- **Listeners in the streamer's browser** (the original): fails the "no browser open" requirement.
- **One process per streamer**: isolation, but thousands of processes.
- **Queue (Kafka/NATS) between listeners and processing**: durability is already provided by the
  inbox table; a broker would add a second source of truth.
- **Twitch EventSub WebSocket per streamer server-side**: works within limits, but needs
  stateful handoff on deploy and one socket per streamer; webhooks/conduits are the intended
  server-side path.

## Consequences

- At-least-once delivery from providers + unique key = exactly-once effect.
- A brief double-listener overlap during handoff is safe and is used intentionally (new listener
  connects before the old one closes; ADR-0010).
- Provider rate limits, not our servers, are the first scaling wall for ingest; they are
  monitored (`ingest_provider_429_total`, reconnect queue length).
- Webhook endpoints are public and must bypass bot challenges at the edge while being protected by
  signature checks and body-size limits (`security.md`). On Cloudflare Free this means Bot Fight
  Mode must stay off (it cannot be skipped per path; ADR-0009).

## Revised 2026-11-17

Was: Donation Alerts as the first integration and its 60 req/min limit as the first scaling wall;
donations with no open auction left as old open question Q4. Changed because the owner settled the
integration order (Twitch channel points first, DA third among tip services), the Free/Pro
integration limits, and "hold for the next auction" as the default streamer setting. Added the
data-minimisation rule for adapters (ADR-0013).

## Revised 2026-11-22 (M3)

Refined for Twitch channel points ([`m3-design.md`](../m3-design.md)):

- **Dedupe by natural keys.** The inbox key `(streamer_id, source, external_id)` is the guarantee;
  message ids are kept only in a per-instance in-memory LRU as a fast path, not in a table.
- **One app-level EventSub secret list** (`TWITCH_EVENTSUB_SECRET`, first signs new subscriptions,
  all verify) instead of per-subscription secrets: the secret must be known before the body is
  parsed. Rotation = prepend, resubscribe, drop the old one.
- **Delivery** is a River job on its own `inbox` queue (LISTEN/NOTIFY makes it sub-second); the
  actor consumes the row in its commit transaction with a guarded update, so a stale or repeated job
  cannot count twice. No leased listener exists for Twitch; §2 applies to socket providers only.
  The message is stored in `bid_texts` at ingest (`bid_id` = inbox id = the bid's id, `auction_id`
  NULL until delivery).
- **Decision 7 is replaced: no holding.** Was: with no open auction, rows are held for the next
  auction (`noAuctionDonations = hold`, the default) or kept unused (`ignore`). The product owner
  decided on 2026-11-22 that a channel-point redemption arriving while no auction is live is
  **refunded at once**; there is no setting, no `held` state and no sweep into the next auction.
  The timer binding already pauses the rewards when nothing is live, so this covers races and
  unbound rewards. Redemptions beyond the 10,000-bid cap are refunded too (README Q14 decided).
  Tip services (later) need their own rule: whether a donation can be refunded through a
  provider's API is to be checked per adapter.
- **Redemption status** (accepted/refunded at Twitch) lives on the inbox row and is changed by
  River jobs in batches of 50 per reward; it is never an auction event (ended auctions are closed).
- **Subscriptions:** four per connection (redemption add/update, our rewards' update/remove) plus
  one app-wide `user.authorization.revoke`; all free because the user authorised them.
- **Plan gate at connect** is a no-op until M9-04 (Free includes Twitch channel points).
