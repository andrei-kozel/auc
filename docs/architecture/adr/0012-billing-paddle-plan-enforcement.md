# ADR-0012: Billing through Paddle (merchant of record); subscription state from verified, idempotent webhooks; plan limits enforced on the server

Status: accepted · Date: 2026-11-17

## Context

auc is sold globally by a Swedish sole trader (enskild firma). Collecting VAT/sales tax in every
jurisdiction is not something a sole trader can run, so **Paddle is the merchant of record**: it
sells the subscription, handles tax and invoices, and pays out. No crypto.

Plans (settled):

| | Free | Pro (€4/month, €40/year, 14-day trial) |
| --- | --- | --- |
| Live auctions at a time | 1 | (no plan limit stated — treated as unlimited, subject to abuse limits) |
| Integrations | Twitch channel points + 1 tip service | all |
| Moderators | 1 | unlimited |
| Public history + live board, all wheel formats | yes | yes |
| AI-checked bids | — | monthly count (number after the eval, ADR-0008) |
| Dashboard | — | yes |
| Verifiable random (random.org) | — | yes |
| Bids per auction (abuse cap) | 10,000 | 10,000 |

Limits must be enforced server-side. We store no emails (ADR-0011). Paddle's webhook facts
(checked 2026-11-17):

- Signature header `Paddle-Signature: ts=<unix>;h1=<hex>`; HMAC-SHA256 over `ts + ":" + rawBody`
  with the notification destination's secret; there may be several `h1` values during secret
  rotation; the SDKs default to a 5-second timestamp tolerance; the raw body must not be
  transformed before verification
  ([verify webhooks](https://developer.paddle.com/webhooks/signature-verification)).
- Respond `200` within **5 seconds**, before processing; live accounts get up to **60 retries over
  ~2 days** (sandbox: 3 within ~2 minutes); **delivery order is not guaranteed** — use
  `occurred_at`; duplicates happen — dedupe on the event id; Paddle publishes source IPs per
  environment and suggests a WAF bypass for webhook paths matched on those IPs
  ([handle delivery](https://developer.paddle.com/webhooks/about/respond-to-webhooks)).

## Decision

1. **Checkout in the SPA** with Paddle.js (overlay), opened from the plan page with the price id
   and `customData: {accountId}`. Paddle collects the buyer's email and payment details; **we never
   receive or store them** — only `paddle_customer_id` and `paddle_subscription_id`. Billing mails
   (receipts, trial ending, failed payment) are Paddle's.
2. **Webhook endpoint `/webhooks/paddle`** (no cookies, own route group):
   - Edge: Cloudflare WAF custom rule allows this path only from Paddle's published live IPs
     (sandbox IPs in the staging zone), skips bot checks; app re-checks the source via the trusted
     `CF-Connecting-IP`.
   - Read the raw body with `http.MaxBytesReader` (256 KB), verify the signature **before** JSON
     parsing (constant-time compare, accept any matching `h1`, timestamp tolerance 5 s with chrony
     keeping the clock right; rejections are counted and alerted).
   - In one transaction: `INSERT INTO billing_events(event_id PRIMARY KEY, event_type,
     occurred_at, payload, received_at) ON CONFLICT DO NOTHING` + enqueue River job
     `billing.apply(event_id)` if inserted. Return `200`. Nothing else happens inline.
3. **Applying events (worker, idempotent, order-independent).** For any `subscription.*` or
   `transaction.*` event, the job **fetches the current subscription from the Paddle API** and
   upserts `subscriptions(account_id, paddle_subscription_id, paddle_customer_id, status, price_id,
   billing_interval, current_period_start, current_period_end, trial_ends_at, scheduled_change,
   paddle_updated_at, synced_at)`, guarded by `WHERE subscriptions.paddle_updated_at <=
   $new_updated_at`. Re-reading state makes out-of-order and duplicate deliveries harmless; the
   `occurred_at` guard covers the window where the API read itself races. `customData.accountId`
   is verified to exist; a mismatch goes to the admin area as a billing anomaly.
4. **Entitlements are derived, not stored ad hoc.** A pure package `internal/billing/plan` maps
   `(subscription status, trial state, now)` → `Entitlements{MaxLiveAuctions, MaxModerators,
   MaxTipServices, AI bool, AIQuota int, Dashboard bool, VerifiableRandom bool, MaxBidsPerAuction}`.
   Pro while `trialing`, `active`, or `past_due` (Paddle's dunning period); Free after `canceled`
   or `paused` takes effect. Admin overrides (`plan_overrides` with reason and expiry, written only
   by the admin area and audited) are an input to the same function.
5. **Enforcement points — the server decides, the UI only hides:**

   | Limit | Where | How |
   | --- | --- | --- |
   | One live auction at a time (Free) | command layer, `StartAuction` | transaction locks the `streamers` row (`FOR UPDATE`), counts live auctions, then flips status; a partial unique index is not used because Pro has no such limit |
   | 10,000 bids per auction | auction actor | `Decide` rejects `PlaceBid`/`BidReceived` beyond the cap; channel-point redemptions over the cap are **refunded** at once (decided 2026-11-22, m3-design §11; money donations decided with the first tip service) |
   | Verifiable random, AI review/re-run | auction actor | actor holds the streamer's `Entitlements`, refreshed on a `PlanChanged` notification (same path as `GrantsChanged`, ADR-0011) |
   | Moderators | invite acceptance / grant activation | locked transaction (ADR-0011) |
   | Integrations | connect transaction | ADR-0007 §8 |
   | AI-checked bids | `enrich` worker + actor | atomic quota counter (ADR-0008 §4) |
   | Dashboard | `httpapi` dashboard routes | `403 {code: "plan_required"}` |

6. **Downgrades never break a live auction.** Limits that would change a running auction (moderator
   count, connected integrations, live-auction count) apply when the next auction starts; AI stops
   checking new bids immediately (they go to the manual queue with reason `plan`). Exact rules are
   open question Q13.
7. **Trial.** Proposed: the 14-day trial is granted **in our database at signup** without a card
   (one per account and per linked Twitch id), and Paddle is involved only when the streamer
   subscribes. Alternative: a Paddle-managed trial on the price, which needs checkout up front and
   possibly a payment method (not verified). Owner decision, part of Q13.
8. **Reconciliation.** Nightly job lists subscriptions from the Paddle API and repairs drift;
   failed notifications can be replayed through Paddle's API. Alerts: signature failures > 0 in
   15 min, `billing.apply` jobs discarded, drift found.
9. **Environments.** Sandbox and live use separate Paddle accounts, API keys, destination secrets
   and IP allow-lists; `ENV=prod` refuses to start with sandbox keys.
10. **Library.** Paddle's Go SDK (`github.com/PaddleHQ/paddle-go-sdk`, includes a webhook verifier
    per Paddle's Go example) for API calls; if its maturity is a concern, the verifier is ~30 lines
    of `crypto/hmac` and the API calls are plain REST. *(SDK version/maturity not checked.)*

## Alternatives considered

- **Stripe Billing (not merchant of record)**: better developer experience, but the seller is us —
  VAT registration/OSS and US sales-tax obligations for a sole trader. Stripe's tax features
  calculate but do not take over liability.
- **Lemon Squeezy (MoR)**: similar model; Paddle chosen by the owner.
- **Applying webhook payloads directly as diffs**: fewer API calls, but out-of-order delivery is
  documented; fetching current state per event is simpler to get right at our volume.
- **Plan checks only in the frontend / HTTP handlers**: bypassable and racy (two tabs starting
  auctions, two invites accepted at once). Limits that relate to one auction live in the actor; the
  rest in locked transactions.
- **Polling Paddle instead of webhooks**: simpler ingress, minutes of lag after purchase; kept only
  as the nightly reconciliation.

## Consequences

- A purchase becomes visible within seconds of Paddle's webhook; if webhooks fail, reconciliation
  catches up within a day and the streamer can press "refresh subscription" (on-demand sync).
- Paddle is in the critical path for upgrades only; Paddle downtime does not affect running
  auctions or existing Pro accounts.
- Paddle holds buyer personal data as merchant of record; our processor register lists Paddle, and
  the lawyer review (M8) confirms whether Paddle acts as processor or independent controller for
  that data (ADR-0013).
- Tables: `subscriptions`, `billing_events` (kept 2 years for accounting traceability — confirm
  with the accountant/lawyer), `plan_overrides`.

## Revised 2026-11-21

Was: Pro has no live-auction limit, so the one-live-auction rule is a locked-transaction check
and "a partial unique index is not used". Changed because `SPEC.md` *Plans* settles **one live
auction at a time on both Free and Pro**, and M1-12 needs it before billing exists. The rule is now
enforced by `CREATE UNIQUE INDEX auctions_one_live_per_streamer ON auctions (streamer_id) WHERE
status = 'live'` (migration `00003`); a second create answers 409 `live_auction_exists`
([`m1-design.md`](../m1-design.md) §3, §5). If a plan ever allows more, replace the index with the
locked-transaction check described above. The 10,000-bids cap is unchanged and lives in the actor.

## Revised 2026-12-09 (M5)

The dashboard (Pro) ships in M5, before billing ([`m5-design.md`](../m5-design.md) §5.4, PD5-5,
pending the product owner). The pure entitlements function of §4 exists from M5 as
`internal/billing/plan.Compute(Input{Default, Overrides, Now})`: the newest active
`plan_overrides` row (`kind` `grant` or `trial`, `plan` `free`|`pro`, optional expiry, reason,
revocable, written only by the admin area and audited) wins, else config `PLAN_DEFAULT` (`pro`
until M9, so nothing is taken away before anyone can pay; QA runs with `free`). Dashboard routes
answer 403 `plan_required`. M9 adds the subscription as a third input; no trial is created
automatically before M9 (Q13). The moderator limit stays on `MAX_MODERATORS` until M9.
