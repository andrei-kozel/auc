# Roadmap

This is the delivery plan for **auc** (working name). Each milestone is something that can be shipped and demoed on its own.
- [`SPEC.md`](SPEC.md) says *what* the product does; its *Product decisions* section is binding.
- [`docs/architecture/`](docs/architecture/) says *how* it is built.
- [`docs/architecture/roadmap.md`](docs/architecture/roadmap.md) says when the infrastructure scales out.

**Status legend:** ⬜ not started · 🟨 in progress · ✅ done · ⏸ parked

**IDs:** every story has a stable ID (`M1-03`). Use it in branch names (`m1-03-timer`), commit messages and PR titles. IDs are never reused or renumbered; a milestone added later gets the next free number, even if it runs earlier.

## Milestones at a glance

| # | Milestone | Outcome | Depends on | Status |
| --- | --- | --- | --- | --- |
| M0 | Foundations | Repo, CI, local dev, architecture, design system, Twitch login | — | ✅ |
| M1 | Live auction core | One streamer runs an auction with manual bids, timer and top-bid winner | M0 | ✅ |
| M2 | Wheel | Weighted wheel picks a winner, random drawn on the server | M1 | ✅ |
| M3 | First integration | Twitch channel-point bids arrive in the queue with no browser open | M1 | ✅ |
| M4 | Moderators | Invite links, permissions, event log, undo and rollback | M1 | 🟨 |
| M5 | Public pages and admin | Public history and live board, streamer dashboard, admin area | M1, M3 | 🟨 |
| M9 | Billing | Free and Pro plans through Paddle, enforced on the server | M5 | ⬜ |
| M6 | AI enrichment | Links and 1–10 rule scores on incoming bids (Pro) | M3, M9 | 🟨 |
| M7 | Breadth | Dropout and battle wheels, tip services, Kick, verifiable random | M2, M3 | 🟨 |
| M8 | Launch hardening | Load-tested, DDoS protection, GDPR review, monitoring | All | ⬜ |

```mermaid
graph LR
  M0 --> M1
  M1 --> M2
  M1 --> M3
  M1 --> M4
  M1 --> M5
  M3 --> M5
  M5 --> M9
  M3 --> M6
  M9 --> M6
  M2 --> M7
  M3 --> M7
  M4 --> M8
  M6 --> M8
  M7 --> M8
  M9 --> M8
```

M2, M3 and M4 can run in parallel once M1 is done. The first target is **M0–M3**.

---

## M0 — Foundations

**Goal:** anyone can clone the repo, run it locally, log in with Twitch, and find every decision written down.

- [x] M0-01 Monorepo scaffold: `backend/` (Go), `frontend/` (Vue 3 + TS + Pinia), `docker-compose.yml`, `Makefile`
- [x] M0-02 Functional spec in `SPEC.md`, including *Product decisions*
- [x] M0-03 Architecture docs and ADRs in `docs/architecture/`
- [x] M0-04 Apply the scaffold changes recommended in [`docs/architecture/README.md`](docs/architecture/README.md) (what is left for later milestones is listed there):
    - [x] `ROLES`-based startup, ordered drain on shutdown, clear server timeouts on WebSocket upgrade
    - [x] Config: `ENV`, `ROLES`, `INSTANCE_ID`, trusted proxies (Cloudflare), allowed origins, secrets, limits
    - [x] Pure `internal/auction` domain (commands, events, apply, undo, wheel); public vs privileged response types
    - [x] Events reference a participant id; nicknames and bid messages live in separate `participants` and `bid_texts` tables, so GDPR erasure never edits the event log (ADR-0004, ADR-0013)
    - [x] Replace `internal/ws` with `internal/realtime` on `coder/websocket`
    - [x] Router groups `/api/public`, `/api/v1`, `/ws`, `/webhooks`, `/internal` + middleware
    - [x] Dependencies: pgx v5, River, goose, x/oauth2, x/time/rate, Prometheus
    - [x] Docker/compose/Makefile changes; frontend WebSocket client and generated API types
- [x] M0-05 Private GitHub repository; GitHub Actions CI: `go vet`, `go test`, `npm run lint`, `npm run type-check`, `npm run test:unit`, build both apps
    - [x] Private repository `andrei-kozel/auc`; workflow `.github/workflows/ci.yml` (jobs `backend`, `frontend`, `image`) and Dependabot; the same checks run locally with `make ci`
    - Not done: requiring the three checks on `main`. Branch protection and rulesets on private repositories need GitHub Pro (or Team), so CI runs on every push and PR but cannot block a merge. Set it up after upgrading, or if the repository becomes public.
- [x] M0-06 Database migrations tool and first migration
- [x] M0-07 Twitch OAuth login; streamer picks a unique handle at signup; no email stored
    - [x] Login, handle picker and logout checked in a real browser against the real server, through the Vite proxy, with the fake Twitch login (`make dev-login`)
    - [x] Real Twitch login works, with PKCE on (2026-11-21)
- [x] M0-08 `.env.example` and secrets handling; integration tokens encrypted at rest
- [x] M0-09 Design system in `frontend/src/shared/ui/` (tokens, base components, `/design-system` preview) from `docs/ui/`; documented in `docs/design-system.md`

**Done when:** `make dev` gives a running app with Twitch login, and CI is green on every PR.

## M1 — Live auction core

**Goal:** a streamer runs a full auction by hand. The state lives on the server and appears live in every open tab.

- [x] M1-01 Auction aggregate on the server: lots, bid records, pending queue (see *Bid data model*)
- [x] M1-02 Commands: add/rename/delete lot, add manual bid, place pending bid into lot, create lot from bid
- [x] M1-03 Server-side timer stored as an end time: start, pause, reset, ±step, ×2, set exact time; auto-extend rules
- [x] M1-04 WebSocket: snapshot on connect, then ordered deltas; reconnect with resume
- [x] M1-05 Auction board UI (desktop): lot table, totals, winning chance, search, pin, bid queue with drag-to-lot
- [x] M1-06 Split bid (amounts, %, even, `#lot`) and merge lots, with bid records preserved
- [x] M1-07 Locked-percentage lots
- [x] M1-08 End auction by top bid; auction moves to history
- [x] M1-09 Auction types (Games, Movies, Series, Anime, Videos, Other, custom)
- [x] M1-10 Save/load/import/export auctions
- [x] M1-11 Hotkeys and basic appearance settings (theme, accent colour)
- [x] M1-12 Limits: one live auction per streamer, 10,000 bids per auction
- [x] M1-13 English and Russian translations; no hard-coded UI text

**Done when:** two browser tabs show the same auction live, a server restart loses nothing, and every lot total equals the sum of its bids.

**Status (2026-11-21): done.** Built to [`docs/architecture/m1-design.md`](docs/architecture/m1-design.md) (§11 product decisions, §12 changes after review and QA). Domain, platform and frontend were reviewed independently; the realtime code was re-reviewed after merging the M0 review fixes. Two QA rounds in a real browser against the real stack passed every story and all three *Done when* checks (two tabs in sync within ~40 ms; SIGKILL and SIGTERM restarts lose nothing and the timer keeps its deadline; `/verify` and manual sums agree).
- Product decisions: lowering a lot adds a negative manual bid; ending without a winner is allowed and stays private; saves keep lot names and totals; one live auction per streamer on every plan; an auction can only end with an empty bid queue (nothing carries over); *Hide amounts* also hides chances.
- Follow-ups: an app-level WebSocket `ping`/`pong` (the client currently probes with a re-subscribe); a timer field that tells expiry from a manual stop (the client infers "time's up"); per-lot types survive export → import (today lots take the auction's type); Firefox not yet tested; GDPR note for M8 — lot names created from bid messages stay in the event log.

## M2 — Wheel

- [x] M2-01 Normal wheel weighted by lot totals
- [x] M2-02 Random drawn on the server and the result broadcast, so every client shows the same spin
- [x] M2-03 Spin settings: duration (fixed/random), dividing, centre image
- [x] M2-04 Import participants from text/file
- [x] M2-05 Winner facts (chance, price-category chance); confirm winner into history

**Done when:** the winner frequency over 10,000 simulated spins matches each lot's share of the total (statistical test in CI).

**Status (2026-11-21): done.** Built to [`docs/architecture/m2-design.md`](docs/architecture/m2-design.md) (§11 decisions, §12 changes after review and QA). The *Done when* check is stronger than asked: besides seeded χ² tests over 10,000 spins, a CI test walks every ticket through the production spin path and each lot wins exactly its share. Domain, platform and frontend were reviewed independently; two real-browser QA rounds passed every story (every tab reveals the same winner within ~30 ms, also mid-spin joiners, reduced motion and a 7 s clock skew; SIGKILL/SIGTERM mid-spin keep the result; the production build's CSP holds).
- Product decisions: confirm a spin to end the auction (re-spin allowed); spinning is blocked while the timer runs or bids wait; the own wheel list is separate from the auction and wiped 30 days after its last change; centre image is built-in or an https URL (no uploads); removing a lot from the wheel is in M7.
- Follow-ups: Firefox and Safari not tested (Safari: CSP `connect-src 'self'` for `wss:`); light theme on `/wheel` not checked; a divided lot's pieces may differ in colour.

## M3 — First integration (Twitch channel points)

- [x] M3-01 Twitch EventSub subscription for channel-point redemptions; tokens stored encrypted
- [x] M3-02 Reward management: create/update rewards ("prefix + cost"), bind rewards to the timer
- [x] M3-03 Idempotent ingestion by redemption id into the inbox; survives restarts
- [x] M3-04 Auto-add strategy (Always / When matches / Never); bid name from message or username
- [x] M3-05 Accept or refund redemptions (single and bulk: all, all except winner, all except first)
- [x] M3-06 Refund redemptions that arrive with no live auction (no holding; decided 2026-11-22)
- [x] M3-07 Integration status in the UI (active / paused / reconnecting / error)

**Done when:** a test redemption shows up within 2 s, and duplicate deliveries never double-count.

Design: [`docs/architecture/m3-design.md`](docs/architecture/m3-design.md) (§11 product decisions, 2026-11-22).

**Status (2026-11-22): done.** Built to [`docs/architecture/m3-design.md`](docs/architecture/m3-design.md) (§11 product decisions; §4–§6 record the changes made after review). Domain/engine, ingest/webhook, Twitch and frontend were reviewed independently; every High and Medium finding was fixed with a regression test. Browser QA against the real stack with a fake Twitch (`make dev-twitch`) passed all stories; a re-check after the fixes passed all 13 QA bugs and the *Done when*: p50 33 ms, p90 71 ms, max 764 ms from redemption to board; Send again, Resend, Burst 1,000 and SIGKILL mid-burst never double-count, and rows of a killed worker are delivered within about 30–45 s.
- Product decisions: no holding — a redemption with no live auction, or over the 10,000-bid cap, is refunded at once (replaces ADR-0007's hold default); removing channel-point bids (one bid, a lot, clear, load/import replace) asks each time "Refund points" or "Remove without refund", neither undoable; not Affiliate → refused, nothing stored; default auto-add *When matches*; listening paused hides the rewards; default rewards "Auction" 100/500/1,000/5,000 bound to the timer; only the login account can be connected; end dialog opens with "Accept all" preselected.
- Follow-ups:
  - Check against real Twitch with an Affiliate channel and a public HTTPS callback: the full flow, and whether revoking a replaced grant cascades to the new one (m3-design §5.2).
  - Low bugs from the QA re-check (`.worktrees/handover/m3-qa-recheck.md` is local only): QA-14 aborted integration requests log ERROR and answer 503; QA-15 the history page's refetches can hit the rate limit, and a 429 hides the banner; QA-16 focus lands outside the winner dialog after "End the auction" on `/wheel`.
  - Queue order is not guaranteed to be arrival order under concurrent delivery (documented in m3-design).
  - Stage 2: `integrations` / `redemptions` user messages are published in-process; they need the Valkey fan-out once there is more than one instance.
  - The 12-month `bid_texts` retention job (ADR-0013) still doesn't exist (M5-10).
  - `DB_MAX_CONNS` default is now 20; job workers and webhook in-flight scale from it.

Notes from the M1 code review: paid bids must arrive with `source ≠ manual` and the integration actor (their arrival is never undoable — implemented); `/webhooks/` needs its own rate limiter after the EventSub signature check (m1-design §12.1).

## M4 — Moderators

- [x] M4-01 Invite links (single use, 24 h); import Twitch channel moderators
- [x] M4-02 Permission model with presets (Helper, Moderator, Co-host) and per-permission toggles
- [x] M4-03 Enforce permissions on every server command, not only in the UI
- [x] M4-04 Event log with actor, before/after, filter by person and type
- [x] M4-05 Undo one action, with detection of dependent events
- [x] M4-06 Roll back to a point; the rollback itself can be undone
- [x] M4-07 Live "who did what" badges for the streamer
- [ ] M4-08 Moderator view works on a phone (360 px)

**Done when:** a moderator without *Delete* gets a server-side rejection, and rollback to any event reproduces that exact state.

Design: [`docs/architecture/m4-design.md`](docs/architecture/m4-design.md) (accepted; §11 product decisions, 2026-12-08).
- Progress (2026-12-09): PRs 1–10, 12 and 13 of the §9 work split are done. Moderators without *View amounts* now read the live auction with per-bid amounts masked (PR 7). The event log (PR 8): `GET /auctions/{id}/events` with names, undone flags and filters by person and category, and a *Log* panel on the board. Undo from the log (PR 9): *Undo* on an action asks before taking later dependent changes back too (dependents by an undo-only footprint, so a rename no longer drags later bids along), and more than 50 events is refused with a pointer to rollback. PR 12: "who did what" badges (5 s, on the changed lot row or bid, "Twitch" for the integration, never one's own) and the team list in the board's top bar. The moderator view (PR 13): `/mod` lists the streamers one moderates, `/mod/:handle` shows the live auction with the board components from 1024 px and a one-column phone layout (Queue, Lots, Log, Team; Leave) below; M4-08 stays open until it is checked on a real phone.
- Rollback, domain (PR 10, 2026-12-09): `rollback{toSeq, seenSeq}` is decided in `internal/auction` (`PrepareRollback`, the P5 carve-outs, `RolledBack`/`RollbackReverted`, undo of a rollback, the `rolled_back` refusal, `DescribeRollback`), covered by a property test and `FuzzRollback`. Rollback, engine and UI (PR 11, 2026-12-09): the engine prepares `state(N)` outside the actor (nearest snapshot, then the log streamed; one preparation per auction, two per instance, else `busy`; cached 60 s so preview then confirm reads the log once) and binds it into the command; `GET …/rollback-preview?toSeq=` (with the names of the people whose actions it reverts) and `GET …/state?atSeq=`; `/verify` decides every rollback that is not undone again; rollback rate limit (2, then 1 per 10 s per user) and preview/state reads (1 per 2 s per user, burst 3); log entries carry `rolledBackBy`. Benchmark (10,000 bids, 50,000 events, `rollback{toSeq: 1}`): p99 0.84 s, peak heap 21 MB for one rollback; the actor answers other commands in < 100 ms during the preparation (asserted in CI). On the board and the moderator view: "Roll back to here" on a log action (Roll back + Undo others) with the preview dialog; a conflict previews again; the undo hints open the rollback preview or undo the rollback.
- Browser QA of §10.3 (2026-12-31): every row passes in emulation, after four fixes (settling as a Co-host, undo marks on older log pages, no Log for moderators after the end, expiring invites). Only the real phone of M4-08 is left.
- Every preset includes *View amounts* (PD-25, 2026-12-09); the streamer can switch it off per moderator. Such a moderator cannot split bids (`queue.split` takes amounts); acceptable for now.
- Product decisions: new *Roll back* permission (Co-host only); rollback restores lots, bids, queue and name/type exactly, except that channel-point bids that arrived since go to the queue and refunded or removed ones stay removed; it never touches the timer, the wheel spin or lot numbering, and is refused if someone acted since the preview; removing channel-point bids (refund or not) needs *Refunds*, which also covers the end-of-auction settle dialog; imported Twitch moderators get Helper and activate on first login (one-time consent, no stored token, pending ones forgotten after 30 days); no moderator limit until M9; moderators see the live auction and its log only, follow the streamer's *Hide amounts*, and can leave; badges for everyone, 5 s.

## M5 — Public pages, dashboard and admin

- [x] M5-01 Public history `/@handle`: auction list, detail, winners, links
- [x] M5-02 Public live board `/@handle/live`: polled snapshot cached at Cloudflare; totals can be hidden; no per-person amounts
- [x] M5-03 Most active participants and most popular lots (matched by link)
- [x] M5-04 Visibility rules: amounts never public; nickname list off by default; private page; hidden auctions
- [x] M5-05 Streamer dashboard (Pro): auction count, totals, active viewers, popular lots per type, winners, activity heatmap
- [x] M5-06 Viewer profile (streamer-only): one viewer's bids across auctions
- [x] M5-07 Report link on public pages; profanity filter on lot names and nicknames (streamer can switch off)
- [x] M5-08 Admin area: user lookup, plan and trial changes, blocking, reports, erasure requests, audit log
- [x] M5-09 GDPR erasure: nickname → "Anonymous" everywhere, messages deleted, amounts kept, logged
- [x] M5-10 Retention job: bid messages deleted after 12 months
- [ ] M5-11 Test public page load from Russia through Cloudflare; decide on mitigation if throttled
- [ ] M5-12 Public pages, dashboard and moderator view checked at 360 px

**Done when:** repeat visits to public pages are served from Cloudflare with no backend hit, and dashboard figures reconcile with the raw bid records.

Design: [`docs/architecture/m5-design.md`](docs/architecture/m5-design.md) (accepted; §13 product decisions, 2026-12-31).
- Progress (2026-12-31): the code of M5-01 to M5-10 is merged (PRs #30, #32, #33, #35, #36, #39). Browser QA of §12.3 (2026-12-31): M5-01 to M5-10 pass, after fixes that mostly connect the parts (admin plan grants, erasure and blocking now reach the dashboard and running auctions). M5-11 needs Cloudflare in front of staging and Russian networks; M5-12 has its Playwright suite (§10.2) and still needs real phones.

## M9 — Billing

- [ ] M9-01 Register the enskild firma; Paddle seller account approved
- [ ] M9-02 Plans: Free and Pro (€4/month, €40/year), 14-day trial for new streamers
- [ ] M9-03 Paddle checkout and customer portal; webhooks (signed, idempotent) update subscription state
- [ ] M9-04 Plan limits enforced on the server: integrations, moderators, AI-checked bids, dashboard, verifiable random
- [ ] M9-05 Upgrade prompts and plan page in the UI
- [ ] M9-06 Terms of service and privacy policy published
- [ ] M9-07 Downgrade to Free: the streamer picks which moderator stays active, else the longest-serving one; the others are paused; live auctions are not affected

**Done when:** a test subscription unlocks Pro within seconds of payment, and a cancelled one falls back to Free at the end of the period.

## M6 — AI enrichment (Pro)

- [x] M6-01 Check the terms and APIs of catalogue sources (Steam, Epic, Shikimori, MyAnimeList, Kinopoisk, IMDb, TMDB, HowLongToBeat) and choose the allowed list: Wikidata and Steam's app list ([`m6-design.md`](docs/architecture/m6-design.md) §4)
- [ ] M6-02 Eval on real bid messages to choose the Claude and OpenAI models; set the monthly AI-checked-bid count for Pro
- [x] M6-03 Identify title and type from the message text only (no nickname sent), with confidence
- [x] M6-04 Look up links from the allowed sources
- [x] M6-05 Rule editor: hard rules and weighted soft rules per auction type
- [x] M6-06 Score 1–10 with per-rule reasons; thresholds for auto-add, review and reject
- [x] M6-07 Review queue UI; override with an audit entry
- [x] M6-08 Cache per title; fall back to the manual queue on failure, timeout or used-up allowance
- [x] M6-09 Every bid with a message is checked, also those added by hand; the title replaces the message (kept on hover or tap) and every bid has a link ([`m6-design.md`](docs/architecture/m6-design.md) §8)

**Done when:** a bid is never lost or blocked by an AI failure, and on a labelled test set of bid messages the scores agree with the streamer's rules.

## M7 — Breadth

Design of M7-01, M7-02 and M7-03: [`docs/architecture/m7-wheels-design.md`](docs/architecture/m7-wheels-design.md) (2026-12-31).
- Decisions (2026-12-31): verifiable random is our own, without random.org; StreamElements, Streamlabs, Ko-fi and Kick start when their developer accounts exist; Donation Alerts, DonatePay and VK wait for the lawyer.
- QA (2026-12-31): five testers went over the whole app in real browsers on local stacks (wheels, live auction and channel points, moderators, public pages and admin, AI and settings), with a fake Twitch. Found and fixed, among others: AI verdicts that skipped rules or compared numbers wrongly, webhook bursts refused at 10 at a time, open redemptions lost after a forced disconnect, a wheel result that a second key press threw away, and the log telling a result before the wheel stopped.
- Not covered by that QA: real Twitch with an Affiliate channel, real phones, Safari and Firefox.
- Known: a reconnect after a disconnect resets a custom reward prefix to "Auction".

- [x] M7-01 Dropout wheel (simulated and classic)
- [x] M7-02 Battle Royale wheel with grouping
- [x] M7-03 Verifiable random (our own sealed numbers and public tickets, Pro)
- [ ] M7-04 StreamElements tips
- [ ] M7-05 Streamlabs tips
- [ ] M7-06 Donation Alerts
- [ ] M7-07 Kick channel points and Kick login
- [ ] M7-08 Ko-fi
- [ ] M7-09 DonatePay
- [ ] M7-10 VK Video Live and VK ID login
- [ ] M7-11 The rest (Donli, Donate Helper, DonateX, IHAQ, MemeAlerts, Tourniquet) as demand shows

## M8 — Launch hardening

- [ ] M8-01 Load tests at the capacity targets in `docs/architecture/capacity.md`
- [ ] M8-02 Cloudflare Pro: WAF and rate rules in front of all public traffic; origin accepts Cloudflare only
- [ ] M8-03 Rate limits per IP, user and streamer; WebSocket connection caps
- [ ] M8-04 Monitoring: Grafana Cloud (EU) metrics and alerts; GlitchTip errors with personal data scrubbed; alerts to Telegram
- [ ] M8-05 Zero-downtime deploys that keep live auctions and timers running
- [ ] M8-06 Backups and a tested restore (Managed PostgreSQL), with an encrypted copy in Azure storage in the EU
- [ ] M8-07 Security review (auth, token storage, permissions)
- [ ] M8-09 Product name **Bidspin** (chosen 2026-12-31, `docs/naming.md`): trademark search, register bidspin.gg and bidspin.app, then rename module paths and UI
- [ ] M8-08 GDPR review by a lawyer: privacy policy, records of processing, DPAs with UpCloud, Cloudflare, Anthropic, Paddle, Grafana Labs, Microsoft Azure
- [ ] M8-10 Handle change: once every 90 days; the old address redirects and stays reserved for 90 days

---

## Parked (not in v1)

| Feature | Why parked |
| --- | --- |
| OBS overlays | Replaced by the public live board |
| Video requests | Separate product area; low priority |
| Marble auction | Niche |
| Lucky-bid wheel | Niche |
| Desktop app | Web app is enough |
| Crypto payments | VAT and sanctions complexity |
| Viewer login to see one's own amounts | More pages and privacy work; revisit after launch |
| Public API with personal tokens | After M8, Pro only, with its own rate limit |
| Custom streamer themes | After launch, Pro |

## Open questions

| Question | Blocks | Owner |
| --- | --- | --- |
| Does Cloudflare honour a 1-second edge cache on Free/Pro, and how fast is it from Russia? | M5 | test in M5-11 |
| Which catalogue sources are allowed by their terms? | M6 | M6-01 |

## How to use this file

- Tick a story when its PR is merged, and update the milestone status in the table.
- New work goes in as a story under the right milestone with the next free ID. Never reuse an ID.
- A decision that changes the plan updates `SPEC.md` *Product decisions* and, if architectural, gets an ADR in `docs/architecture/adr/`.
