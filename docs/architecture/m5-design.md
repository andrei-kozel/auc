# M5 "Public pages, dashboard and admin" — binding design

Status: **accepted** (binding for M5; the product owner accepted every recommendation of §13 on
2026-12-31) · Date: 2026-12-09 · Stories: `ROADMAP.md` §M5 (M5-01…M5-12)
Builds on: [`m1-design.md`](m1-design.md), [`m2-design.md`](m2-design.md),
[`m3-design.md`](m3-design.md), [`m4-design.md`](m4-design.md) (template; PD-11, PD-16, PD-25),
ADR-0001/0002/0004/0005/0009/0011/0012/0013, `SPEC.md` "Public auction history", "Streamer
dashboard", "Who sees what", "Plans", "Personal data", "Operations", `security.md` "Admin area",
"Reports", "Public history scraping".
Revised ADRs: 0005, 0009, 0011, 0012, 0013 ("Revised 2026-12-09 (M5)" notes). Updated when §13
was decided (2026-12-31): `SPEC.md` *Product decisions* (new "Public pages and admin" block), `security.md`
(§12 here), `README.md` Q9/Q11/Q13/Q15/Q18/Q19.

Four engineers build against this document in parallel. A shape listed here changes only with
this file in the same PR.

**Contents:** 1 Scope, rules, what exists · 2 Read models and migration `00013` · 3 Public pages
(M5-01…M5-04) · 4 Caching at Cloudflare · 5 Dashboard and viewer profile (M5-05, M5-06) ·
6 Reports and profanity (M5-07) · 7 Admin area (M5-08) · 8 GDPR erasure and retention (M5-09,
M5-10) · 9 Frontend · 10 Russia and 360 px (M5-11, M5-12) · 11 Work split · 12 Tests and QA ·
13 Product decisions · 14 Docs that change

---

## 1. Scope, rules, what exists

### 1.1 Scope

| In M5 | Deferred |
| --- | --- |
| Public history `/@handle`: auction list (filters: date range, type, nickname), auction detail, winners, links | Viewers claiming their nickname by Twitch login (SPEC open question) |
| Public live board `/@handle/live`: polled snapshot, cached 1 s at Cloudflare | Wheel spin animation on the public board; the pending queue in public |
| Most active participants, most popular lots (matched by link, else by name) | Substring/fuzzy nickname search (`pg_trgm`) — exact match only (PD5-9) |
| Visibility: amounts never public; nicknames off by default; private page; hidden auctions; per-nickname hiding | Handle changes and redirects (Q17) |
| Streamer dashboard (Pro) with exact figure definitions; read by moderators with *View amounts* | Logs of ended auctions for moderators (PD-16 stays) |
| Viewer profile (streamer only) | Streamer deleting an auction from history (SPEC `/history` "delete") |
| Report link + form (Turnstile), profanity filter (en + ru) with the streamer's switch | Auto-hiding by report count (never, `security.md`) |
| Admin area on its own host: user lookup, plan/trial overrides, blocking, reports queue, privacy requests (erasure, access export), audit log | Billing anomalies from Paddle (M9); suppression list for erased source ids (M8 review, PD5-16) |
| GDPR erasure job, `erasure_log`; daily retention job (bid messages 12 months, closed reports, audit 2 years) | Erasing lot names that were created from bid messages (M1 follow-up; M8 GDPR review) |
| Entitlements function with admin overrides; `PLAN_DEFAULT` until M9 (PD5-5) | Paddle subscriptions, trial at signup (M9) |
| M5-11 probe scripts and bundle budget in the repo; M5-12 Playwright layout suite | The Russia measurement itself and Cloudflare dashboard setup (by hand, §10) |

Rules R1–R5 (M1), W1–W3 (M2), I1–I6 (M3), P1–P6 (M4) carry over. New rules:

- **V1** Public responses are built only in `httpapi/dto/public.go` builders from read-model rows
  (history) or the actor's public snapshot (live) plus `PublicSettings`. Public DTO types have **no
  field** that can hold a per-person amount, a bid message, a bid id, a participant id, an external
  id, a currency or a user id; a reflection test enforces a field allow-list (§12.2).
- **V2** A public response is a pure function of `(path, canonical query)` and server state: no
  cookies read, no per-user variation, never `Set-Cookie`; the origin rejects unknown or
  non-canonical query parameters with 400 before any database work. Because Cloudflare's cache key
  only includes the allow-listed parameters (§4.2) to block cache busting, a request with extra
  parameter names that hits a warm edge cache receives the cached canonical 200 (cache-miss
  requests reach the origin and return 400).
- **V3** Every write that can change a public response inserts its purge tag (`s:{handle}`) into
  `cdn_purges` **in the same transaction** as the write (§4.3). No other code calls Cloudflare.
- **V4** History read models are derived only from an ended auction's final snapshot (which equals
  the replay of its log, proven by `/verify`). They hold participant ids, never nicknames or
  messages; they are rebuildable at any time (idempotent projection with a version).
- **V5** Every dashboard figure is defined over the read-model rows (§5.2), and a Go reference
  implementation over the final snapshots must produce the same numbers (CI, §12.1). That is the
  meaning of "reconcile with the raw bid records".
- **V6** Admin writes, and admin reads of personal data, commit in the same transaction as their
  `admin_audit` row. Admin endpoints answer only on the admin host.
- **V7** Erasure edits `participants`, `bid_texts` and `inbox.raw` only, and writes `erasure_log`.
  It never edits `auction_events`, snapshots or read models (they hold ids, V4).
- **V8** The streamer and moderators always see raw values. Visibility switches and the profanity
  filter apply only to anonymous public responses.

### 1.2 What exists today (checked in the code, 2026-12-09)

| Area | Today | M5 changes |
| --- | --- | --- |
| Migrations | `00001`…`00012` (`00012_presets_view_amounts.sql`) | `00013_public_admin.sql` (§2). If M4 PR 11 adds a migration first, this one takes the next number |
| Ended auctions | `auctions` row with summary columns (`winner_*`, `lot_count`, `bid_count`, `total`, `final_seq`), written by `engine/store.go updateSummary`; final snapshot (`auction.Auction`, all lots and bid records, queue empty) in `auction_snapshots` at `final_seq`, older snapshots deleted, in the same commit | read models projected from that snapshot (§2.2); `public_hidden`, `history_version`, `participant_count` columns |
| Ended-auction reads | `GET /api/v1/auctions?status=ended` (streamer, keyset by `ended_at, id`), `GET /api/v1/auctions/{id}` from the final snapshot (`engine.State`), streamer only for ended (PD-16) | unchanged; list gains `hidden` |
| End hook | `engine.Options.OnAuctionChange(streamerID, auctionID, "ended")`, wired in `app.go` to a realtime `auction` message | also enqueues `history.project` (no engine change) |
| Public API | `GET /api/public/s/{handle}` (`auth.Handler.PublicStreamer`, canonical handle only, `publicCache` sets `Cache-Control: public, max-age=60` and `Cloudflare-CDN-Cache-Control: …, stale-while-revalidate=600, stale-if-error=86400`); group has per-IP limiter, 1 KB body, 2 s timeout, no session middleware | history, live, participants, lots endpoints; tags (§4) |
| Public DTOs | `dto.PublicLot`, `dto.PublicView`, `NewPublicLot` (totals and contributors switchable); no public live snapshot anywhere in `internal/engine` | `dto/public.go` (§3.6); actor public snapshot (§3.3) |
| Participants | `participants(streamer_id, source, source_user_key, nickname, erased_at)`; keys: Twitch user id (`ingest.go`), `name:<lower>` for typed names, `user:<userId>` for the streamer's/moderators' own manual bids (`auction.UserParticipantKey`) | nickname index; erasure rewrites `name:` keys (PD5-16) |
| Bid messages | `bid_texts(bid_id, streamer_id, auction_id, participant_id, message, received_at, expires_at = received_at + 12 months)`, index on `expires_at`; **no job deletes them** | retention job (M5-10) |
| Retention jobs | `auth.session_cleanup` (6 h), `wheel.expire` (24 h), `inbox.cleanup` (nulls `inbox.raw` after 14 days), `moderators.cleanup` | `privacy.retention` (daily) |
| Admin | `users.role IN ('user','admin')`; `api admin grant <user-id\|@handle>` CLI (`cmd/api/main.go`, logs an audit line); `auth.User.IsAdmin()`; no admin routes, no `ADMIN_BASE_URL` config, no `admin_audit` | admin host, sessions, API, SPA entry (§7) |
| Sessions | `sessions(token_hash, user_id, created_at, last_seen_at, expires_at, ua_summary)`, 30-day sliding, 30 s in-process cache (`auth.Sessions`) | `kind` column (`app`\|`admin`); blocked users get no session |
| Plans | none: `auction.Entitlements{MaxBids, MaxLots}` from config; `MAX_MODERATORS` (PD-11) | `internal/billing/plan` with overrides (§5.4) |
| Settings | `streamer_settings.settings` jsonb: timer, display (`showChances`, `hideAmounts`, …), types, wheel, bids | separate `public_settings` table (§3.2) |
| Frontend | routes `/`, `/mod`, `/mod/:handle`, `/wheel`, `/account`, `/history`, `/history/:id`, `/redemptions`, `/settings`, `/invite`, `/login`, `/onboarding/handle`; catch-all → `/`; guards only load `/me` for routes with auth meta; one Vite entry; CSP as a `<meta>` (`vite.config.ts`) | public routes, dashboard, privacy pages, admin entry (§9) |
| Hosting | staging on Azure Container Apps behind its own ingress (no Cloudflare); `deploy/staging/Caddyfile` sends HTML `no-cache`, `/assets/*` immutable | edge headers for HTML (§4.4); Cloudflare only by hand (§10) |
| Tests | Vitest unit tests; no browser e2e tool in `frontend/package.json` | Playwright layout suite (M5-12, PD5-26) |

**What M4 means for M5.** PD-16 ("moderators see the live auction and its log only; history
becomes public in M5"): moderators read history through the public pages like everyone, and the
dashboard with *View amounts* (SPEC); the private `/history` list and viewer profiles stay
streamer-only. Since PD-25 every preset has *View amounts*, so by default every moderator can read
the dashboard; the streamer switches it off per moderator. The event log keeps living as long as
its auction (m4-design §7.2); M5 adds no expiry for it. M4 PR 11 (rollback engine and UI) touches
`internal/engine`; M5's engine steps wait for it (§11.3).

---

## 2. Read models and migration `00013` (engineer B writes the file on day 1)

### 2.1 Why read models

Ended auctions exist only as a final snapshot (one JSON document of up to ~3 MB at 10,000 bids).
Public lists, rankings, popular lots and the dashboard aggregate across many auctions; decoding
snapshots per request is impossible at the scale in `capacity.md`. So each ended auction is
projected once into three tables keyed by ids (V4). Names are joined at read time from
`participants` (erasure needs no redaction pass, V7).

### 2.2 Projection (`internal/history`)

- **Trigger.** `app.go`'s `OnAuctionChange` hook, on `"ended"`, starts a goroutine that inserts
  River job `history.project{auctionId}` (unique by args for 1 h; 5 s timeout; errors logged).
  The hook must not block (engine contract). Safety net: periodic `history.sweep` every 5 min
  inserts jobs for `status = 'ended' AND (history_version IS NULL OR history_version <
  history.Version)` (≤ 500 per run, oldest first). The sweep also does the **backfill** of auctions
  ended before M5 and re-projection after a version bump.
- **Builder (A, pure).** `history.Build(a auction.Auction, staff func(participantID string) bool)
  (Rows, error)`: requires `a.Status == ended` and an empty queue; computes per lot `total`,
  `effective` (`auction.Effective`), `place`, `won`, `bid_count`, `bidder_count`, `lot_key`; per
  bid one row; per participant one row. Deterministic; no I/O.
- **Worker (B).** `history.project`: load the final snapshot (`auction_snapshots` at
  `auctions.final_seq`), load `staff` (participants of the streamer whose `source = 'manual' AND
  source_user_key LIKE 'user:%'`), `Build`, then **one transaction**: `DELETE` the auction's rows
  in the three tables; `COPY` the new rows (`pgx.CopyFrom`); `UPDATE auctions SET history_version
  = $v, participant_count = $n WHERE id = $1`; `INSERT INTO cdn_purges (tag) VALUES ('s:'||handle)
  ON CONFLICT DO NOTHING`. Idempotent; a retried job produces the same rows.
- **Version.** `history.Version = 1`; bump it when `Build` changes; the sweep re-projects.
- **Reconcile job (B).** Nightly `history.reconcile`: for every auction ended in the last 26 h plus
  20 random older ones, compare per lot `Σ history_bids.amount` = `history_lots.total` =
  snapshot lot total, and `Σ history_lots.total = auctions.total`. A mismatch increments
  `auc_history_mismatch_total`, logs the auction id, and re-projects it. Alert on > 0.

Definitions used by `Build` (and by the dashboard, §5.2):

| Term | Definition |
| --- | --- |
| `place` | rank of the lot by `effective` descending, ties by `number` ascending; 1-based |
| `won` | `lot.id == a.Winner.LotID` (method `topBid` or `wheel`) |
| `text_key` | `bid.SplitGroupID` if set, else `bid.ID` (the `bid_texts` key; one original bid) |
| `bid_count` (lot) | distinct `text_key` among the lot's bids |
| `bidder_count` (lot) | distinct non-staff `participant_id` among the lot's bids |
| `staff` | the participant is `user:<id>` (the streamer's or a moderator's own manual bids, e.g. *Add cost*) |
| `lot_key` | §2.3 |
| `participant_count` (auction) | distinct non-staff participants with ≥ 1 bid record |
| duration | `ended_at − created_at` (wall clock, PD5-25) |
| winner chance | `Winner.Effective / Winner.PoolTotal`, as basis points rounded half up; absent when `PoolTotal = 0` |

### 2.3 Lot key (popular lots "matched by link")

`history.LotKey(l auction.Lot) string` (A, pure):

1. If the lot has links: take the links sorted by `(kind, url)`, the first one whose URL parses as
   `http(s)`; normalise: lower-case scheme and host, strip `www.`/`m.`, drop query (except
   `v` for `youtube.com/watch`), fragment and trailing `/`; known stores reduce to an id:
   `store.steampowered.com/app/<id>/…` → `steam:<id>`, `myanimelist.net/anime/<id>/…` →
   `mal:<id>`, `shikimori.*/animes/<z?id>-…` → `shikimori:<id>`, `imdb.com/title/<tt…>` →
   `imdb:<tt…>`, `themoviedb.org/(movie|tv)/<id>` → `tmdb:<kind>:<id>`, `youtu.be/<id>` and
   `youtube.com/watch?v=<id>` → `youtube:<id>`; any other → `url:<host><path>`.
2. Else `name:` + the name lower-cased (Unicode), NFKC, `ё`→`е`, every run of non-letters and
   non-digits replaced by one space, trimmed. Empty → `lot:<id>` (never merged).

The key is ≤ 300 bytes (longer: `sha256:` + hex of the key). Table test with ≥ 30 cases (two
"Silksong" spellings with the same Steam link → one key; Steam URL with and without slug → one).

### 2.4 Migration `backend/internal/migrations/sql/00013_public_admin.sql`

New tables are created valid. Changes to existing tables are nullable columns, columns with a
constant default (metadata-only since PostgreSQL 11), and indexes built in the migration
transaction (no production data yet; `participants` and `auctions` are small in staging).

```sql
-- M5 Public pages, dashboard and admin (m5-design §2). Read models hold ids only; nicknames
-- are joined from participants at read time, so erasure never edits them (ADR-0013, V4, V7).

-- +goose Up
ALTER TABLE users
    ADD COLUMN blocked_at     timestamptz,
    ADD COLUMN blocked_reason text CONSTRAINT users_blocked_reason_len CHECK (char_length(blocked_reason) <= 500);

-- Admin sessions live on the admin host with their own cookie (m5-design §7.2).
ALTER TABLE sessions ADD COLUMN kind text NOT NULL DEFAULT 'app'
    CONSTRAINT sessions_kind_check CHECK (kind IN ('app', 'admin'));

ALTER TABLE auctions
    ADD COLUMN public_hidden     boolean NOT NULL DEFAULT false,
    ADD COLUMN history_version   smallint,     -- NULL = not projected yet
    ADD COLUMN participant_count integer;      -- set by the projection
CREATE INDEX auctions_public_idx ON auctions (streamer_id, ended_at DESC, id DESC)
    WHERE status = 'ended' AND NOT public_hidden;
CREATE INDEX auctions_public_type_idx ON auctions (streamer_id, type, ended_at DESC, id DESC)
    WHERE status = 'ended' AND NOT public_hidden;
CREATE INDEX auctions_projection_idx ON auctions (ended_at) WHERE status = 'ended';

-- Exact, case-insensitive nickname lookups (public filter, dashboard search, admin).
CREATE INDEX participants_nickname_idx ON participants (streamer_id, lower(nickname) text_pattern_ops);

CREATE TABLE public_settings (
    streamer_id         uuid PRIMARY KEY REFERENCES streamers (user_id) ON DELETE CASCADE,
    version             integer NOT NULL CONSTRAINT public_settings_version_positive CHECK (version > 0),
    private             boolean NOT NULL DEFAULT false,
    show_nicknames      boolean NOT NULL DEFAULT false,  -- ADR-0013 §6: off by default
    show_live_totals    boolean NOT NULL DEFAULT true,   -- PD5-2
    show_history_totals boolean NOT NULL DEFAULT false,  -- PD5-2 (Q18)
    profanity_filter    boolean NOT NULL DEFAULT true,
    updated_at          timestamptz NOT NULL DEFAULT now()
);

-- Nicknames and lot names hidden from public pages, by the streamer or by an admin (report).
CREATE TABLE public_redactions (
    id             uuid PRIMARY KEY,
    streamer_id    uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    kind           text NOT NULL CONSTRAINT public_redactions_kind_check CHECK (kind IN ('participant', 'lot')),
    participant_id uuid,
    auction_id     uuid,
    lot_id         uuid,
    by_admin       boolean NOT NULL DEFAULT false,      -- the streamer cannot lift an admin's
    created_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT public_redactions_shape CHECK (
        (kind = 'participant' AND participant_id IS NOT NULL AND auction_id IS NULL AND lot_id IS NULL)
     OR (kind = 'lot' AND participant_id IS NULL AND auction_id IS NOT NULL AND lot_id IS NOT NULL)),
    CONSTRAINT public_redactions_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT public_redactions_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE
);
CREATE UNIQUE INDEX public_redactions_participant_key ON public_redactions (streamer_id, participant_id) WHERE kind = 'participant';
CREATE UNIQUE INDEX public_redactions_lot_key ON public_redactions (auction_id, lot_id) WHERE kind = 'lot';

-- Read models (§2.2). Rows of an auction are replaced as a whole by history.project.
CREATE TABLE history_lots (
    auction_id   uuid NOT NULL,
    lot_id       uuid NOT NULL,
    streamer_id  uuid NOT NULL,
    ended_at     timestamptz NOT NULL,
    number       integer NOT NULL,
    name         text NOT NULL,
    type         text NOT NULL,            -- lot.Type, else the auction's type
    links        jsonb NOT NULL DEFAULT '[]',
    lot_key      text NOT NULL CONSTRAINT history_lots_key_len CHECK (octet_length(lot_key) <= 300),
    total        bigint NOT NULL,
    effective    bigint NOT NULL,
    place        integer NOT NULL CONSTRAINT history_lots_place_positive CHECK (place > 0),
    won          boolean NOT NULL,
    bid_count    integer NOT NULL,
    bidder_count integer NOT NULL,
    PRIMARY KEY (auction_id, lot_id),
    CONSTRAINT history_lots_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE
);
CREATE INDEX history_lots_key_idx ON history_lots (streamer_id, type, lot_key);
CREATE INDEX history_lots_place_idx ON history_lots (auction_id, place);

CREATE TABLE history_bids (
    auction_id      uuid NOT NULL,
    bid_id          uuid NOT NULL,
    streamer_id     uuid NOT NULL,
    lot_id          uuid NOT NULL,
    participant_id  uuid NOT NULL,
    text_key        uuid NOT NULL,
    source          text NOT NULL,
    amount          bigint NOT NULL,       -- may be negative (manual set-amount correction)
    original_amount bigint,
    currency        text,
    staff           boolean NOT NULL,
    created_at      timestamptz NOT NULL,
    ended_at        timestamptz NOT NULL,
    PRIMARY KEY (auction_id, bid_id),
    CONSTRAINT history_bids_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT history_bids_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE
);
CREATE INDEX history_bids_participant_idx ON history_bids (streamer_id, participant_id, created_at DESC, bid_id DESC);
CREATE INDEX history_bids_time_idx ON history_bids (streamer_id, ended_at, created_at);

CREATE TABLE history_participants (
    auction_id     uuid NOT NULL,
    participant_id uuid NOT NULL,
    streamer_id    uuid NOT NULL,
    ended_at       timestamptz NOT NULL,
    auction_type   text NOT NULL,
    bids           integer NOT NULL,       -- distinct text_key
    amount         bigint NOT NULL,
    lots           integer NOT NULL,
    won            boolean NOT NULL,       -- has a bid record in the winning lot
    staff          boolean NOT NULL,
    PRIMARY KEY (auction_id, participant_id),
    CONSTRAINT history_participants_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT history_participants_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE
);
CREATE INDEX history_participants_streamer_idx ON history_participants (streamer_id, participant_id, ended_at DESC);
CREATE INDEX history_participants_time_idx ON history_participants (streamer_id, ended_at) WHERE NOT staff;

-- Cloudflare purge queue, coalesced per tag (m5-design §4.3).
CREATE TABLE cdn_purges (
    tag       text PRIMARY KEY CONSTRAINT cdn_purges_tag_len CHECK (char_length(tag) BETWEEN 1 AND 64),
    queued_at timestamptz NOT NULL DEFAULT now()
);

-- Plans before M9 (ADR-0012, revised M5): admin grants and trials; M9 adds subscriptions.
CREATE TABLE plan_overrides (
    id         uuid PRIMARY KEY,
    user_id    uuid NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    kind       text NOT NULL CONSTRAINT plan_overrides_kind_check CHECK (kind IN ('grant', 'trial')),
    plan       text NOT NULL CONSTRAINT plan_overrides_plan_check CHECK (plan IN ('free', 'pro')),
    starts_at  timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,                      -- NULL = no end
    reason     text NOT NULL CONSTRAINT plan_overrides_reason_len CHECK (char_length(reason) BETWEEN 1 AND 500),
    created_by uuid REFERENCES users (id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    revoked_at timestamptz,
    revoked_by uuid REFERENCES users (id) ON DELETE SET NULL,
    CONSTRAINT plan_overrides_period CHECK (expires_at IS NULL OR expires_at > starts_at)
);
CREATE INDEX plan_overrides_user_idx ON plan_overrides (user_id, created_at DESC) WHERE revoked_at IS NULL;

-- Public Report link (security.md "Reports"). No reporter IP or identity is stored.
CREATE TABLE reports (
    id          uuid PRIMARY KEY,
    streamer_id uuid REFERENCES streamers (user_id) ON DELETE CASCADE,
    target_kind text NOT NULL CONSTRAINT reports_target_kind_check
                CHECK (target_kind IN ('page', 'live', 'auction', 'lot', 'nickname')),
    auction_id  uuid,                           -- no FK: the report outlives a deleted auction
    lot_number  integer,
    target_text text CONSTRAINT reports_target_text_len CHECK (char_length(target_text) <= 200),
    category    text NOT NULL CONSTRAINT reports_category_check
                CHECK (category IN ('offensive', 'impersonation', 'other')),
    message     text NOT NULL DEFAULT '' CONSTRAINT reports_message_len CHECK (char_length(message) <= 1000),
    locale      text NOT NULL DEFAULT 'en' CONSTRAINT reports_locale_check CHECK (locale IN ('en', 'ru')),
    status      text NOT NULL DEFAULT 'open' CONSTRAINT reports_status_check CHECK (status IN ('open', 'actioned', 'dismissed')),
    resolution  text CONSTRAINT reports_resolution_check
                CHECK (resolution IN ('dismiss', 'hide_lot_name', 'hide_nickname', 'block_streamer')),
    resolved_by uuid REFERENCES users (id) ON DELETE SET NULL,
    resolved_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT reports_resolved_shape CHECK ((status = 'open') = (resolved_at IS NULL))
);
CREATE INDEX reports_open_idx ON reports (created_at) WHERE status = 'open';
CREATE INDEX reports_target_idx ON reports (streamer_id, target_kind, auction_id, lot_number);
CREATE INDEX reports_closed_idx ON reports (resolved_at) WHERE status <> 'open';

-- Privacy requests (ADR-0013 §2). Personal fields are nulled 30 days after closing (PD5-18).
CREATE TABLE privacy_requests (
    id                uuid PRIMARY KEY,
    kind              text NOT NULL CONSTRAINT privacy_requests_kind_check CHECK (kind IN ('erasure', 'access')),
    status            text NOT NULL DEFAULT 'open' CONSTRAINT privacy_requests_status_check
                      CHECK (status IN ('open', 'running', 'done', 'rejected', 'failed')),
    status_token_hash bytea NOT NULL CONSTRAINT privacy_requests_token_len CHECK (octet_length(status_token_hash) = 32),
    handles           text[],                       -- ≤ 10, as typed
    nicknames         text[],                       -- ≤ 10, as typed
    details           text CONSTRAINT privacy_requests_details_len CHECK (char_length(details) <= 1000),
    twitch_user_id    text,                         -- proven by logging in (PD5-15)
    requester_user_id uuid REFERENCES users (id) ON DELETE SET NULL,
    scope             uuid[],                       -- participant ids chosen by the admin
    decided_by        uuid REFERENCES users (id) ON DELETE SET NULL,
    decision_reason   text CONSTRAINT privacy_requests_reason_len CHECK (char_length(decision_reason) <= 500),
    created_at        timestamptz NOT NULL DEFAULT now(),
    closed_at         timestamptz,
    redacted_at       timestamptz                   -- personal fields nulled
);
CREATE INDEX privacy_requests_open_idx ON privacy_requests (created_at) WHERE status IN ('open', 'running', 'failed');
CREATE INDEX privacy_requests_closed_idx ON privacy_requests (closed_at) WHERE closed_at IS NOT NULL AND redacted_at IS NULL;

-- ADR-0013 §1: participant ids and scope, never the erased nickname. Kept for the life of the
-- service; also appended to an independent durable erasure log outside the database (e.g. backup
-- object storage) so a point-in-time restore to before an erasure can replay every later erasure
-- before taking traffic (see §8.2).
CREATE TABLE erasure_log (
    id               uuid PRIMARY KEY,
    request_id       uuid REFERENCES privacy_requests (id) ON DELETE SET NULL,
    participant_id   uuid NOT NULL,                 -- no FK: survives the participant
    streamer_id      uuid NOT NULL,
    messages_deleted integer NOT NULL,
    executed_by      uuid,                          -- admin user id; no FK
    executed_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX erasure_log_participant_idx ON erasure_log (participant_id);

-- Admin audit (security.md): append-only for the application, 2 years.
CREATE TABLE admin_audit (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    admin_id    uuid,                                -- no FK: kept after the account goes
    action      text NOT NULL,                       -- e.g. user.view, plan.grant, user.block, report.resolve
    target_kind text NOT NULL,                       -- user | report | privacy_request | plan_override | audit
    target_id   text NOT NULL DEFAULT '',
    reason      text NOT NULL DEFAULT '' CONSTRAINT admin_audit_reason_len CHECK (char_length(reason) <= 500),
    summary     jsonb NOT NULL DEFAULT '{}',         -- before/after summary; never messages or nicknames
    at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX admin_audit_at_idx ON admin_audit (at DESC);
CREATE INDEX admin_audit_target_idx ON admin_audit (target_kind, target_id, at DESC);
CREATE INDEX admin_audit_admin_idx ON admin_audit (admin_id, at DESC);

-- +goose StatementBegin
CREATE FUNCTION admin_audit_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' AND OLD.at < now() - interval '2 years' THEN
        RETURN OLD;                                  -- the retention job
    END IF;
    RAISE EXCEPTION 'admin_audit is append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER admin_audit_append_only BEFORE UPDATE OR DELETE ON admin_audit
    FOR EACH ROW EXECUTE FUNCTION admin_audit_append_only();

-- +goose Down
DROP TRIGGER admin_audit_append_only ON admin_audit;
DROP FUNCTION admin_audit_append_only();
DROP TABLE admin_audit;
DROP TABLE erasure_log;
DROP TABLE privacy_requests;
DROP TABLE reports;
DROP TABLE plan_overrides;
DROP TABLE cdn_purges;
DROP TABLE history_participants;
DROP TABLE history_bids;
DROP TABLE history_lots;
DROP TABLE public_redactions;
DROP TABLE public_settings;
DROP INDEX participants_nickname_idx;
DROP INDEX auctions_projection_idx;
DROP INDEX auctions_public_type_idx;
DROP INDEX auctions_public_idx;
ALTER TABLE auctions DROP COLUMN participant_count, DROP COLUMN history_version, DROP COLUMN public_hidden;
ALTER TABLE sessions DROP COLUMN kind;
ALTER TABLE users DROP COLUMN blocked_reason, DROP COLUMN blocked_at;
```

Why a trigger and not `REVOKE`: the application's database role name is not in the repo (UpCloud
managed role); the trigger holds whatever the role. `TRUNCATE` is not covered; nothing truncates.

---

## 3. Public pages (M5-01 … M5-04; backend B, live snapshot A)

### 3.1 Routes (all `GET`, group `/api/public`, V2)

| Path | Query (canonical, in this order) | 200 body | TTL class (§4.2) | Errors |
| --- | --- | --- | --- | --- |
| `/api/public/s/{handle}` | — | `PublicStreamer` | history | 404 `not_found`, 404 `streamer_unavailable` (blocked) |
| `/api/public/s/{handle}/auctions` | `type`, `from`, `to`, `nickname`, `cursor` | `PublicAuctionList` (≤ 20, newest first) | history | 400 `bad_request`, 404 `private`, 404 `nicknames_hidden` (nickname given, nicknames off) |
| `/api/public/s/{handle}/auctions/{id}` | — | `PublicAuctionDetail` | history | 404 `auction_not_found` (unknown, live, hidden, other streamer), 404 `private` |
| `/api/public/s/{handle}/participants` | `type` | `PublicParticipantList` (top 50) | history | 404 `private`; nicknames off → 200 `{hidden: true, items: []}` |
| `/api/public/s/{handle}/lots` | `type` (required, a built-in type or `custom:<id>`) | `PublicPopularLots` (top 50) | history | 400, 404 `private` |
| `/api/public/s/{handle}/live` | — | `PublicLive` | live | 404 `private` |

Canonical query: parameters only from the list, each at most once, in the listed order, no empty
values; `from`/`to` are dates `YYYY-MM-DD` (UTC day boundaries, `to` inclusive, `to − from ≤ 366`
days); `type` matches `auctions_type_format`; `nickname` 1–64 runes, sent exactly as typed and
matched case-insensitively; `cursor` opaque base64url ≤ 128. Anything else → 400 with history TTL
(so junk cannot bypass the cache, §4.1). The frontend builds URLs with one helper
(`publicUrl()`), so the order is always right.

Every handler first resolves the handle (cached in-process 5 s per handle, invalidated by the
local purge hook): `streamers` ⨝ `users` (blocked) ⟕ `public_settings` (missing row = defaults) ⟕
the live auction (`status = 'live'`) with `public_hidden`. Then: blocked → 404
`streamer_unavailable`; `private` → 404 `private` (the profile endpoint answers 200 with
`private: true` instead, so the page can say so).

### 3.2 Visibility enforcement (M5-04, server-side)

| Data | Public rule | Where enforced |
| --- | --- | --- |
| Per-person amounts, each bid and totals | never | no field in any public DTO (V1) |
| Bid messages, bid ids, participant ids, external ids, currencies, user ids | never | no field (V1) |
| Contributors per lot, most active participants, nickname filter | only when `show_nicknames` (default off, PD5-1) | builders + `participants` handler + `auctions?nickname=` |
| Nicknames hidden by a redaction (streamer or admin) | left out of contributor lists and rankings; a nickname filter for them returns nothing | queries `NOT EXISTS (public_redactions …)` |
| Erased participants (`erased_at` set) | left out of rankings and contributor lists ("Anonymous" × N tells nothing) | queries |
| Staff participants (`user:` keys) | never listed as participants; not counted in `participant_count` or `bidder_count` | projection + queries (PD5-10) |
| Lot totals and chances on **history** | only when `show_history_totals` (default off) | builders |
| Lot totals and chances on the **live board** | only when `show_live_totals` (default on) **and** the board's *Hide amounts* is off; chances also need *Show chances* | live builder (PD5-2) |
| Winner chance on history | with history totals | builder |
| Lot names hidden by an admin (`kind = 'lot'`) | name replaced by `""` and `nameHidden: true` | builder |
| Hidden auction (`public_hidden`) | absent from lists, details (404), rankings, popular lots, nickname results; a hidden live auction → live answers `state: "none"` | every query filters `NOT public_hidden` |
| Private page | every endpoint but the profile → 404 `private`; profile → `private: true` | handle resolution |
| Running auction on history | never (`status = 'ended'` only) | queries |
| Profanity | masked when `profanity_filter` (default on): auction name, type label, lot names, nicknames, winner name | builders call `profanity.Filter.Clean` (§6.2) |

Streamer endpoints (session, streamer only, `no-store`; each write inserts `s:{handle}` into
`cdn_purges` in its transaction, V3):

| Method, path | Request | 2xx | Errors |
| --- | --- | --- | --- |
| `GET /api/v1/public-settings` | — | `PublicSettings` (defaults with `version: 0` when no row) | 403 `handle_required` |
| `PUT /api/v1/public-settings` | `PublicSettings` (with the version read) | `PublicSettings` | 400, 409 `conflict` (`seq` = current version) |
| `PUT /api/v1/auctions/{id}/visibility` | `{hidden: bool}` | 204 | 404 `auction_not_found` (not the streamer's) |
| `GET /api/v1/public-redactions` | — | `{items: PublicRedaction[]}` (participants with nickname, lots with auction/lot names) | — |
| `POST /api/v1/public-redactions` | `{participantId}` | 201 `PublicRedaction` | 404 unknown participant of this streamer, 409 `conflict` exists |
| `DELETE /api/v1/public-redactions/{id}` | — | 204 | 404; 403 `forbidden` when `by_admin` |

`PUT …/visibility` works on live and ended auctions (hiding the live auction blanks the live
board within ≤ 1 s, its TTL). `GET /api/v1/auctions?status=ended` gains `hidden` per item.

### 3.3 Public live snapshot (M5-02; engine A, handler B)

```go
// engine/public.go (A)
type PublicRules struct {
    ShowTotals, ShowChances, ShowNicknames, Profanity bool
    Version int64 // changes whenever any input of the snapshot other than the auction changes
}
type PublicSnapshot struct {
    Body []byte // JSON of dto.PublicLive, gzip-free (Cloudflare compresses)
    ETag string // `"{auctionId}-{seq}-{rulesVersion}"`
    Seq  int64
}
func (e *Engine) PublicLive(ctx context.Context, auctionID string, r PublicRules) (PublicSnapshot, error)
```

- The actor keeps `atomic.Pointer[publicCache]{seq, rulesVersion, builtAt, snap}`. `PublicLive`
  reads it without a mailbox hop; it is fresh if `seq == state.Seq` (an atomic copy the actor
  stores after each commit) and `rulesVersion` matches. Otherwise, if the cached one is younger
  than 500 ms it is served anyway (at most two rebuilds per second per auction, ADR-0005);
  else one `a.query` builds a new one (`dto.NewPublicLive(state, names, rules, filter)`), stores
  and returns it. Concurrent misses share one build (`singleflight` per auction).
- Activation: a live auction whose actor is not running is activated as for `State` (one live
  auction per streamer bounds this). A streamer blocked → `ErrBlocked` (§7.5).
- Names: the actor's in-memory names (ADR-0004); erasure refreshes them (§8.2). Creating or
  deleting a `public_redactions` row (`POST`/`DELETE /api/v1/public-redactions` or an admin lot
  redaction) bumps `public_settings.version` in the same transaction (advancing `rulesVersion`
  and the ETag), drops the live actor's cached public snapshot immediately via the same engine
  notification used for erasure, and inserts `s:{handle}` into `cdn_purges` (§4.3).
- `rules.Version` = `public_settings.version × 2^20 + streamer_settings.version` (both from the
  handler's handle resolution); `ShowTotals = show_live_totals && !display.hideAmounts`,
  `ShowChances = ShowTotals && display.showChances`.
- Content (`PublicLive`, §3.6): auction meta, timer, top 100 lots by effective (ties by number)
  with `moreLots` = the rest (PD5-22), totals/chances per rules, contributors (deduplicated,
  first 20 per lot by first bid, erased/redacted/staff left out) per rules; no queue, no spin.
- No live auction, or hidden → `{state: "none", serverTime}`, TTL 5 s (§4.2).
- Metrics: `auc_public_live_builds_total`, `auc_public_live_requests_total{result="hit|stale|build"}`.

The handler (`httpapi/public.go`, B) sets `ETag` and answers `If-None-Match` with 304.

### 3.4 Queries (B; `internal/history/public.go`)

Lists use the existing keyset cursor shape (`ended_at|id`). `$s` = streamer id.

```sql
-- auctions (M5-01): filters are optional; nickname resolves to participant ids first
SELECT a.id, a.name, a.type, a.type_label, a.created_at, a.ended_at, a.end_method, a.lot_count,
       a.participant_count, a.winner_lot_id, a.winner_effective, a.winner_pool
  FROM auctions a
 WHERE a.streamer_id = $s AND a.status = 'ended' AND NOT a.public_hidden
   AND ($type::text IS NULL OR a.type = $type)
   AND ($from::timestamptz IS NULL OR a.ended_at >= $from) AND ($to::timestamptz IS NULL OR a.ended_at < $to)
   AND ($pids::uuid[] IS NULL OR EXISTS (SELECT 1 FROM history_participants hp
         WHERE hp.auction_id = a.id AND hp.participant_id = ANY($pids)))
   AND (a.ended_at, a.id) < ($cAt, $cId)                  -- when a cursor is given
 ORDER BY a.ended_at DESC, a.id DESC LIMIT 21;
-- nickname → ids (only with show_nicknames): index participants_nickname_idx
SELECT id FROM participants WHERE streamer_id = $s AND lower(nickname) = lower($nick)
   AND erased_at IS NULL AND source_user_key NOT LIKE 'user:%'
   AND NOT EXISTS (SELECT 1 FROM public_redactions r WHERE r.streamer_id = $s AND r.participant_id = participants.id);
-- winner lot number: history_lots (auction_id, lot_id) primary key, one lookup per page row (IN list)

-- detail: auction row + lots by place; contributors when show_nicknames
SELECT lot_id, number, name, type, links, total, effective, place, won, bidder_count
  FROM history_lots WHERE auction_id = $id ORDER BY place;                -- history_lots_place_idx
WITH first_bid AS (                                   -- contributors: first 20 per lot by first bid
  SELECT hb.lot_id, hb.participant_id, min(hb.created_at) AS first_at
    FROM history_bids hb
   WHERE hb.auction_id = $id AND NOT hb.staff
   GROUP BY hb.lot_id, hb.participant_id)
SELECT lot_id, nickname FROM (
  SELECT f.lot_id, p.nickname, row_number() OVER (PARTITION BY f.lot_id ORDER BY f.first_at, p.id) AS n
    FROM first_bid f JOIN participants p ON p.id = f.participant_id AND p.erased_at IS NULL
   WHERE NOT EXISTS (SELECT 1 FROM public_redactions r WHERE r.streamer_id = $s AND r.participant_id = f.participant_id)
) x WHERE n <= 20 ORDER BY lot_id, n;                    -- history_bids primary key (auction_id, …)

-- most active participants (M5-03), last 366 days only (bounded scan)
SELECT hp.participant_id, p.nickname, sum(hp.bids) AS bids, count(*) AS auctions, count(*) FILTER (WHERE hp.won) AS wins
  FROM history_participants hp
  JOIN auctions a ON a.id = hp.auction_id AND NOT a.public_hidden
  JOIN participants p ON p.id = hp.participant_id AND p.erased_at IS NULL
 WHERE hp.streamer_id = $s AND NOT hp.staff AND hp.ended_at >= now() - interval '366 days'
   AND ($type::text IS NULL OR hp.auction_type = $type)
   AND NOT EXISTS (SELECT 1 FROM public_redactions r WHERE r.streamer_id = $s AND r.participant_id = hp.participant_id)
 GROUP BY hp.participant_id, p.nickname
 ORDER BY bids DESC, auctions DESC, p.nickname LIMIT 50;                 -- history_participants_time_idx

-- most popular lots (M5-03), per lot type, last 366 days.
-- Lots with a kind='lot' public_redactions row are excluded before aggregation, so redacted lot
-- names never surface and redacted lots do not count toward public auctions, wins, or bidders
-- (a lot_key group whose lots are all redacted is omitted).
WITH lots AS (
  SELECT hl.auction_id, hl.lot_id, hl.lot_key, hl.name, hl.links, hl.won, hl.ended_at
    FROM history_lots hl JOIN auctions a ON a.id = hl.auction_id AND NOT a.public_hidden
   WHERE hl.streamer_id = $s AND hl.type = $type AND hl.ended_at >= now() - interval '366 days'
     AND NOT EXISTS (
       SELECT 1 FROM public_redactions r
        WHERE r.streamer_id = $s AND r.kind = 'lot'
          AND r.auction_id = hl.auction_id AND r.lot_id = hl.lot_id)),
bidders AS (
  SELECT l.lot_key, count(DISTINCT hb.participant_id) AS bidders
    FROM lots l JOIN history_bids hb ON hb.auction_id = l.auction_id AND hb.lot_id = l.lot_id AND NOT hb.staff
   GROUP BY l.lot_key)
SELECT l.lot_key, (array_agg(l.name ORDER BY l.ended_at DESC))[1] AS name,
       (array_agg(l.links ORDER BY l.ended_at DESC))[1] AS links,
       count(DISTINCT l.auction_id) AS auctions, count(*) FILTER (WHERE l.won) AS wins,
       coalesce(max(b.bidders), 0) AS bidders
  FROM lots l LEFT JOIN bidders b USING (lot_key)
 GROUP BY l.lot_key ORDER BY auctions DESC, bidders DESC, wins DESC, l.lot_key LIMIT 50;
```

`bidders` joins `history_bids` on its primary key prefix `(auction_id, …)` per lot; for a streamer
with 500 auctions that is bounded by the bids of lots of that type in a year. If `EXPLAIN` on the
fixture misses the budget, add `bidder_ids uuid[]` to `history_lots` in the projection (a
`history.Version` bump). Every public query runs under the 2 s public timeout; `EXPLAIN` on the fixture
of §12.2 (one streamer, 500 auctions, 500,000 bids) must show index scans and < 200 ms.

### 3.5 Live board limits

The live endpoint is served from memory; the origin sees about one request per second per auction
per Cloudflare upper tier (Smart Tiered Cache, ADR-0009). The per-IP public limiter (10/s burst 30)
applies to cache misses only, which is what reaches the origin.

### 3.6 DTOs (`dto/public.go`; generated to TS)

```go
type PublicStreamer struct {
    Handle        string `json:"handle"`
    DisplayName   string `json:"displayName"`
    Private       bool   `json:"private"`
    ShowNicknames bool   `json:"showNicknames"` // the page shows the participants tab and the nickname filter
    ShowTotals    bool   `json:"showTotals"`    // history totals (the live board says per response)
}
type PublicWinner struct {
    LotNumber int    `json:"lotNumber"`
    Name      string `json:"name"`             // profanity-filtered
    NameHidden bool  `json:"nameHidden,omitempty"`
    Method    string `json:"method"`           // topBid | wheel
    ChanceBp  *int   `json:"chanceBp,omitempty"` // with history totals and a known pool
}
type PublicAuctionSummary struct {
    ID               string        `json:"id"`
    Name             string        `json:"name"`
    Type             string        `json:"type"`
    TypeLabel        string        `json:"typeLabel"`
    EndedAt          time.Time     `json:"endedAt"`
    DurationMs       int64         `json:"durationMs"`
    LotCount         int           `json:"lotCount"`
    ParticipantCount int           `json:"participantCount"`
    Winner           *PublicWinner `json:"winner,omitempty"` // absent for method none
}
type PublicAuctionList struct {
    Items      []PublicAuctionSummary `json:"items"`
    NextCursor string                 `json:"nextCursor,omitempty"`
}
type PublicHistoryLot struct {
    PublicLot   `tstype:",extends"`     // number, name, type, links, total?, contributors?
    NameHidden  bool `json:"nameHidden,omitempty"`
    Place       int  `json:"place"`
    Won         bool `json:"won"`
    BidderCount int  `json:"bidderCount"`
    ChanceBp    *int `json:"chanceBp,omitempty"` // effective / Σ effective, with totals
}
type PublicAuctionDetail struct {
    PublicAuctionSummary `tstype:",extends"`
    Lots            []PublicHistoryLot `json:"lots"` // all lots (≤ 2,000), by place
    TotalsHidden    bool               `json:"totalsHidden"`
    NicknamesHidden bool               `json:"nicknamesHidden"`
}
type PublicParticipant struct { Nickname string `json:"nickname"`; Bids, Auctions, Wins int }
type PublicParticipantList struct { Hidden bool `json:"hidden"`; Items []PublicParticipant `json:"items"` }
type PublicPopularLot struct { Name, Type string; Links []Link; Auctions, Bidders, Wins int }
type PublicPopularLots struct { Type string `json:"type"`; Items []PublicPopularLot `json:"items"` }
type PublicLive struct {
    State         string             `json:"state"`      // live | none
    ServerTimeMs  int64              `json:"serverTimeMs"`
    Seq           int64              `json:"seq,omitempty"`
    Auction       *PublicLiveAuction `json:"auction,omitempty"` // {id, name, type, typeLabel, createdAt}
    Timer         *Timer             `json:"timer,omitempty"`
    Lots          []PublicLot        `json:"lots"`        // top 100 by effective
    MoreLots      int                `json:"moreLots"`
    TotalsHidden  bool               `json:"totalsHidden"`
    ChancesHidden bool               `json:"chancesHidden"`
}
// PublicLot (existing) gains: ChanceBp *int `json:"chanceBp,omitempty"`
type PublicSettings struct {
    Version int `json:"version"`
    Private, ShowNicknames, ShowLiveTotals, ShowHistoryTotals, ProfanityFilter bool
}
type PublicRedaction struct {
    ID, Kind string; ParticipantID, Nickname, AuctionID, AuctionName, LotName string `json:",omitempty"`
    ByAdmin bool; CreatedAt time.Time
}
```

On each 200 snapshot response, the client anchors the running countdown to a local monotonic clock
(`performance.now()`) with remaining time `endsAtMs − (serverTimeMs + Age × 1000)` using the `Age`
response header (Cloudflare sets it on cached responses), so a cached snapshot does not show a
timer up to 1 s ahead. The countdown ticks locally from that anchor across 304 responses (a 304
carries no new `serverTimeMs`, so its `Age` does not replace the anchor). New codes: `private`,
`nicknames_hidden`, `streamer_unavailable` (404).

---

## 4. Caching at Cloudflare ("Done when" 1)

### 4.1 What "no backend hit" means

A repeat visit to `/@handle`, an auction detail or the participants/lots tabs, within the edge TTL
and with no change in between, is answered by Cloudflare for **every** request the page makes:
the HTML, the hashed assets and every `/api/public/*` JSON. Neither Caddy nor Go sees a request.
For the live board, the origin sees at most ~1 request per second per auction per upper tier
whatever the number of viewers (ADR-0005, Q9). The check is scripted (§10.1, `cf-cache-check.sh`).

### 4.2 Headers

| Response | `Cache-Control` (browser) | `Cloudflare-CDN-Cache-Control` (edge) | `Cache-Tag` |
| --- | --- | --- | --- |
| History class: profile, lists, details, participants, lots, their 400/404 | `public, max-age=30` | `max-age=3600, stale-if-error=86400` | `s:{handle}` |
| Live, auction running | `public, max-age=1` | `max-age=1, stale-if-error=60` | `s:{handle},live` |
| Live, `state: "none"`, and its 404 `private` | `public, max-age=5` | `max-age=5` | `s:{handle},live` |
| SPA HTML (`/@…`, `/privacy…`) from Caddy | `no-cache` | `max-age=86400` | `html` |
| `/assets/*` | `public, max-age=31536000, immutable` (exists) | — | — |
| Everything under `/api/v1`, `/admin/api`, `/ws` | `no-store` (exists) | — | — |

`stale-while-revalidate` is dropped from the history class on purpose: a revalidation is a
backend hit, and with purge-on-change (V3) an hour of edge TTL is safe. `publicCache` in
`auth/handlers.go` moves to `httpx.PublicCache(w, class, handle)` (B) used by every public handler.

Cloudflare (by hand, §10.1): the existing Cache Rule (`/api/public/*` eligible, origin
cache-control) plus **cache key** "query string: include only `type, from, to, nickname, cursor`"
(ADR-0005 revised; extra query parameter names map to the canonical cache key and return the
cached canonical 200 when warm, while cache misses reach the origin and return 400 per V2); a
second Cache Rule makes `starts_with(path, "/@") or starts_with(path, "/privacy")` eligible with
origin cache-control. The `Cache-Tag` header is removed by Cloudflare before responses reach
browsers (tag purge is available on Free and Pro,
[purge docs](https://developers.cloudflare.com/cache/how-to/purge-cache/)).

### 4.3 Purge (`internal/cdn`, B)

- Writers insert tags into `cdn_purges` in their transaction (V3): projection done, visibility,
  public settings, public redactions, erasure, report actions, block/unblock, display settings
  change (`hideAmounts`/`showChances` affect live via `rules.Version` already, but the history
  page's chance display does not; no tag needed there).
- River periodic job `cdn.purge` every **15 s** (unique per period): `DELETE FROM cdn_purges
  WHERE tag IN (SELECT tag FROM cdn_purges ORDER BY queued_at LIMIT 100) RETURNING tag` and one
  `POST /zones/{zone}/purge_cache {"tags": [...]}`; on failure the transaction rolls back (tags
  stay) and River retries. Limits that shape this (checked 2026-12-09): tag/prefix/host purges are
  **5 requests per minute on Free** and 5 per second on Pro, bucket 25, **100 tags per request**
  ([purge limits](https://developers.cloudflare.com/cache/how-to/purge-cache/)). One request per
  15 s is 4 per minute, under the Free limit, and each carries up to 100 handles.
- Worst-case staleness of a privacy action: 15 s queue + purge propagation; the browser's 30 s.
- Without `CLOUDFLARE_API_TOKEN`/`CLOUDFLARE_ZONE_ID` (dev, staging) the job only deletes the rows
  and logs at debug. Config: `CLOUDFLARE_API_TOKEN` (purge permission only), `CLOUDFLARE_ZONE_ID`.
- Deploys purge tag `html` (the deploy job, §10.1), so a new `index.html` is served at once;
  Caddy keeps serving the previous release's `/assets/*` for 24 h anyway (blue/green, ADR-0010).
- Metrics: `auc_cdn_purge_requests_total{result}`, `auc_cdn_purge_queue` (gauge), alert when the
  oldest row is older than 5 min.

### 4.4 Caddy (B)

`deploy/staging/Caddyfile`: for `@public_html path /@* /privacy*` add
`Cloudflare-CDN-Cache-Control "max-age=86400"` and `Cache-Tag "html"` (harmless without
Cloudflare). The production Caddyfile (Stage 1, not in the repo yet) gets the same lines; B adds
them to `docs/architecture/roadmap.md` Stage 1 notes.

---

## 5. Dashboard and viewer profile (M5-05, M5-06; engineer A)

### 5.1 Access and gating

| Route (all `GET /api/v1/dashboard/…`, `no-store`) | Who | Gate |
| --- | --- | --- |
| `summary`, `viewers`, `lots`, `winners` | the streamer; a moderator with an active grant with `viewAmounts` (pass `?streamer=<handle>`) | `Entitlements(streamer).Dashboard` → else 403 `plan_required` |
| `viewers/search?q=`, `viewers/{participantId}` | the streamer only (M5-06) | same |

Order of checks: session (401) → handle resolves (404) → role (403 `forbidden`) → plan (403
`plan_required`) → params (400). Rate limit: 4 requests/s per user, burst 8 (the page loads four).
Statement timeout 5 s (dashboard role class, `security.md` load shedding: privileged reads).

Entitlements before M9 (PD5-5, like PD-11): `plan.Entitlements(ctx, userID, now)` (§5.4) with
`PLAN_DEFAULT=pro` in config until M9, so every streamer has the dashboard; QA runs with
`PLAN_DEFAULT=free` and an admin grant (§7.4).

### 5.2 Figures — exact definitions (V5)

Common filter `F`: the streamer's auctions with `status = 'ended'` and `ended_at ∈ [from, to)`
(`from`, `to` RFC 3339 instants from the client, normally local midnights; `to − from ≤ 366 days`;
default last 90 days); optional `type` = `auctions.type`. Hidden auctions **are** included (PD5-7).
`tz` is an IANA zone (validated with `time.LoadLocation`), used only for bucketing. "Bids" below
are `history_bids` rows of auctions in `F`. A "viewer" is a non-staff participant.

| Figure | Definition | SQL basis |
| --- | --- | --- |
| Auction count | `count(*)` of `F`; by type; series: buckets of `date_trunc('week'\|'month', ended_at AT TIME ZONE tz)` (ISO weeks, Monday) with count and by type | `auctions` |
| Points total | `Σ amount` of bids (includes negative manual corrections) — equals `Σ auctions.total` over `F` | `history_bids` |
| Split by source | channel points = `source IN ('twitch')` (later `kick`, `vkvideo`); donations = any other non-`manual` source; manual = `source = 'manual'`; the three add up to the points total | `history_bids` |
| Money | per currency `Σ original_amount` of bids with a currency (empty until M7) | `history_bids` |
| Active viewers | distinct viewer `participant_id` with ≥ 1 bid | `history_participants` |
| Viewer: amount | `Σ amount` of the viewer's bids | `history_participants.amount` |
| Viewer: bids | distinct `text_key` of the viewer's bids (a split bid counts once, PD5-11) | `Σ history_participants.bids` (distinct within an auction; a text key never spans auctions) |
| Viewer: auctions | auctions in `F` with ≥ 1 bid of the viewer | count of `history_participants` rows |
| Viewer: wins | auctions where the viewer has a bid record in the winning lot | `won` |
| Viewer: longest streak / current streak | over the auctions of `F` ordered by `(ended_at, id)`: the longest run of consecutive auctions the viewer joined / the run that ends at the latest auction of `F` (0 if they skipped it) (PD5-12) | window over `history_participants` ⟕ `F` |
| Popular lots (per lot type, `lotType` required) | group `history_lots` of `F` (type = lot type) by `lot_key`: auctions entered = distinct `auction_id`; distinct bidders = distinct viewer ids in those lots; amount = `Σ total`; wins = `count(won)`; name and links of the latest | `history_lots`, `history_bids` |
| Winners | auctions of `F` with a winner, newest first: lot name, method, chance (§2.2), winner total, ended at; keyset paging | `auctions` |
| Activity, by day | per local date (`created_at AT TIME ZONE tz`) the number of distinct `text_key` among bids — viewer bids and manual bids alike; only days with bids returned | `history_bids` (`history_bids_time_idx`) |
| Activity, weekday | the same counts summed per ISO weekday (1 = Monday … 7) | same |

Bids are counted at their own `created_at`, while auctions are selected by `ended_at`; a bid made
on the evening before an auction ends after midnight is in that auction's range. This is stated in
the UI's help text.

### 5.3 Routes and DTOs (`dto/dashboard.go`)

| Route | Query | Response |
| --- | --- | --- |
| `GET /dashboard/summary` | `from, to, tz, type?, bucket=week\|month, streamer?` | `DashboardSummary{range, auctions{total, byType, series[]}, totals{points, channelPoints, donations, manual, money[]}, activeViewers, activity{days[], weekdays[7]}}` |
| `GET /dashboard/viewers` | `from, to, type?, sort=amount\|bids\|auctions\|wins, streamer?` | `DashboardViewers{items: ViewerStat[≤100]}` — `ViewerStat{participantId, nickname, source, amount, bids, auctions, wins, longestStreak, currentStreak}`; `participantId` omitted for moderators (no profiles) |
| `GET /dashboard/lots` | `from, to, lotType, sort=auctions\|bidders\|amount\|wins, streamer?` | `DashboardLots{items: LotStat[≤50]}` — `{key, name, type, links, auctions, bidders, amount, wins}` |
| `GET /dashboard/winners` | `from, to, type?, cursor?, streamer?` | `DashboardWinners{items: WinnerRow[≤50], nextCursor}` — `{auctionId, auctionName, type, lotName, method, chanceBp?, total, endedAt}` |
| `GET /dashboard/viewers/search` | `q` (1–64 runes, prefix, case-insensitive) | `{items: [{participantId, nickname, source}] ≤ 20}` (index `participants_nickname_idx`, `text_pattern_ops`) |
| `GET /dashboard/viewers/{participantId}` | `cursor?` | `ViewerProfile{participantId, nickname, source, erased, firstBidAt, lastBidAt, amount, bids, auctions, wins, items: ViewerBid[≤50], nextCursor}`; `ViewerBid{auctionId, auctionName, auctionHidden, endedAt, lotNumber, lotName, amount, source, createdAt, message?, messageExpired}` |

The viewer profile covers all time (no range) and reads `history_bids_participant_idx`; messages
from `bid_texts` by `text_key`; a missing text for a bid older than 12 months → `messageExpired`.
A participant of another streamer → 404. Bids of the **live** auction are not in the profile
(read models hold ended auctions); the page says "ended auctions only".

### 5.4 Entitlements (`internal/billing/plan`, engineer D)

```go
type Plan string // "free" | "pro"
type Entitlements struct { Plan Plan; Source string /* default|grant|trial */; Until *time.Time; Dashboard bool; MaxModerators int }
type Input struct { Default Plan; Overrides []Override; Now time.Time } // M9 adds Subscription
func Compute(in Input) Entitlements // pure: the newest active override wins; else Default
type Service struct{ … }
func (s *Service) For(ctx context.Context, userID string) (Entitlements, error) // cached 30 s; Invalidate(userID)
```

An override is active when `revoked_at IS NULL AND starts_at ≤ now AND (expires_at IS NULL OR
now < expires_at)`. `Dashboard = Plan == pro`. `MaxModerators` stays from `MAX_MODERATORS` until
M9 (M4's check is unchanged; M9 switches it to `Compute`). Config: `PLAN_DEFAULT` (`pro`|`free`,
default `pro`; `ENV=prod` requires it set explicitly).

---

## 6. Reports and profanity (M5-07)

### 6.1 Report link and form (engineer D backend, C form)

Reports and privacy requests are **POSTs under `/api/v1`** (session optional), not `/api/public`:
the edge rule in `security.md` blocks non-GET methods on `/api/public/*`, and `/api/v1` already has
the `Origin` check against CSRF.

| Method, path | Request | 2xx | Errors |
| --- | --- | --- | --- |
| `POST /api/v1/reports` | `ReportCreate{handle, targetKind: page\|live\|auction\|lot\|nickname, auctionId?, lotNumber?, targetText? (≤ 200), category: offensive\|impersonation\|other, message (≤ 1,000), locale, turnstileToken}` | 202 `{id}` | 400 `invalid`, 400 `turnstile_failed`, 404 handle, 429 |

- Turnstile (PD5-14): managed widget, server verifies the token at
  `https://challenges.cloudflare.com/turnstile/v0/siteverify` with `TURNSTILE_SECRET` (5 s timeout;
  failure → `turnstile_failed`; Cloudflare unreachable → 503, never accept unverified). Dev and CI
  use Cloudflare's documented test keys (site key `1x00000000000000000000AA`, secret
  `1x0000000000000000000000000000000AA`, which accept only the dummy token;
  [testing](https://developers.cloudflare.com/turnstile/troubleshooting/testing/)).
- CSP: Turnstile needs `challenges.cloudflare.com` in `script-src` and `frame-src`
  ([Turnstile CSP](https://developers.cloudflare.com/turnstile/reference/content-security-policy/)).
  Since the CSP is one `<meta>` for the whole build, `vite.config.ts` adds
  `script-src 'self' https://challenges.cloudflare.com` and `frame-src https://challenges.cloudflare.com`;
  the script itself is loaded only when the report or privacy form opens.
- Limits: per IP 5 reports per hour (in memory, never stored) and a global ceiling of 300 per hour
  (→ 503 `busy`). The server copies nothing about the reporter.
- "Personal data" is not a report category: the form's "This is about my personal data" link
  opens the privacy request form instead (`security.md`: routed to the privacy flow).
- Every public page (profile/history, detail, live) has a *Report* link in its footer, and the
  detail and live views a per-lot and per-nickname "Report" item; the target is filled in.

### 6.2 Profanity filter (`internal/profanity`, engineer A, pure)

```go
type Filter struct{ /* compiled lists */ }
func Default() *Filter                          // lists embedded with //go:embed
func (f *Filter) Clean(s string) string        // masks matched words; returns s unchanged when nothing matches
func (f *Filter) Match(s string) []Span         // for tests and the admin preview
```

- **Where:** public DTO builders only (V8): auction name, type label, lot names, winner name,
  contributor and participant nicknames, popular lot names. Not links, not handles, not the
  streamer's or moderators' views, not the dashboard. Applied at render time; raw values stay, so
  the switch is instant (ADR-0013 §6). Switch: `public_settings.profanity_filter` (default on),
  one switch for history and live.
- **Normalisation per word:** NFKC (`golang.org/x/text/unicode/norm`, already an indirect
  dependency), lower case, `ё`→`е`; two skeletons per token — a Cyrillic one (Latin lookalikes
  `a e o p c x y k m t h b` and digits `3→з 0→о 6→б 4→ч` mapped to Cyrillic) and a Latin one
  (Cyrillic lookalikes mapped to Latin; leetspeak `0→o 1→i 3→e 4→a 5→s 7→t @→a $→s`); runs of the
  same letter collapsed to one; three or more single-letter tokens separated by `. - _ * space`
  are joined and tested as one word ("f.u.c.k").
- **Lists** (in `backend/internal/profanity/lists/`): `en.txt` and `ru.txt` seeded from the
  LDNOOBW lists (CC BY 4.0 — the attribution goes into `lists/NOTICE`;
  [repo](https://github.com/LDNOOBW/List-of-Dirty-Naughty-Obscene-and-Otherwise-Bad-Words)),
  reviewed by hand; entries ending in `*` match as a prefix of a word, others whole words only.
  `ru_roots.txt`: the obscene roots (`хуй/хуе/хуё/хуя/хуи`, `пизд`, `еб`/`ёб` after an optional
  prefix from a fixed list and before a vowel, `бля`, `муд[ао]`, `залуп`, `манд[аеоуы]`,
  `гандон`, `пидор/пидар`, `шлюх`, …) as anchored regular expressions over the Cyrillic skeleton.
  `allow.txt`: words that contain a root but are clean (`оскорблять`, `употреблять`, `корабля`,
  `рубля`, `колебаться`, `гребля`, `хлеба`, `небо`, `ребёнок`, `class`, `assassin`, `Scunthorpe`,
  `cocktail`, `Dickens`, `Sussex`, `shiitake`, `Hancock`, …).
- **Masking (PD5-13):** the whole matched word becomes its first letter followed by `*` for each
  further letter ("с***", "f***"), keeping length; punctuation around it stays.
- **Acceptance corpus** (`testdata/{en,ru}_{mask,pass}.txt`, ≥ 150 lines each, incl. homoglyphs,
  leetspeak, repeats, split letters, nicknames like `xXx_killer_xXx`): `mask` lines must change,
  `pass` lines must not. The product owner reviews the corpus (PD5-13); engineers extend it with
  every false positive found.
- Cost: `Clean` ≤ 5 µs for a 64-rune nickname (benchmark); a 2,000-lot detail adds ≤ 20 ms, once
  per hour per URL thanks to the edge cache.

---

## 7. Admin area (M5-08; engineer D)

### 7.1 Who is admin

`users.role = 'admin'`, set only by the server CLI `api admin grant <user-id|@handle>` (exists;
prints and logs an audit line). M5 adds **`api admin revoke <user-id|@handle>`** (same shape),
which also deletes all `sessions` rows with `kind = 'admin'` for that user in the same transaction.
Both CLI commands insert an `admin_audit` row (`admin_id` NULL, `action` `admin.grant` /
`admin.revoke`). There is no API to change roles.

### 7.2 Host, login, sessions (PD5-19)

- Config: `ADMIN_BASE_URL` (e.g. `https://admin.<domain>`; dev `http://admin.localhost:5173`;
  empty = admin area off). Optional `CF_ACCESS_TEAM_DOMAIN` + `CF_ACCESS_AUD`: when set, every
  `/admin/*` request must carry a valid `Cf-Access-Jwt-Assertion` (RS256, keys from
  `https://{team}/cdn-cgi/access/certs`, cached 1 h; `aud` must match). `ENV=prod` logs a startup
  warning when Access is not configured (required before launch, M8).
- The router mounts `/admin/api/*` only when `Host` equals the admin host; on any other host it is
  the normal 404. `ALLOWED_ORIGINS` for admin routes is exactly `ADMIN_BASE_URL`.
- Login: `GET /admin/api/auth/login` → Twitch (same app, PKCE as configured; a fourth redirect URL
  `{ADMIN_BASE_URL}/admin/api/auth/callback` is registered by hand); the callback finds the user
  by `user_logins` (never creates one), requires `role = 'admin'` and not blocked, else redirects
  to `/?error=not_admin`. It creates a `sessions` row with `kind = 'admin'`, cookie
  `__Host-auc_admin` (dev `auc_admin`), **8 h absolute** (no sliding touch). Admin cookies are
  never accepted on the app host and app cookies never on the admin host (`kind` checked). The
  `/admin/api/*` route guard validates the `kind = 'admin'` session and reads `users.role = 'admin'`
  (and `blocked_at IS NULL`) directly from PostgreSQL without the 30 s in-process `auth.Sessions`
  cache, so `api admin revoke` and blocking end privileged access immediately across all instances.
- **Re-login for destructive actions:** block, unblock, erasure execute and access export require
  a session created within the last 10 min, else 401 `reauth_required`; the admin SPA sends the
  admin through login with `returnTo` and retries.
- The admin SPA is a separate Vite entry (`frontend/admin.html`, `frontend/src/admin/`), served
  by Caddy for the admin host only, never linked from the app (§9.4).

### 7.3 Admin API (`/admin/api`, JSON, `no-store`, admin session required)

| Method, path | Request | Response | Audited as |
| --- | --- | --- | --- |
| `GET /me` | — | `{userId, name, sessionAgeS}` | — |
| `GET /users?q=` | handle (exact or prefix ≥ 3), Twitch login name or id, user uuid | `AdminUserRow[] ≤ 20` `{id, handle, displayName, twitchId, role, createdAt, blockedAt, plan{plan, source, until}}` | `user.search` (target = matched ids) |
| `GET /users/{id}` | — | `AdminUser{…row, logins[], sessions{app, admin}, liveAuctionId, endedAuctions, moderatorOf, moderators, integrations[{provider, status}], overrides[], reports{open, total}}` | `user.view` |
| `POST /users/{id}/plan` | `{kind: grant\|trial, plan: pro\|free, expiresAt?, reason}` | `PlanOverride` | `plan.grant` / `plan.trial` (summary: before/after entitlements) |
| `POST /plan-overrides/{id}/revoke` | `{reason}` | 204 | `plan.revoke` |
| `POST /users/{id}/block` (re-login) | `{reason}` | 204 | `user.block` |
| `POST /users/{id}/unblock` (re-login) | `{reason}` | 204 | `user.unblock` |
| `GET /reports?status=open\|closed&cursor=` | — | grouped by `(streamer, target_kind, auction_id, lot_number, lower(target_text))`: `{groups: [{key, handle, targetKind, auctionId?, lotNumber?, targetText?, count, categories{}, firstAt, lastAt, reportIds[]}], nextCursor}` | `report.list` |
| `GET /reports/{id}` | — | `AdminReport` (message shown collapsed; reveal is a second call `?reveal=1`) | `report.view` (+`report.reveal`) |
| `POST /reports/resolve` | `{ids[], action: dismiss\|hide_lot_name\|hide_nickname\|block_streamer, participantId? (hide_nickname, chosen from a lookup), reason}` | 204 | `report.resolve` |
| `GET /participants?handle=&nickname=` / `?twitchId=` | — | candidates `{participantId, handle, source, nickname, erased, bids, firstAt, lastAt}` | `participant.search` |
| `GET /privacy-requests?status=` , `GET /privacy-requests/{id}` | — | `AdminPrivacyRequest` with suggested candidates (by verified Twitch id everywhere; by handles × nicknames) | `privacy.view` |
| `POST /privacy-requests/{id}/execute` (re-login) | `{participantIds[] (≤ 200), reason}` | 202 | `privacy.execute` |
| `POST /privacy-requests/{id}/reject` | `{reason}` | 204 | `privacy.reject` |
| `GET /privacy-requests/{id}/export` (re-login; access requests) | — | JSON file (§8.3) | `privacy.export` |
| `GET /audit?admin=&targetKind=&targetId=&cursor=` | — | `{items: AuditRow[≤100], nextCursor}` | `audit.view` |

Rate limit: 10 requests/s per admin session. Admin DTOs live in `dto/admin.go` (generated to TS;
types only, no code ships to the app).

### 7.4 Plan and trial changes before M9

Overrides are rows in `plan_overrides` (§2.4); `plan.Service.Invalidate(userID)` after the write.
"Extend a trial" = a new `trial` override with a later `expiresAt` (the newest wins); "end a
trial" = revoke it. Nothing creates trials automatically until M9 decides Q13 (PD5-21).

### 7.5 Blocking (PD5-20)

One transaction: `UPDATE users SET blocked_at = now(), blocked_reason = $r`; `DELETE FROM sessions
WHERE user_id = $u`; for a streamer `UPDATE integration_connections SET listening = false` (rewards
are hidden by the existing listening path, m3-design) and `INSERT INTO cdn_purges ('s:'||handle)`;
audit row. After commit: `auth.Sessions.ForgetUser(u)` (new: drop cache entries), `hub.CloseUser(u,
4401)`, `engine.Block(streamerID)` (A: stops the actor after its snapshot and releases the lease;
`get()` refuses a blocked streamer's auction with `ErrBlocked` → 403 `blocked` for moderators,
`PublicLive` → 404 `streamer_unavailable`), integrations job to apply listening. The live auction
stays `live` (frozen, not ended). The session lookup query adds `AND u.blocked_at IS NULL` (other
instances follow within the 30 s cache). The login callback refuses a blocked user with
`/login?error=blocked`. Unblock clears the two columns, calls `engine.Unblock`, purges; listening
stays off until the streamer turns it on.

---

## 8. GDPR erasure and retention (M5-09, M5-10; engineer D)

### 8.1 Privacy request intake (public form, `/privacy`)

| Method, path | Request | 2xx | Errors |
| --- | --- | --- | --- |
| `POST /api/v1/privacy-requests` | `{kind: erasure\|access, handles[] (1–10), nicknames[] (0–10, ≤ 64 runes), details (≤ 1,000), verifyTwitch: bool, turnstileToken}` | 201 `{id, statusToken}` (token 32 bytes base64url, shown once; only its SHA-256 stored) | 400, 400 `turnstile_failed`, 401 when `verifyTwitch` without a session, 429 |
| `POST /api/v1/privacy-requests/status` | `{id, token}` | `{kind, status, createdAt, closedAt?}` | 404 (unknown id or wrong token, same answer) |

`verifyTwitch` (PD5-15): the requester logged in with Twitch (any user may log in; no handle
needed) → the server stores the session's Twitch `provider_user_id` as `twitch_user_id` and the
user id. Limits: 3 per IP per day (in memory), 50 per hour global. The page explains that no email
is needed, keeps the status link (`/privacy/status#id=…&k=…`, fragment so it is never logged, as
the invite link), and says backups keep erased data up to 30 days (ADR-0013 §5).

### 8.2 Erasure job `privacy.erase{requestId}` (idempotent, `QueueDefault`)

1. Load the request (`status = 'running'`, set by `execute` together with `scope`).
2. Per batch of ≤ 200 participant ids, one transaction:
   ```sql
   UPDATE participants SET nickname = 'Anonymous', erased_at = now(),
          source_user_key = CASE WHEN source_user_key LIKE 'name:%' THEN 'erased:' || id ELSE source_user_key END
    WHERE id = ANY($ids) AND erased_at IS NULL RETURNING id, streamer_id;
   DELETE FROM bid_texts WHERE participant_id = ANY($ids) RETURNING participant_id;   -- count per participant
   UPDATE inbox SET raw = NULL WHERE participant_id = ANY($ids) AND raw IS NOT NULL;
   INSERT INTO erasure_log (id, request_id, participant_id, streamer_id, messages_deleted, executed_by) …;
   INSERT INTO cdn_purges (tag) SELECT 's:' || s.handle FROM streamers s WHERE s.user_id = ANY($streamers) ON CONFLICT DO NOTHING;
   ```
   Already-erased participants still get their remaining texts deleted and a log row (idempotent
   re-run).
3. After each commit: `engine.ParticipantsErased(streamerID, ids)` (A): each running actor of
   those streamers replaces the names in memory, re-snapshots its privileged subscribers (a
   `names` op) and drops its public snapshot cache. Each erasure is also exported to an
   independent durable erasure record outside the primary database (stored alongside backups in
   object storage / backup host; participant ids and timestamps only, never nicknames) so the
   restore runbook can replay erasures executed after a backup before serving traffic.
4. Done → `status = 'done', closed_at = now()`; a failure after retries → `failed` (visible in the
   admin queue; re-execute is safe).

What is **not** touched (V7, documented to the requester): amounts, lots, winners, the event log,
snapshots and read models (ids only); lot names typed from bid messages (M1 follow-up; M8 review);
own wheel lists (free names typed by the streamer, wiped 30 days after their last change).
Twitch-keyed participants keep their Twitch id, so later bids from that account stay
"Anonymous" (`upsertParticipant` never overwrites a nickname) (PD5-16).

As built (2026-12-31, decided by the product owner after the QA):

- **Later bids.** Ingest stores neither the message nor the raw payload of a redemption from an
  erased participant; the bid itself counts. Migration 00015 removed what was stored before.
- **Login name.** A request verified with Twitch also sets that login's `display_name` to
  "Anonymous", unless the account is a streamer's, moderator's or admin's, which shows the name.
  Logging in again stores it again. The erasure record then also carries the user id, for the replay.

The ADR-0013 test ("erase a participant and grep all tables for the old nickname") is part of the
erasure e2e test (§12.2): it scans every `text`/`jsonb` column of every table for the nickname.

### 8.3 Access export

`GET /admin/api/privacy-requests/{id}/export` for `kind = access`: JSON
`{generatedAt, participants: [{handle, source, nickname, bids: [{auctionId, auctionName, endedAt|null (live), lotName, amount, createdAt, message|null}]}]}`
from `history_bids` (ended) and the live auction's state via `engine.State` as the streamer
(live), messages from `bid_texts`. The admin hands it over by the channel the requester chose
(out of band; no email stored). As built (2026-12-31): the scope rule of PD5-17 applies here as to
an erasure (400 for participants of streamers the request does not name, unless they match its
verified Twitch login).

### 8.4 Retention job `privacy.retention` (M5-10; daily, unique per 20 h, `RunOnStart`)

| Data | Rule | Statement (batches of 5,000 until fewer) |
| --- | --- | --- |
| Bid messages | 12 months from receipt | `DELETE FROM bid_texts WHERE bid_id IN (SELECT bid_id FROM bid_texts WHERE expires_at <= now() LIMIT 5000)` (index exists) |
| Closed reports | 12 months after closing | `DELETE FROM reports WHERE id IN (… status <> 'open' AND resolved_at < now() - interval '12 months' …)` |
| Privacy requests | personal fields 30 days after closing (PD5-18) | `UPDATE privacy_requests SET handles = NULL, nicknames = NULL, details = NULL, twitch_user_id = NULL, requester_user_id = NULL, redacted_at = now() WHERE closed_at < now() - interval '30 days' AND redacted_at IS NULL` |
| Admin audit | 2 years | `DELETE FROM admin_audit WHERE at < now() - interval '2 years'` (the trigger allows exactly this) |
| Expired plan overrides | kept (billing traceability, 2 years with `billing_events` in M9) | — |

Metrics: `auc_retention_deleted_total{kind}`, `auc_retention_last_success_timestamp_seconds`
(alert "retention job not run in 26 h", README). `inbox.raw` (14 days), sessions and wheel lists
keep their existing jobs. Frontend: wherever a message is shown (board bid dialogs, viewer profile,
end dialog), a missing message of a bid older than 12 months reads "Message deleted after 12
months" (`messageExpired`, or the client's age check on the privileged DTOs).

---

## 9. Frontend (engineer C; admin entry engineer D)

### 9.1 Routes

| Route | View (`frontend/src/features/…`) | Meta | Data |
| --- | --- | --- | --- |
| `/@:handle([a-z0-9_]{3,25})` | `public/PublicHistoryView.vue`: header (name, Live link), tabs Auctions · Participants (only if `showNicknames`) · Popular lots (type tabs); filters (type, date range, nickname if allowed) | none (anonymous) | `/s/{h}`, `/auctions`, `/participants`, `/lots` |
| `/@:handle/auctions/:id` | `public/PublicAuctionView.vue`: winner card (method, chance if shown), lots by place with links, contributors if shown | none | `/auctions/{id}` |
| `/@:handle/live` | `public/PublicLiveView.vue`: name, timer, lots with total/chance per flags, "+N more"; "No auction running → history" | none | `/live` polled 2 s, 15 s when hidden, `If-None-Match` |
| `/privacy`, `/privacy/status` | `privacy/PrivacyRequestView.vue`, `privacy/PrivacyStatusView.vue` | none | `POST /api/v1/privacy-requests[/status]` |
| `/dashboard` | `dashboard/DashboardView.vue` (widgets of §5.2, range picker, type filter, week/month) | `requiresStreamer` | `/api/v1/dashboard/*` |
| `/dashboard/viewers/:participantId` | `dashboard/ViewerProfileView.vue` | `requiresStreamer` | `viewers/{id}` |
| `/mod/:handle/dashboard` | `DashboardView.vue` with `streamer` prop (no profile links) | `requiresAuth` | `?streamer=` |
| `/settings#public` | `settings/components/PublicPageSection.vue`: Private page, Show nicknames, Live totals, History totals, Profanity filter, "Open my public page", hidden nicknames list (unhide) | existing | `/api/v1/public-settings`, `/public-redactions` |
| `/history`, `/history/:id` | existing views gain "Hidden from public page" toggle, "View on public page" link, "Hide this nickname publicly" in bid lists | existing | `PUT …/visibility`, `POST /public-redactions` |

`/@…` must be declared before the catch-all, which shows "Page not found" (`notfound/NotFoundView.vue`,
no login needed; it led to `/` until PG-15). "Dashboard" joins the streamer's rail (`AppShell`)
with an upgrade message on 403 `plan_required`; `/mod/:handle` gets a Dashboard tab when the
moderator has `viewAmounts`.

### 9.2 Public pages: no backend hit, small and cookie-free

- `features/public/api.ts`: `publicGet(path, query)` builds the canonical URL (§3.1) and calls
  `fetch(url, {credentials: 'omit'})`. Public views never import the auth, settings, auction or
  moderation stores, never open a WebSocket, never call `/api/v1` (PD5-4). `App.vue`'s app-wide
  pieces (`SettleRedemptionsDialog`, `useIntegrationsApp`, `useImportResult`) are mounted only
  when the route is not public (route meta `public: true` on the four public routes; a unit test
  mounts `App` on `/@x` with a fetch spy and asserts only `/api/public/*` was requested).
- Route-level chunk `public` (`webpackChunkName`-style manualChunks in `vite.config.ts`); the
  public views use `shared/ui` primitives only. Bundle budget (automated, §10.1): entry + `public`
  chunk + CSS ≤ **150 KB gzip**.
- Every public page has a footer: Report · Privacy request · "Made with auc". `<meta name="robots">`
  stays default for `/@handle` (indexable) but the JSON API is `Disallow` in `robots.txt`
  (`security.md`); a private page adds `noindex` client-side.
- i18n: `public.*`, `report.*`, `privacy.*`, `dashboard.*`, `admin.*` (en + ru); amounts with the
  existing `useFormat`.

### 9.3 Live board client

`features/public/useLivePoll.ts` (~60 lines): poll with `If-None-Match`; on 200 re-render and
re-anchor the local monotonic countdown clock from `serverTimeMs` and `Age` (keeping the timer
ticking locally across 304 responses without re-anchoring on 304 `Age`); back-off to 10 s on
429/5xx; stops when the tab is hidden for > 10 min and resumes on focus.

**As built (M5 PR 8: public views, step 8).** Where this section left the choice open:

- **Chunking.** Vite 8 bundles with Rolldown, so the `public` chunk is a
  `build.rolldownOptions.output.codeSplitting.groups` entry matching `src/features/public/` with
  `includeDependenciesRecursively: false` (with the default, Vue itself was pulled into `public`
  and the entry imported it back). `build.manifest: true` is on so the budget script can follow
  imports. Engineer D's admin `input` map goes next to it in the same `rolldownOptions` block.
- **App split.** `App.vue` keeps only `RouterView` and `AToastRegion`; the app-wide pieces moved to
  `app/AppChrome.vue`, loaded with `defineAsyncComponent` and mounted only when the matched route
  has no `meta.public`. Public routes declare `meta.public: true` (added to `RouteMeta`).
- **Lazy locale messages.** Shipping en and ru in the entry put the first load at 154.7 KB gzip, over
  budget. `shared/i18n` now loads one locale as its own chunk before `app.mount` (falling back to
  English without saving the choice), and loads the other on switch; a failed switch keeps the
  current language. Tests register both locales in a Vitest setup file.
- **Budget.** `npm run check:budget` (`frontend/scripts/check-public-budget.mjs`) reads
  `dist/.vite/manifest.json` after `vite build` and counts, gzipped at the default level: the
  entry, the `public` chunk, everything they import statically, their CSS and the **larger** locale
  chunk. Budget 150,000 bytes; exit 1 when over. At this PR: 136.2 KB. Wiring it into CI is a
  `.github/workflows` change (engineer B's file) and is not part of this PR.
- **Handles.** Vue Router matches paths case-insensitively, so `/@Carlic` matches the handle
  pattern; a `beforeEnter` guard redirects it to the lower-case address.
- **Live board** (`/@handle/live`, `useLivePoll`) is in this PR, polling as in §9.3. The timer uses
  `endsAtMs − (serverTimeMs + Age)` corrected for the request's round trip. Private, unavailable
  and not-found answers stop polling; other errors keep the last snapshot with a "not current"
  banner and retry after 10 s.
- **Filters and tabs** live in component state, not in the URL. The type filter offers the
  built-in types only: custom types appear on cards but cannot be chosen, since the public API
  gives no list of them. Nickname search runs on submit and is exact (any letter case), as §3.
  Date ranges over 366 days or with "to" before "from" are refused in the form.
- **noindex** is added for private, unavailable and unknown handles, not only for private ones.
- **Footer.** "Made with auc" only; Report and Privacy request links arrive with step 13.
- **Settings → Public page.** Each switch saves on its own (`PUT` with the version read), with an
  optimistic update; a 409 shows a toast and reloads what is stored. Admin redactions are listed
  with "Hidden by auc" and cannot be undone by the streamer. Lot redactions are listed for
  information only.
- **`/history`.** The "Hidden from public page" switch is on each `/history` card, not on
  `/history/:id`: `AuctionMeta` carries no `hidden`, so the result page could not show the current
  state. The result page has "View on public page" and a collapsed "Nicknames on the public page"
  section (participants gathered from the bids; redactions load when it opens) with
  Hide/Show again per nickname. The privileged `Bid` has no staff flag, so staff
  (`user:` participants) are listed too; hiding them is harmless.

**As built (M5 PR 12: dashboard UI, step 12).** Built against fixtures typed from
`dto/dashboard.go`:

- **Period.** Chips "Last 30 days", "Last 90 days" (default), "This year" and "Custom" (two dates,
  applied with Show). The design's "All time" is left out because the server caps a range at 366
  days. Chips are used instead of a segmented control because four periods do not fit 360 px.
  The page works in whole local days: `from` is local midnight of the first day, `to` is local
  midnight after the last (exclusive), `tz` is the browser's zone. A custom range is checked in
  the form (both dates, order, at most 366 days counting both ends), so a refused range is never
  sent.
- **Type filter** offers the built-in types only. `TypeCount` and `WinnerRow` carry no
  `typeLabel`, so a custom type would show its raw id: the chart counts custom types under
  "Other" and a winner row shows no type chip for them.
- **Loading.** The summary and the three lists load in parallel, each with its own Retry. A
  `plan_required`, `forbidden` or `not_found` answer to the summary replaces the whole page
  with an explanation. The plan message has no upgrade link until billing exists (M9).
  Week/month is a switch on the chart (default week) and reloads the summary only.
- **Not built from the design:** "vs previous period" deltas on the totals, which would need a
  second summary request that §5 does not define.
- **Amounts** are shown even when the streamer's Hide amounts is on. That setting governs the
  board on stream; masking would leave the dashboard empty.
- **Sorts** for viewers and lots are selects. The viewers table scrolls sideways on a phone.
- **Moderators.** `/mod/:handle/dashboard` uses the moderator frame. `ModTabs` (Board ·
  Dashboard) shows on both pages, but on `/mod/:handle` only when the grant has View amounts.
  No viewer search, no profile links (the rows carry no `participantId`) and no History links.
- **Viewer profile.** Each bid links its auction to `/history/:id`, marks auctions hidden from
  the public page, and shows an erased-on-request banner when `erased`. Older bids load with the
  cursor.
- **Navigation.** "Dashboard" joins the rail after History (icon `chart`).

**As built later: these pages on phones (PG-03 to PG-17).** From 900 px the layouts above stand.

- **Public page.** Below 900 px the dates and the nickname open from "Search"; what is searched for
  stands above the list as labels that can be removed. Up to 640 px the header is one row and the
  sentence under the name is left out. The Live link is red only while an auction runs:
  `useLiveNow` asks `GET /live` once, after the auctions are shown, and again when the tab is shown
  after a minute or more. No polling, and any error reads as "no".
- **`/history`.** Below 900 px a row has the name, winner, type and date. "View on public page" and
  "Hide from public page" are in its "⋯" menu; the counts and the full dates are on
  `/history/:id`.
- **Dashboard.** Below 900 px the totals follow the title and one row with the periods and the type
  (a select). The explanation and the viewer search come after the totals.
- **`/redemptions`.** Below 900 px cards instead of the table, and a bar with Refund and Accept while
  something is ticked. Each tab keeps its own selection.
- **Settings.** An extend rule shows its time only when it is on; Hotkeys are last in the phone's
  list; Save stays in sight in a moderator's permissions.

**As built (M5 PR 13: report and privacy UI, step 13).**

- **Loading.** The report dialog (`features/report/ReportDialog.vue`) loads on first use, so the
  public pages' first load is unchanged (budget at this PR: 140.7 KB of 150). `/privacy` and
  `/privacy/status` are their own route chunks with `meta.public` and use the public page frame.
  `GET /api/public/config` is read cookie-free when a form opens and cached for the page. The
  Turnstile script (`?render=explicit`) is added only when a form shows with a non-empty site
  key. An empty key shows "switched off" and loads nothing.
- **CSP.** `script-src 'self' https://challenges.cloudflare.com` and
  `frame-src https://challenges.cloudflare.com`, as in §6.1. No other directive needed a change:
  Cloudflare's test widget rendered on the built `/privacy` page under this CSP in headless
  Chromium.
- **Report targets.** Every public page footer has "Privacy request" (with `?handle=`) and, where
  there is a target, "Report". The target is the page on `/@handle`, the auction on its detail
  page, and the live auction on `/live`. Each lot on the detail and live views has a "Report"
  flag button. Nicknames are reported through their lot: the dialog's "What is wrong" picker
  offers the lot name or one of the lot's listed nicknames. A nickname is sent as
  `targetKind: nickname` with the lot's `auctionId`, `lotNumber` and the nickname as
  `targetText`. A separate button on every nickname chip would double each chip. Names in the
  Participants tab have no report item.
- **Report form.** Category is required. The message is optional (≤ 1,000), and `locale` is the
  page language. A refused token (`turnstile_failed`) resets the widget and keeps the form; 429
  and `busy` ask the user to come back later. "This is about my personal data" opens
  `/privacy?handle=…`.
- **Privacy form.** Handles are typed freely (spaces, commas, `@`, any case) and checked against
  the handle pattern, 1–10. Nicknames go one per line, 0–10, ≤ 64 runes each. The status link
  `…/privacy/status#id=…&k=…` is shown once in a read-only field with Copy. "Prove it with my
  Twitch login" is sent as asked; the page does not read `/api/v1/me` first. A 401 shows "log
  in first" with `/login?returnTo=/privacy…`, and the typed form is not kept across the login.
- **Status page.** It reads the fragment and posts `{id, token}`. A missing fragment and a 404
  get their own messages. The page is `noindex`.

### 9.4 Admin SPA (D)

`frontend/admin.html` + `frontend/src/admin/main.ts`, own router (`/`, `/users`, `/users/:id`,
`/reports`, `/privacy`, `/privacy/:id`, `/audit`), own minimal Pinia store; imports `shared/ui`
and the generated DTOs only. `vite.config.ts` (shared with C; D's change is the `build.rollupOptions
.input` map and a dev middleware that serves `admin.html` when `Host` starts with `admin.`, plus
`server.allowedHosts: ['admin.localhost']`). Caddy serves `admin.html` for the admin host
(`deploy/staging/Caddyfile` gets a commented example; production with Stage 1). Truncated data by
default (messages collapsed, "Reveal" audited), every destructive button asks for a reason.

---

## 10. M5-11 and M5-12

### 10.1 M5-11 — page load from Russia through Cloudflare

**Automated in the repo (B, C):**

| Item | What it does |
| --- | --- |
| `frontend/scripts/check-public-budget.mjs` (C), run in CI after `npm run build` | reads `dist/.vite/manifest.json`, sums gzip sizes of the entry, the `public` chunk and their CSS; fails above 150 KB; prints the list |
| `scripts/cf-cache-check.sh <base-url> <handle> [auctionId]` (B) | requests every public page URL and its JSON twice; asserts the second response of each has `cf-cache-status: HIT` (HTML, assets, history JSON) and that `/live` shows `HIT` or `EXPIRED` with `age ≤ 2`; with `METRICS_URL` set it also reads `auc_http_requests_total{group="public"}` before/after and asserts no increase for the history URLs ("Done when" 1) |
| `scripts/ru-probe.sh <base-url> <handle>` (B) | curl from the machine it runs on: for the HTML, each asset referenced by it and each JSON, prints `time_connect`, `time_appconnect`, `time_starttransfer`, `time_total`, `size_download`, HTTP version; flags any transfer > 16 KB that took > 5 s (the reported throttling signature, ADR-0009); writes a Markdown table to stdout |
| Response sizes test (B) | a Go test renders the public DTOs for a 50-lot fixture and logs gzip sizes; detail ≤ 16 KB gzip for 50 lots is asserted |
| Deploy step (B) | `.github/workflows/staging.yml` purges tag `html` after a deploy when `CLOUDFLARE_*` secrets exist |

**By hand (the user):**

1. Put a test domain on Cloudflare (Free) in front of staging: a proxied CNAME to the Container
   Apps ingress with a custom domain bound on the Container App; SSL mode Full (strict). Staging
   has no Cloudflare today.
2. Create the two Cache Rules and the cache key of §4.2; an API token with *Zone → Cache Purge*
   only; set `CLOUDFLARE_API_TOKEN`, `CLOUDFLARE_ZONE_ID` on staging.
3. Run `cf-cache-check.sh` from anywhere; then the Q9 test (README): poll `/live` at 10 req/s for
   5 min from two regions; pass if HIT ≥ 90 %, `Age` ≤ 2 s, origin ≤ ~2 req/s for that URL.
4. Run `ru-probe.sh` from at least two Russian networks (a VPS at a Russian provider, or a person
   on a home ISP and on mobile). RIPE Atlas has historically allowed HTTP measurements only
   towards its own anchors
   ([RIPE Labs](https://labs.ripe.net/author/kistel/http-measurements-with-ripe-atlas)), so it
   cannot fetch our page; a measurement network with Russian HTTP probes (e.g. Globalping) is an
   alternative — not verified.
5. Record the tables in `docs/architecture/russia-check.md` and decide PD5-23.

### 10.2 M5-12 — 360 px

**Automated (C sets up, D adds the admin page):** Playwright (`@playwright/test`, Chromium only,
PD5-26) in `frontend/e2e/layout.spec.ts`, API mocked with `page.route` fixtures from the generated
DTO types; job `frontend-e2e` in CI. For each of `/@h`, `/@h/auctions/:id`, `/@h/live`, `/privacy`,
`/dashboard`, `/dashboard/viewers/:id`, `/mod/:handle` (all tabs), `/mod/:handle/dashboard` at
**360 × 740**: `document.documentElement.scrollWidth ≤ 360`; every button/link/tab has a bounding
box ≥ 44 × 44 px (or 24 px with spacing, WCAG 2.2 target size); no text clipped (`scrollWidth ≤
clientWidth` on `[data-testid=truncation-check]` elements); screenshots attached as artifacts.
**By hand:** one real Android phone (Chrome) and one iPhone (Safari) on the deployed staging:
public pages, dashboard, moderator view (M4-08's real-phone check is the same session).

---

## 11. Work split and implementation order

### 11.1 Owners

| Engineer | Owns (files) | Stories |
| --- | --- | --- |
| A — domain/engine + pure libraries + dashboard | `backend/internal/{auction,engine}/**`, `backend/internal/history/{build,lotkey}*.go`, `backend/internal/profanity/**`, `backend/internal/dashboard/**` | M5-02 (snapshot), M5-05, M5-06, M5-07 (filter), engine parts of M5-08/09 |
| B — platform | `backend/internal/migrations/**`, `backend/internal/httpapi/**` (router, `public.go`, `dto/*` except `dto/admin.go`), `backend/internal/history/` (all but A's files), `backend/internal/cdn/**`, `backend/internal/publicpage/**` (settings, visibility, redactions), `backend/internal/{config,app,jobs}/**`, `tygo.yaml`, generated TS, `.env.example`, `deploy/**`, `scripts/**`, `.github/workflows/**` | M5-01, M5-03, M5-04, M5-02 (handler), M5-11 (scripts) |
| C — frontend | `frontend/**` except `frontend/admin.html`, `frontend/src/admin/**`, `frontend/src/shared/api/generated/**` | UI of M5-01…M5-07, M5-12 |
| D — admin, privacy, plans (fullstack) | `backend/internal/{admin,privacy,billing}/**`, `backend/internal/auth/**` (blocking, admin sessions), `backend/cmd/api/**`, `backend/internal/httpapi/dto/admin.go`, `frontend/admin.html`, `frontend/src/admin/**` | M5-08, M5-09, M5-10, M5-07 (report backend), M5-05 gating |

Shared files and how they are shared: `internal/app/app.go` (B owns; A and D add their wiring
lines in their PRs, a few lines each); `internal/httpapi/router.go` (B mounts every group in PR 1
with stub handlers; A and D fill handler packages, not the router); `frontend/vite.config.ts` (C
owns; D's admin-entry PR touches only `rollupOptions.input`, the dev middleware and
`allowedHosts`); `dto/dto.go` error codes (all in PR 1).

### 11.2 PR-sized steps (each merges green; stubs answer 501 `not_implemented` until filled)

| # | Owner | Stories | PR | Depends on | Before M4 PR 11? |
| --- | --- | --- | --- | --- | --- |
| 1 | B | all | **Interfaces:** migration `00013`; every DTO of §3.6, §5.3, §6, §7.3, §8 (`dto/public.go`, `dashboard.go`, `privacy.go`, `admin.go`); error codes; config (`PLAN_DEFAULT`, `ADMIN_BASE_URL`, `CF_ACCESS_*`, `CLOUDFLARE_*`, `TURNSTILE_SITE_KEY`, `TURNSTILE_SECRET`); every route of this document mounted with 501 stubs (admin group on its host); generated TS; handler interfaces `DashboardHandlers`, `AdminHandlers`, `PrivacyHandlers` like M4's `ModeratorHandlers` | — | yes |
| 2 | A | M5-07, M5-01 | **Pure libraries:** `history.Build`, `history.LotKey` with tables; `profanity` with lists, corpus, benchmark; `dashboard.Reference(snapshots, staff)` (the Go reference figures of §5.2); signatures of `engine.PublicLive`, `ParticipantsErased`, `Block`, `Unblock` as stubs returning `ErrUnavailable` / no-ops in a new file `engine/public.go` | — | yes (new files only) |
| 3 | D | M5-05, M5-08 | `internal/billing/plan` (`Compute`, `Service`, overrides store); `PLAN_DEFAULT` | 1 | yes |
| 4 | D | M5-10 | `privacy.retention` job (§8.4) with metrics | 1 | yes |
| 5 | B | M5-01 | projection worker, `history.sweep`, backfill, `history.reconcile`; `OnAuctionChange` wiring; `cdn_purges` writer helper | 1, 2 | yes |
| 6 | B | M5-04 | `internal/cdn` purge job; `httpx.PublicCache` + tags; public settings, visibility, redactions endpoints; profile endpoint moves to the new headers | 1 | yes |
| 7 | B | M5-01, M5-03, M5-04 | public history endpoints (§3.1 except live) with visibility, profanity (from 2) and canonical-query checks; V1 reflection test; `EXPLAIN` fixture | 5, 6, 2 | yes |
| 8 | C | M5-01, M5-03, M5-04 | public views (history, detail, participants, popular lots) against fixtures, then live API; `App.vue` public split; bundle budget script; Settings → Public page; `/history` hide toggles | 1 (fixtures), then 7 | yes |
| 9 | A | M5-05, M5-06 | dashboard queries and handlers (§5), gating through `plan.Service` (interface from 1; real from 3), reconciliation test (§12.1) | 1, 2, 5 | yes (no engine files) |
| 10 | D | M5-07, M5-09 | reports and privacy-request intake endpoints, Turnstile client, limits | 1 | yes |
| 11 | D | M5-08 | admin host routing, admin login and sessions (`auth`), `Cf-Access` check, audit writer, `api admin revoke`, user lookup and detail, plan overrides | 1, 3 | yes |
| 12 | C | M5-05, M5-06 | dashboard UI, viewer profile, moderator dashboard tab | 1, then 9 | yes |
| 13 | C | M5-07 | report dialog, privacy request and status pages, Turnstile widget, CSP change | 1, then 10 | yes |
| 14 | A | M5-02 | **engine:** public snapshot cache in the actor, `PublicLive`, activation for public reads; B's `/live` handler in the same PR (A writes `httpapi/public_live.go`, B reviews) | **M4 PR 11 merged**, 6 | no |
| 15 | A | M5-08, M5-09 | **engine:** `ParticipantsErased` (names op + public cache drop), `Block`/`Unblock` (`ErrBlocked`, actor stop) | **M4 PR 11 merged** | no |
| 16 | D | M5-08 | blocking (session query, `ForgetUser`, `CloseUser`, listening off, engine calls), reports queue and resolve actions (redactions, purge), audit viewer | 11, 15 (engine calls behind an interface; a no-op until 15) | yes (with the interface) |
| 17 | D | M5-09 | erasure execute + `privacy.erase` job + access export + candidates lookup; erasure e2e with the nickname scan | 10, 11, 15 | the job yes; the actor refresh after 15 |
| 18 | D | M5-08 | admin SPA (`admin.html`, `src/admin/**`), Vite entry, Caddy example | 11 (API), 1 | yes |
| 19 | B | M5-11 | `cf-cache-check.sh`, `ru-probe.sh`, response-size test, staging Caddyfile headers, deploy purge step | 6, 7 | yes |
| 20 | C (+D for admin) | M5-12 | Playwright layout suite and CI job; fixes found at 360 px | 8, 12, 13 | yes |
| 21 | QA | all | §12.3 in a real browser; the user's manual steps of §10 | all | — |

**Interfaces first:** PRs 1 and 2 on day 1–2 (B and A); 3 by day 3 (D). C works from fixtures
generated from the DTOs of PR 1 until the real endpoints land.

**As built (M5 PR 1).** Migration `00013_public_admin.sql` is §2.4 verbatim (13 was free).
Where this document was open, PR 1 chose:

- *Handler interfaces* (`internal/httpapi`): `PublicHandlers` (history: `Auctions`, `Auction`,
  `Participants`, `Lots`; B, PR 7), `Deps.PublicLive http.Handler` (A's `/live`, PR 14, so B and
  A do not share one interface), `PublicPageHandlers` (settings, visibility, redactions; B, PR 6),
  `DashboardHandlers` (A, PR 9), `ReportHandlers` and `PrivacyHandlers` (D, PR 10),
  `AdminHandlers` (D, PRs 11/16/17). A nil handler mounts `notImplementedM5` (501
  `not_implemented`) behind the real route's authentication. The profile
  `GET /api/public/s/{handle}` stays on `auth.Handler` until PR 6.
- *Admin authentication seam:* `Deps.AdminAuth` (an `httpx.Middleware`, D's PR 11) attaches the
  admin session's user; the router adds `requireAdmin` (user with role admin, else 401) on every
  admin route except `auth/login`, `auth/callback` and **`POST /admin/api/auth/logout`** (added:
  the SPA needs a logout; not in §7.3). Without `AdminAuth` every guarded route answers 401. The
  host check compares the host name case-insensitively, ignoring the port; `ADMIN_BASE_URL` must
  have another host name than `PUBLIC_BASE_URL`. App sessions are never attached on `/admin/api`.
- *Limits* in `RouteLimits`: `Dashboard` 4/s burst 8 per user, `Admin` 10/s burst 10 per admin
  user (§7.3 says "per admin session"; keyed by user id). Metrics group `admin` for `/admin/api`.
- *DTO files:* the streamer's page settings (`PublicSettings`, `PublicRedaction`,
  `AuctionVisibility`, …) are in `dto/publicpage.go`, not `dto/public.go`, because
  `PublicRedaction` carries `participantId` and V1's reflection test covers every type in
  `public.go`. List responses are objects with `items` (`AdminUserList`, `ViewerSearch`), never
  bare arrays. `GET /api/v1/auctions?status=ended` items gain `hidden` (omitted when false).
  `AdminReport.message` is set only with `?reveal=1`; `hasMessage` says one exists.
  `DashboardActivity.weekdays` is a 7-entry array, Monday first.
- *Turnstile site key:* the forms read it from **`GET /api/public/config`** →
  `{turnstileSiteKey}` (public group, `max-age=300`, edge 1 h, tag `html` so a deploy purges it).
  Dev defaults both Turnstile values to Cloudflare's always-pass test keys; prod has no default
  (empty = forms off, the handlers answer 503) and refuses the test keys. Both values, both
  `CF_ACCESS_*` and both `CLOUDFLARE_*` are set together or not at all; `CF_ACCESS_*` needs
  `ADMIN_BASE_URL`. The prod warning for a missing Access config is logged only when the admin
  area is on.
- *Staging:* `PLAN_DEFAULT` is required with `ENV=prod`, and staging runs `ENV=prod`, so
  `deploy/staging/setup.sh` sets `PLAN_DEFAULT=pro` and the deploy job sets it too (an app
  created by an older `setup.sh` would otherwise stop starting). A QA run with `free` on
  staging must change the deploy step as well.

**As built (M5 PR 3, plans).** `internal/billing/plan`: `Compute`, `Service` (`For`, `ForMany`,
`Invalidate`) and the override store (`Overrides`, `CreateOverride`, `RevokeOverride`, each
taking the pool or a transaction so the admin writes its audit row in the same one). Choices:

- `Input` gains `MaxModerators` (from `MAX_MODERATORS`), so `Compute` fills
  `Entitlements.MaxModerators` without a second source; an unknown or empty default is `free`.
- "Newest" is the latest `created_at`, ties by the higher id (UUIDv7, so insertion order).
- The service caches each user's **active override rows** for 30 s and computes at read
  time, so a trial ends at its `expires_at` exactly, not up to 30 s late; `Invalidate` drops
  the user on this instance, other instances follow within 30 s.
- Validation: reason 1–500 runes; `expiresAt` must be in the future; a **trial is always of
  `pro` and always has an `expiresAt`** (a `free` trial or an open trial means nothing; a
  `grant` may be either plan and open-ended). Overrides start at the time of the request
  (`starts_at` is not part of the request).
- `app.go` builds one `plan.Service` from `PLAN_DEFAULT` for the dashboard (A, PR 9) and the
  admin area (PR 11).

**As built (M5 PR 4, retention).** `privacy.retention` (`internal/privacy/retention.go`) runs
the four rules of §8.4 in that order, each as its own statement over at most 5,000 rows,
repeated until a batch is short; the privacy-request redaction is batched the same way. The
gauge `auc_retention_last_success_timestamp_seconds` is set only when every rule succeeded;
`auc_retention_deleted_total{kind}` uses `bid_messages`, `reports`, `privacy_requests`
(rows redacted, not deleted) and `admin_audit`. It is registered in every worker process.

**As built (M5 PR 6).** Where this document was open, PR 6 chose:

- *Packages:* `internal/cdn` (`Queue`, `QueueStreamer`, `StreamerTag`, the `cdn.purge` job,
  `Cloudflare` client), `internal/publicpage` (`Resolver` with the 5 s cache, `Store`,
  `Handler` implementing `PublicPageHandlers`). The profile handler and the shared handle
  check (`httpapi.PublicResolve.Page`) live in `httpapi/public.go`; `Deps.PublicPages`
  carries the resolver. `auth.Handler.PublicStreamer` is no longer routed (left in place for
  D to delete with the `auth` changes of PR 11, to avoid a conflict).
- *Resolution* also returns the board's `hideAmounts`/`showChances` and
  `streamer_settings.version` (PR 14 needs them for `PublicRules`). Writes through
  `publicpage` drop the local cache entry after commit; other instances follow within 5 s.
- *Headers:* `httpx.PublicCache(w, class, handle)` with classes `CacheHistory`, `CacheLive`,
  `CacheLiveNone` and a fourth, **`CacheMissing`** (`public, max-age=30`, edge `max-age=60`,
  no tag) for a well-formed handle nobody holds: no write ever purges a handle that does not
  exist, so a newly claimed handle would otherwise stay 404 at the edge for an hour.
  Malformed or non-canonical handles keep the history class without a tag (they can never
  exist). A 503 is never cached (`httpx.NoStoreHeaders`). A private page's 404 on `/live`
  uses `CacheLiveNone` (§4.2 row 3).
- *Profile* of a private page: `private: true` with `showNicknames` and `showTotals` false.
- *Purge job:* `DELETE … FOR UPDATE SKIP LOCKED`, `MaxAttempts: 3`, unique per 15 s period;
  metrics `auc_cdn_purge_requests_total{result=ok|error|skipped}`, `auc_cdn_purge_queue`
  and `auc_cdn_purge_oldest_seconds` (the alert "oldest row older than 5 min" reads this).
  Without `CLOUDFLARE_API_TOKEN` the job deletes the rows and counts `skipped`.
- *Not in PR 6:* filling `AuctionSummary.hidden` in `GET /api/v1/auctions?status=ended`
  needs the list query in `internal/engine` (A's file); A adds `public_hidden` to it.

**As built (M5 PR 5).** `internal/history/project.go` and `jobs.go`:

- `Projector.Project(ctx, auctionID)` locks the auction row (`FOR UPDATE`), loads the
  snapshot at `final_seq` and the streamer's staff ids, calls `Build`, and in the same
  transaction deletes and `COPY`s the three tables, sets `history_version`/`participant_count`
  and queues `s:{handle}`; after commit it drops the local resolution cache
  (`OnProjected`). A live or missing auction is skipped. A missing snapshot
  (`ErrSnapshotMissing`) or `ErrNotProjectable` cancels the job (`river.JobCancel`, no
  retries); the sweep tries again every 5 min and `auc_history_projections_total{result=
  "failed"}` counts it. Other errors retry (10 attempts).
- Jobs: `history.project{auctionId}` (unique by args for 1 h, 1 min timeout),
  `history.sweep` (every 5 min, ≤ 500, `RunOnStart`; uses the River client from the job
  context), `history.reconcile` (every 24 h, unique per 20 h, `RunOnStart`, 30 min timeout).
  The reconcile also flags a lot set that differs from the snapshot's and re-projects
  directly (not through a job, which the 1 h uniqueness could swallow). A mismatch in
  `auctions.total` cannot be repaired by a re-projection and is reported on every run.
- The end hook inserts the job from a goroutine with a 5 s timeout (`app.queueProjection`);
  the cdn writer helper of this step is `cdn.Queue`/`QueueStreamer` from PR 6.

**As built (M5 PR 7).** Public history: queries in `internal/history/public.go`
(`PublicQueries`), builders at the end of `dto/public.go` (`NewPublicAuctionList`,
`NewPublicAuctionDetail`, `NewPublicParticipantList`, `NewPublicPopularLots`; they take the
read-model rows, `PublicSettings` and the text filter), handlers in
`httpapi/public_history.go` (`NewPublicHistory`, wired in `app.go`). Choices:

- *Only projected auctions are public:* every list and detail also requires
  `history_version IS NOT NULL`. An ended auction appears once projected (the projection
  purges the page), never as a row with zero lots and participants.
- *Canonical query:* checked before the handle is resolved, so a 400 touches no database
  (tested by counting pool acquires); cached like history and tagged `s:{handle}` when the
  handle is well-formed. Values are compared after percent-decoding: two encodings of one
  value are two edge cache entries with the same answer (the per-IP limit bounds that); the
  frontend's `publicUrl()` encoding is not imposed. `to − from` is counted in days of the
  dates as given (`2025-01-01…2026-01-02` = 366 is allowed). The profile and the detail take
  no parameters (any → 400). A malformed cursor → 400; an auction id that is not a UUID → 404
  `auction_not_found` without a query.
- *Profanity* (`profanity.Default().Clean`) on auction names, type labels, winner and lot
  names, contributors, participant nicknames and popular-lot names while
  `profanity_filter` is on.
- *Admin-hidden lot names:* the detail and the winner say `nameHidden` with `""`; popular
  lots take the name and links of the latest lot whose name is not hidden, and leave out a
  group whose every name is hidden. Name and links of a group follow `ended_at DESC,
  auction_id DESC, number` (A's §11.5 note).
- *Participants ranking:* ties after `bids, auctions, nickname` break on participant id.
  Contributors: the first 20 per lot by first bid.
- *Winner chance and lot chances:* `history.ChanceBp` (was `dashboard.ChanceBp`, see §11.6); lot chance = effective / Σ effective of
  the auction's lots, only with history totals.
- **Popular lots missed the budget** on the §12.2 fixture (430 ms: distinct bidders per lot key
  from 333,000 `history_bids` rows). As §3.4 foresaw, the projection now stores each lot's
  distinct non-staff bidders in **`history_lots.bidder_ids uuid[]`** (migration **`00014_history_lot_bidders.sql`**, written by
  the projector from `Build`'s bid rows, so `Build` is unchanged), and the query counts
  distinct `(lot_key, bidder)` pairs from those arrays with `SET LOCAL work_mem = '32MB'`
  (the ~300,000 pairs of a busy year are hashed in memory instead of spilling to disk):
  ~120 ms. The participants ranking aggregates `history_participants` per participant before
  joining `participants` and checking redactions (5,000 rows instead of 116,000): ~35 ms.
  `history.Version` is not bumped: no projection has shipped; a development database
  re-projects with `UPDATE auctions SET history_version = NULL`.
- *EXPLAIN fixture* (`history/public_explain_test.go`, always on, ~15 s): one streamer, 500
  auctions (every 10th hidden), 10,000 lots, 500,000 bids, 5,000 viewers; every query, best of
  three `EXPLAIN (ANALYZE, TIMING OFF)` runs, under 200 ms (popular lots ~120 ms,
  participants ~35 ms, the rest < 3 ms when run alone; under the full parallel test suite on
  one shared Postgres expect up to about 1.6×), and
  `history_bids` never scanned sequentially. With one streamer owning every row the planner
  rightly reads `history_lots` and `history_participants` in full, so "index scans" is
  asserted only for `history_bids`. `AUC_EXPLAIN_SMALL=1` builds a tenth for quick runs.
  On CI (`CI` set) the time check allows 500 ms: GitHub's runners are two to three times
  slower, and popular lots took 235 ms there with the same plan, failing `main`. The 200 ms
  target itself is unchanged, and the plan check is as strict on CI. Faster formulations
  were tried on the full fixture (`count(DISTINCT)` 285 ms, `GROUP BY lot_key, pid` 116 ms,
  per-key arrays 132 ms, against 90 ms for the current `DISTINCT`); none is faster.

**As built (M5 PR 10, intake).** `privacy.Intake` (`internal/privacy/intake.go`) serves
`POST /api/v1/reports` and both privacy request routes; `privacy.Turnstile` verifies tokens.
Choices:

- *Order of checks:* body and fields (400) → `verifyTwitch` without a session (401) → per-IP
  limit (429) → global ceiling (503 `busy`) → Turnstile (400 `turnstile_failed`, 503 when
  Cloudflare or our secret fails) → handle (404, reports only) → insert. A limited request
  never reaches Cloudflare; a failed Turnstile still spends the IP's token.
- *Limits* are token buckets in memory keyed by the client's /32 or /64 (never stored or
  logged): reports 5/h per IP and 300/h overall; privacy requests 3/day per IP and 50/h
  overall; **status checks 30 per 10 min per IP** (not in §8.1; the token makes guessing
  hopeless anyway). They are per instance until Stage 2 (ADR-0006).
- *Turnstile:* `remoteip` is not sent. `invalid-input-secret`, `missing-input-secret`,
  `internal-error`, a non-200 or an unreachable endpoint → 503 (our problem, not the
  visitor's). Tokens longer than 2,048 bytes fail without a call. Tests use a fake siteverify
  with the semantics of Cloudflare's test keys; the real service is never called.
- *Reports:* `handle` is normalised like a claimed handle (`@`, case); `auctionId` is required
  for `auction` and `lot`, `lotNumber` for `lot`, `targetText` (trimmed) for `nickname`; an
  `auctionId` is stored as given, unchecked (a check would reveal hidden auctions). `locale`
  empty → `en`. Text fields reject control characters (newlines and tabs allowed in `message`).
- *Privacy requests:* handles are stored as typed minus a leading `@`, nicknames as typed;
  both lists are trimmed and de-duplicated case-insensitively. `verifyTwitch` with a session
  whose user has no Twitch login → 400 `invalid`. The status token is 32 random bytes;
  `status_token_hash` is the SHA-256 of those bytes. An unknown id and a wrong token answer
  the same body after the same work.

**As built (M5 PR 11, admin core).** `internal/admin` (handlers), `internal/admin/audit`
(the audit writer, importable by `auth` for the CLI), `auth/admin.go` (admin sessions, login,
`SetAdmin`), `auth/cfaccess.go`. Choices:

- *Admin sessions* are not cached (every admin request reads its row), so a role revoke, a
  block or a logout applies at once; the lookup requires `kind = 'admin'`, `role = 'admin'`
  and `blocked_at IS NULL`. The app lookup now requires `kind = 'app'`. The admin cookie is
  `SameSite=Strict` (the login state cookie stays `Lax` for the redirect back from Twitch);
  a consequence is that the callback cannot see (and end) a previous admin session in the
  same browser, which then expires within its 8 hours.
- *Login errors* land on the admin SPA as `/?error=` with `not_admin` (unknown account, not
  an admin, blocked), `login_failed`, `login_cancelled`, `login_expired`, `login_unavailable`.
- *Cloudflare Access* (`Cf-Access-Jwt-Assertion`, RS256, issuer `https://{team}`, `aud`) wraps
  the admin session middleware, so it covers every `/admin/api` route including login; a
  missing or invalid token → 403 `forbidden`. Keys come from go-oidc's remote key set, which
  caches them and refetches when a token names an unknown key (rotation) rather than every
  hour.
- *`api admin grant|revoke`* write their `admin_audit` row (summary `{before, after, actor:
  "cli"}`) in the same transaction as the role change; revoke also deletes the user's admin
  sessions (app sessions stay).
- *User lookup* (`q`, 1–100 runes): user uuid; handle exact or prefix (≥ 3 handle
  characters, `_` literal); Twitch user id; Twitch display name (case-insensitive exact).
  ≤ 20 rows, exact handle first. Audited as `user.search` with the matched ids in `target_id`
  (comma-separated) and `{results: n}`; the query itself is not stored (it may be a name).
- *Reads of personal data* (`user.search`, `user.view`) run in a transaction that writes the
  audit row; if the audit write fails the response is 500 and nothing is shown.
- *Plan overrides:* 201 with the `PlanOverride`; summary `{overrideId, kind, plan,
  expiresAt, before, after}` (`before`/`after` = `{plan, source, until}`); revoking a revoked
  override → 409 `conflict`. Later handlers (blocking, reports, audit, privacy) answer 501
  until steps 16 and 17.
- *`auth.Handler.PublicStreamer`* (unrouted since PR 6) is deleted with `Store.PublicStreamer`
  and `publicCache`; its canonical-spelling and reserved-handle tests moved to `httpapi`
  (`TestPublicProfileRefusesWithoutQuery`, against `PublicResolve.Profile`).

**As built (M5 PR 16, blocking, reports, audit viewer).** Choices:

- *Engine calls* go through `admin.Engine` (`Block(ctx, streamerID) error`, `Unblock(streamerID)`,
  the signatures of A's `engine/public.go`); `app.go` passes the engine, so a running auction
  stops too. The cached resolution of the streamer's public page is dropped at once.
- *Block* (re-login): 409 `conflict` when already blocked or when the admin blocks their own
  account. The transaction deletes **every** session of the user (app and admin), sets
  `listening = false`, queues `s:{handle}`; after commit: `Sessions.ForgetUser`, `hub.CloseUser`
  (4401), `engine.Block`, and `integrations.SetListening(false)` (its own transaction with the
  apply job, status `active` → `paused`) when the streamer has a connection. A blocked
  non-streamer gets only the session part. *Unblock* (re-login): 409 when not blocked; queues
  the purge, calls `engine.Unblock`; listening stays off. The app login callback refuses a
  blocked user with `/login?error=blocked` (the frontend's login page needs that message, C).
- *Purge* rows are queued with B's `cdn.QueueStreamer` (PR 6) in the block, unblock and
  resolve transactions.
- *Reports queue:* open groups oldest first (a queue), closed groups by their newest report
  first; 50 groups per page, cursor = base64url `unixnanos|key`; `key` = md5 of the group's
  columns. `report.list` is audited once per page.
- *Report detail:* one audit row per call: `report.view`, or `report.reveal` (instead of
  both) when `?reveal=1`.
- *Resolve:* 1–200 ids, all open (404 unknown, 409 when any is closed); `hide_lot_name`,
  `hide_nickname` and `block_streamer` need reports of one streamer, `hide_lot_name` of one
  auction and lot number (400 otherwise). The lot id is looked up in `history_lots` (ended),
  else in the latest snapshot, else in the running or frozen auction (`engine.AdminState`;
  snapshots are written every 200 events, so a new lot is usually only there),
  and the auction must be the streamer's (a report's `auctionId` is unchecked input). An
  existing streamer redaction is taken over (`by_admin = true`). `block_streamer` needs a
  fresh login and blocks like *Block* (already blocked → the reports still close). One
  `report.resolve` row per call (target ids comma-joined; summary `{action, streamerId,
  auctionId?, lotNumber?, participantId?, blocked?}`); `dismiss` → status `dismissed`, every
  other action → `actioned`.
- *Audit viewer:* newest first by id, 100 per page, cursor = last id; filters exact; each
  page read writes one `audit.view` row with the filters.

**As built (M5 PR 17, erasure, access export, candidates).** Choices:

- *Engine call:* the job tells running actors through `privacy.ErasureNotifier`
  (`ParticipantsErased(ctx, streamerID, ids)`, A's stub signature), once per streamer per
  committed batch. `app.go` passes the engine; a process without the api role notifies the
  instances that have one (`engine.NotifyErased`). The erasure e2e
  (`internal/app/erasure_e2e_test.go`) checks the ended auction, totals, `/verify`, the tables
  and the nickname scan, and the running auction.
- *Scope* (PD5-17): Execute refuses (400) participants of streamers the request does not name,
  unless they match its verified Twitch login.
- *Candidates* (`GET /participants`, the request detail): a verified Twitch id matches the
  `twitch` identity at every streamer **and** the account's own manual identity
  (`user:<userId>` of the user with that Twitch login); handles × nicknames match exactly,
  case ignored. Bid counts, first and last from `history_bids` (ended auctions only). More
  than 200 matches are cut at 200. `participant.search` rows carry the matched ids and
  `{by, results}`, never the nickname.
- *Queue:* no status = `open`, `running`, `failed`, oldest first; one status alone the same,
  except `done` and `rejected`, newest closed first; 50 per page, cursor base64url
  `unixnanos|id`. Each page or detail read is one `privacy.view` row (list: ids comma-joined).
  The detail has no candidates after the 30-day redaction.
- *Execute* (re-login): erasure requests in `open` or `failed` only (409 otherwise, 409 for an
  access request); 1–200 participant ids that exist (400 otherwise). Sets `running`, `scope`,
  `decided_by`, `decision_reason` and inserts `privacy.erase` in the same transaction; 202.
  The job (`QueueDefault`, 5 attempts) runs batches of 200 as §8.2, marks `done`, and marks
  `failed` after the last attempt; a request not `running` is skipped. `erasure_log.executed_by`
  is `decided_by`.
- *Deviation from V7:* the job also sets `reports.target_text` to "Anonymous" for `nickname`
  reports at the erased participants' streamers whose text equals the old nickname (case
  ignored). Without it the nickname scan (§12.2) fails for 12 months after such a report
  closes. Report messages (free text) are not searched.
- *Reject:* `open` or `failed` → `rejected`, `closed_at`, `decided_by`, reason; 204.
- *Export* (re-login): access requests only; the admin chooses the participants
  (`?participantIds=a,b`, 1–200, from the candidates); `open` or `done` (re-download). Ended
  bids from `history_bids` (lot name from `history_lots`), live bids from `engine.Current` +
  `engine.AdminState` (lots and pending, also of a blocked streamer; text key = split group or bid id),
  messages from `bid_texts`. The first export sets `done`, `closed_at`, `scope`, `decided_by`.
  Sent with `Content-Disposition: attachment`. One `privacy.export` row per download with
  counts only.

**As built (M5 PR 18, admin SPA).** Choices:

- `frontend/admin.html` + `src/admin/` (own router, one Pinia store `admin` with `/me`, own
  `fetch` wrapper `src/admin/api.ts`). It imports `@/shared/ui` and the generated DTOs only; a
  unit test fails on any other `@/` import. English only (internal tool; no `admin.*`
  messages in the app's i18n, so the app bundle does not carry them).
- `vite.config.ts`: `build.rolldownOptions.input` (`main` = `index.html`, `admin` =
  `admin.html`; Vite 8's name for `rollupOptions`). C's frontend PR adds `build.manifest` and
  `build.rolldownOptions.output` (the `public` chunk group) in the same place; whichever lands
  second merges the two into one `build` block (`manifest`, `rolldownOptions: {input,
  output}`). Also a dev-only middleware that
  rewrites HTML page loads on `admin.*` hosts to `/admin.html`, `server.allowedHosts:
  ['admin.localhost']`, and one more dev proxy entry, `/admin/api` → the backend with
  `changeOrigin: false` (the backend matches `Host` against `ADMIN_BASE_URL`; without it the
  SPA cannot reach the API in dev). Dev: `ADMIN_BASE_URL=http://admin.localhost:5173`, open
  `http://admin.localhost:5173/`.
- Re-login: before block, unblock, erasure execute, access export and `block_streamer` the
  SPA compares the login's age (from `/me` plus time since) with 540 s and, when older, sends
  the admin through `/admin/api/auth/login?returnTo=<current page>` before asking for the
  reason; any `reauth_required` answer does the same. The action is not replayed: the admin
  repeats it on the same page.
- Every write asks for a reason in a dialog (1–500 characters). Report messages stay
  collapsed until "Reveal (audited)". Privacy candidates: a verified Twitch identity starts
  checked, free-text matches unchecked (PD5-15); more participants can be added from the
  lookup. The access export downloads as `privacy-export-<id>.json`.
- `deploy/staging/Caddyfile` has the admin host as a commented block (and the note to refuse
  `/admin.html` on the app host once it is enabled).

**As built (M5 PR 19).** M5-11 automation (§10.1):

- `scripts/cf-cache-check.sh <base-url> <handle> [auctionId]`: the HTML of `/@handle` (and the
  auction page), every `/assets/*` that HTML references, and the history JSON (profile,
  auctions, auctions by `TYPE` (default `games`), participants, lots by `TYPE`, config,
  detail). `METRICS_URL` must be reachable from where the script runs (staging's `/metrics` is
  not public); it requests every URL once first so the counter compares only the checked
  round. Only GET requests.
- `scripts/ru-probe.sh <base-url> <handle>`: the same HTML, assets and JSON plus `/live`; the
  table also has the status and `cf-cache-status`; exit 1 when a row is flagged.
- Response sizes: `dto/size_test.go`, 50 lots with links on half, 20 contributors each and
  every switch on (the largest form): detail 22.5 KB raw, **10 KB gzip** (budget 16 KB); with
  the defaults 1.8 KB gzip; list of 20, participants 50 and popular lots 50 each ≤ 1.2 KB gzip.
- `deploy/staging/Caddyfile`: the `@public_html` lines of §4.4 (`caddy validate` passes with the
  pinned image).
- `.github/workflows/staging.yml`: a last deploy step, after the smoke check, purges tag `html`
  when both `CLOUDFLARE_API_TOKEN` and `CLOUDFLARE_ZONE_ID` secrets are set (secrets cannot be
  read in `if:`, so the shell checks them) and otherwise prints that there is nothing to purge.
  A failed purge fails the run (the new revision is already live; old HTML could stay at the
  edge up to a day), so somebody notices.
- Roadmap Stage 1 notes carry the production Caddyfile lines and the deploy purge.
- *For C (second commit of this step):* the CI step `npm run check:budget` (C's
  `check-public-budget.mjs`) lands with C's frontend PR, which adds the script. DTO gaps C found:
  - `AuctionState.hidden` (omitted when false) on `GET /api/v1/auctions/{id}` only, read from
    `auctions.public_hidden` in the httpapi handler after `engine.State` checked access (503 if
    that read fails, rather than a wrong "visible"). Not on `AuctionMeta`: the engine builds
    that and the `auction` op replaces it, and visibility is not an auction event.
  - `Bid.staff` (omitted when false): the bid's participant is `user:<id>` (§2.2). **A fills it**
    in the engine's view (the names map is loaded from `participants`; `source_user_key LIKE
    'user:%'`); until then it is always absent.
  - `TypeCount.typeLabel` and `WinnerRow.typeLabel` (omitted for built-in types, as
    `AuctionSummary.typeLabel`). **A fills them** in the dashboard queries (step 9).

### 11.3 Starting before M4 PR 11

M4 PR 11 changes `internal/engine` (rollback preparation, preview, `state?atSeq`, `/verify`) and
the board UI. Everything in M5 except PRs 14 and 15 avoids `internal/engine` and
`internal/auction` and can be built on today's main: A starts with PRs 2 and 9 (new packages),
then 14 and 15 once PR 11 is merged (A owns PR 11 too, so it lands first). C's PR 8 does not touch
the board components PR 11 changes; the `/history` toggles touch `features/history` only. D's
erasure job (17) works without 15: names in running actors refresh when 15 lands (until then a
running auction shows the old name until its actor restarts; acceptable in development only — 17
must not be released without 15).

### 11.4 Per-engineer path

- **A:** 2 → 9 → (PR 11 of M4) → 14 → 15.
- **B:** 1 → 5 → 6 → 7 → 19 (and reviews 14).
- **C:** 8 → 12 → 13 → 20.
- **D:** 3 → 4 → 10 → 11 → 16 → 17 → 18 (+ admin part of 20).

### 11.5 As built (M5 PR 2: pure libraries)

Where §2.2, §2.3, §5.2, §6.2 and §3.3 left a choice open:

- **`history.Build`** returns `Rows{Lots []LotRow, Bids []BidRow, Participants []ParticipantRow,
  ParticipantCount}` (one struct per table, fields as the columns). Lots are in place order, bids
  by lot place then position, participants by id. Staff participants get a row with
  `staff = true` (the table has the column); `ParticipantCount` counts the others. `Build` runs
  `auction.Check` and returns `ErrNotProjectable` (wrapped) for a live auction, a non-empty queue
  or a broken snapshot; `staff == nil` means nobody is staff. `history.Version = 1` lives in
  `build.go` (it versions `Build` and `LotKey`). The property test generates random ended
  snapshots directly (the random command generator is internal to `auction`'s tests); the
  engine-driven property is the reconciliation test of PR 9.
- **`history.LotKey`.** A link that does not parse as http(s) with a host is skipped; none left →
  the name. Shikimori ids take an optional one-letter prefix (`[a-z]?`), any `shikimori.*` host;
  IMDb ids are lower-cased; `url:` keys keep the path's case (decoded), drop a default port and
  keep any other. Only the store shapes listed in §2.3 reduce to ids (no `youtube.com/shorts`).
  Names keep combining marks as letters.
- **Profanity** (`internal/profanity`). API as §6.2 plus `New(Lists)` for custom lists.
  - A word is a run of letters, digits, marks, `@`, `$`, invisible format characters and
    enclosed letters (`ⓕ`). A word with no letter (`455`, `5318008`) is never masked.
  - Repeated letters: the skeletons are run-length encoded and an entry matches when every run is
    at least as long as the entry's, so `asss` matches `ass` but `as` does not (plain collapsing
    would mask "as"). Roots run on the collapsed Cyrillic skeleton.
  - An entry is compared with the skeleton of its own script: Latin entries with the Latin
    skeleton, Cyrillic ones with the Cyrillic skeleton. Phonetic Latin spellings of Russian
    (`blyat`, `pizdec`) are entries of `ru.txt`.
  - Roots (`ru_roots.txt`): `еб` before a vowel, `л` or `н` (`ебло`, `ебнуть`), never after a bare
    `с`/`не` (`себе`, `небо`); `бля` only before `д`, `т` or the end (`бляха`, `бляшка` pass);
    `г[ао]ндон`; `дроч` added. Each root has a required literal that gates the regular
    expression (cost).
  - Split letters: up to 3 separator characters between letters; the whole span is masked, the
    separators too (`f.u.c.k` → `f******`). Masking keeps the first visible character whatever it
    is (`$hit` → `$***`).
  - Known limits, for the PO review: a non-word character inside a word (`f*ck`, `b!tch`) and
    compounds without a listed prefix (`идинахуй`) pass. Left out of the lists because of titles:
    `dick`, `cum`, `damn`, `hell`, `sex`, `butt`, `suck`, `hentai` (see the list headers).
  - Benchmark (`BenchmarkClean64`, `BenchmarkCleanLotName`; Ryzen 9 5900X, `-cpu 1`, idle):
    `Clean` of a 64-rune nickname 1.2–3.4 µs (≤ 5 µs; up to 4.9 µs on a loaded machine), a
    200-rune lot name 5.7 µs (2,000 lots ≈ 11 ms); no allocation when nothing matches.
    `golang.org/x/text` becomes a direct dependency.
- **`dashboard.Reference(snapshots []auction.Auction, staff func(string) bool, f Filter)
  (Figures, error)`.** `Filter{From, To, Type, Loc, Bucket, LotType}`; figures are untruncated in
  a fixed order (viewers and lots by id/key, winners newest first) and the reconciliation test
  sorts them as the endpoint does. It reads the snapshots directly, not `history.Build`, and
  shares only `TextKey`, `Effective` and `LotKey`. Choices:
  - Series: only buckets with an auction, named by the local start date (`YYYY-MM-DD`).
  - Money: a bid with a currency and no original amount adds 0 to its currency.
  - Channel points: `dashboard.IsChannelPoints` (`twitch`, later `kick`, `vkvideo`).
  - Popular lots apply `type` too when given (the route sends none). Name and links come from
    the latest lot by `ended_at DESC, auction_id DESC, number ASC`; the SQL's `array_agg` must
    order the same way (§3.4 orders by `ended_at` only).
  - `dashboard.ChanceBp(effective, pool)` (now `history.ChanceBp`, see §11.6) is the §2.2 winner chance (half up, nil for pool 0),
    for the public builders too.
- **`engine/public.go`** (stubs until PRs 14/15): `PublicLive(ctx, auctionID, PublicRules)
  (PublicSnapshot, error)` answers `ErrUnavailable`; `ParticipantsErased(ctx, streamerID,
  participantIDs)` and `Unblock(streamerID)` do nothing; `Block(ctx, streamerID) error` returns
  nil. `ErrBlocked` is declared now so handlers can map it (403 `blocked`, public 404
  `streamer_unavailable`).

### 11.6 As built (M5 PR 9: dashboard and viewer profile)

`internal/dashboard`: `Handler` (implements `httpapi.DashboardHandlers`; wired in `app.go` in one
`Deps.Dashboard` line), `Store` (the SQL), `Plans`. Where §5 left a choice open:

- **Gating seam.** The handlers depend on `dashboard.Plans{Dashboard(ctx, streamerID) (bool,
  error)}`, the streamer's `Entitlements.Dashboard`, not on `internal/billing/plan` (built in
  parallel). `app.go` adapts `plan.Service` to it with `dashboard.PlansFunc`, so an admin grant
  opens the dashboard.
- **F requires `history_version IS NOT NULL`.** An auction that ended seconds ago and is not
  projected yet is left out of every figure (counts, winners and bid figures alike) until its
  rows exist, so the figures always describe one set of auctions. Each figure query joins its
  read-model rows to the CTE of F; the summary and the profile run their queries in one
  read-only repeatable-read transaction.
- **Access.** No `streamer` parameter means "my own dashboard"; a user without a handle (a
  moderator who forgot `?streamer=`) gets 403 `handle_required`. `streamer` naming one's own
  handle (any case) is the streamer. A moderator of a **blocked** streamer gets 403 `blocked`
  (after the role check). Search and profile accept `streamer` too but refuse moderators (403
  `forbidden`), as §12.2 expects. The plan is checked before any parameter (a free plan with a
  bad `from` is 403 `plan_required`).
- **Parameters.** `to` defaults to now and `from` to `to − 90 days`; `from < to ≤ from + 366
  days` and one hour (366 local days that include the end of summer time); RFC 3339 only. `tz` defaults to `UTC`; `Local` and zones Go cannot load are 400, a
  zone PostgreSQL does not know is 400 too. `type`/`lotType` must be a built-in type or
  `custom:<id>`. Unknown parameters are ignored (these routes are private and `no-store`; V2 is
  for public routes only). `GET /dashboard/lots` takes no `type`: popular lots group the lots
  of every auction of the range by lot type.
- **Sort orders** (ties): viewers by the figure descending, then amount descending, then
  participant id; lots by the figure descending, then auctions descending, then key (byte
  order, `COLLATE "C"`). The reconciliation test sorts the reference the same way.
- **Viewer rows.** Nickname is `Anonymous` for an erased participant; `source` is the
  participant's source. Moderators get no `participantId`.
- **Search** (`q`, 1–64 runes): `lower(nickname) LIKE lower(q) || '%'` with `%`, `_` and `\`
  escaped (index `participants_nickname_idx`); erased and staff participants are not listed;
  ordered by lower-cased nickname, then id.
- **Profile.** Any participant of the streamer (404 otherwise, and for a malformed id). Totals
  (amount, bids, auctions, wins, first/last bid) are all-time and on every page; bids are 50 per
  page, newest first, cursor `created_at|bid_id` (base64url, like the auction list's). A message
  is shown while its `bid_texts` row exists and has not passed `expires_at`;
  `messageExpired` is true when the row passed `expires_at`, or is gone and the bid is older
  than 12 months. Winners page by `ended_at|id` in the same format.
- **Errors.** A statement timeout or the 5 s request budget → 503 `unavailable` with
  `Retry-After: 5`; other database errors → 500 `internal` (logged).
- **Reconciliation test** (`dashboard/reconcile_test.go`): the generator (`gen_test.go`) plays
  40 auctions over 120 days through the real engine with random commands (Twitch and donation
  bids with a currency, typed names, the streamer's own bids, splits, merges, removals, deletes,
  locks, undo, rollback, type changes, loads with store links; ends by top bid, wheel and
  none), erases one viewer and hides one auction. **B's projection worker is not on this
  branch:** a test helper `projectForTest` writes `history.Build`'s rows the way §2.2 describes
  (delete, `COPY` × 3, `history_version`, `participant_count`). Ten filters (two full-range,
  eight random instants; zones UTC, Moscow, Los Angeles, Tokyo; both buckets; with and without
  `type`) compare every figure of every endpoint and sort with `dashboard.Reference` by
  `reflect.DeepEqual`, winners across pages; the test also checks points = Σ `auctions.total`
  and the split of points, and fails if the random fixture misses a case (each end method, lot
  type ≠ auction type, a locked lot, a split, a negative correction, a staff bid, a currency,
  each source, one Steam key in ≥ 2 auctions).
- **EXPLAIN** (`TestExplain`, only with `AUC_DASHBOARD_EXPLAIN=1`): two streamers, each 500
  auctions over a year, 1,000 bids per auction (500,000 each, 1,000,000 rows), 20 lots, 5,000
  viewers with a skew; PostgreSQL 17, warm cache. 90-day range: series, winners and the
  auction CTE use `auctions_ended_idx`; activity uses `history_bids_time_idx`; active viewers
  and viewers use `history_participants_time_idx`; lots use `history_lots_key_idx` and
  `history_bids_time_idx`; totals and money take a parallel seq scan of `history_bids` (the
  planner's choice at ~12 % of the table; 30–45 ms). 366-day range (half of the table): seq
  scans, as expected. Search uses `participants_nickname_idx`; the profile uses
  `history_participants_streamer_idx` and `history_bids_participant_idx` (the page is cut in a
  CTE before the joins). Times: summary ≈ 0.25 s (90 d) / 0.8 s (366 d) for its five queries,
  viewers 0.13 / 0.64 s, lots 0.07 / 0.33 s, winners and profile < 1 ms — inside the 5 s
  budget, above the public pages' 200 ms target (which does not apply to the dashboard).
- **On B's platform base.** `dto/public.go` (B's PR 7) called `dashboard.ChanceBp`, and the
  dashboard's handlers import `dto`: an import cycle once both are in one tree. `ChanceBp`
  moved to `history` (`build.go`, pure; its table test with it), and `dashboard` and `dto` call
  `history.ChanceBp`. B's projection worker is in the base now; the reconciliation test keeps
  `projectForTest` (no River client needed), which writes the same rows except
  `history_lots.bidder_ids` (PR 7's column, not read by the dashboard).

### 11.7 As built (M5 PR 15: erasure and blocking in the engine)

- **`Block(ctx, streamerID)`** marks the streamer blocked on this instance, asks each of its
  running actors to stop with the new reason `blocked` (as a drain: final snapshot when the
  state moved, lease released; it also closes the reward binding like an end) and waits for
  them until `ctx` ends. **`get()` refuses with `ErrBlocked`** when the streamer is blocked
  on this instance *or* `users.blocked_at` is set (the auction-row query joins `users`), after
  the access check and before the ended check, so other instances and restarts refuse too and
  a refused request never activates an actor; an activation that finishes after `Block` is
  dropped. `Unblock` clears the in-memory mark only: the row decides once the admin's
  transaction cleared `blocked_at`. The live auction stays live and unchanged.
- **Mapping.** `ErrBlocked` → 403 `blocked` (`engine.ErrorResponse`); a WebSocket subscribe
  gets the existing `forbidden` error (no new realtime code); `Deliver` and
  `SubmitIntegration` return `ErrBlocked` as an error, so an inbox row delivered while the
  streamer is blocked stays pending and is retried by ingest until unblock (listening is off
  meanwhile, so few rows reach this; D decides in PR 16 whether to drop and refund them).
- **`ParticipantsErased(ctx, streamerID, ids)`**, for each running actor of the streamer:
  reads the message keys the actor holds, checks them against `bid_texts` outside the actor
  goroutine, then in one step between batches sets the erased participants' names to
  `Anonymous`, forgets the messages that are gone, and, when anything changed, sends every
  subscriber a fresh snapshot (`resyncSubscribers`, not the `names` op, which no client
  handles yet). Failures are logged; actors that are not running read the erased rows when
  they activate. It also drops the actor's public snapshot cache (PR 14, §11.8).

### 11.8 As built (M5 PR 14: public live board)

Built on B's PR 6 (merged into this branch): `httpapi.PublicResolve.Page` and
`httpx.PublicCache`. The handler is `httpapi.PublicLive` (`httpapi/public_live.go`,
`NewPublicLive(logger, resolver, engine)` into `Deps.PublicLive`); the engine side is
`engine/public_live.go`. Where §3.3 was open or did not work as written:

- **Rules** (`httpapi.PublicRulesOf`): as §3.3, from the resolved page; `Version =
  public_settings.version << 20 + streamer_settings.version`.
- **Handler.** No live auction or `public_hidden` → `state: "none"` (`CacheLiveNone`), without
  asking the engine. Engine `ErrNotFound` (ended since the 5 s resolution) → `none`;
  `ErrBlocked` (blocked since the resolution) → 404 `streamer_unavailable` with the live class;
  any other error → 503 `no-store`. `If-None-Match` is compared weakly (a list, `W/`, `*`).
- **serverTimeMs and the ETag (changed).** The cached body may be seconds old, and a 304
  revalidation at the edge resets `Age`, so a body frozen at build time makes the client's
  `endsAtMs − (serverTimeMs + Age)` wrong by the body's age. The body is therefore encoded once
  with `serverTimeMs` 0 and split around it: **while the timer runs** every response gets the
  time it is served and **no ETag** (no two bodies are equal, so no 304); otherwise the body is
  fixed at build time and gets the weak ETag `W/"{auctionId}-{seq}-{rulesVersion}-{fnv64a}"`,
  the hash over the body without `serverTimeMs` (unused when the timer is not running), so a
  rebuild that changed nothing still answers 304.
- **Freshness.** Hit when the cached board's seq equals the actor's (`pubSeq`, stored after each
  loop iteration), the rules version matches **and it is younger than 5 s**; else stale when
  younger than 500 ms; else rebuilt. The 5 s bound is new: redactions (B's writes) and erasures
  made on another instance do not reach the actor, so the board re-reads them at most every
  5 s, the resolver's own lag. `ParticipantsErased` and a reload drop the cache at once (a
  generation counter keeps a build that read older state from storing it).
- **Build** copies the top 100 lots (effective desc, number asc), Σ max(0, effective) over all
  lots, the timer and each shown lot's distinct bidders by first bid out of the actor in one
  `query`; then, outside the actor, one query returns which of those bidders are erased, staff
  (`manual`/`user:` keys) or redacted, and which lots of the auction an admin hid (name `""` and
  `nameHidden`). Contributors: first 20 that are not left out. Chances:
  half up over the whole pool, so the board's chances sum to less than 10000 when lots are cut.
  Profanity (`profanity.Default().Clean`) on the auction name, type label, lot names and
  nicknames. Concurrent misses with the same rules share one build (a per-actor in-flight call,
  not `x/sync/singleflight`, to keep `go.mod` unchanged), with its own 3 s timeout so one
  cancelled request does not fail the others.
- **Activation and idling.** `PublicLive` activates as `State` does (no access check). A public
  read stamps `pubRead`; the actor does not idle out until `IdleAfter` after the last read, so a
  watched board does not reload every `IdleAfter`.
- **Metrics:** `auc_public_live_builds_total`, `auc_public_live_requests_total{result=hit|stale|build}`
  (`build` counts every request answered by a build, its own or a shared one).
- **Known limit:** with two instances (blue/green) the actor lives on one; a public request on the
  other waits `AcquireRetry` and answers 503, as commands do. Cloudflare's `stale-if-error=60`
  covers the switch.

### 11.9 As built (A: the DTO fields B added for C, M5 PR 19)

- **`Bid.staff`.** The engine's view keeps a `staff` set beside its names: loaded with the
  names from `participants` (`source = 'manual' AND source_user_key LIKE 'user:%'`, the same
  test as the projection and the live board), and the acting user's own participant joins it
  when one of their commands resolves it. `dto.PrivilegedView.Staff` feeds `NewBid`, so
  snapshots, ops, ended auctions and both audiences (amounts masked or not) carry it. A typed
  queue nickname is always `name:…`, never staff. Pruned with the names.
- **`typeLabel`** on `TypeCount` (summary `byType` and every series bucket) and `WinnerRow`:
  from `auctions.type_label`. A custom type is named by the label of its **latest auction in
  F** (`ended_at DESC, id DESC`; the series uses the same name in every bucket, so a chart
  legend has one name per type); a winner row carries its own auction's label. Built-in types
  have none (omitted). `dashboard.Reference` computes the same (`AuctionCounts.TypeLabels`,
  `WinnerRow.TypeLabel`), and the reconciliation fixture switches every fourth auction to a
  custom type with one of two labels in turn (the coverage check requires a custom-type
  winner and two labels).
- **`AuctionSummary.hidden`:** `public_hidden` is one of the engine's summary columns, so
  `GET /api/v1/auctions?status=ended` items (and `GET /api/v1/auctions/current`) carry it.
- **Wired (2026-12-31):** `app.go` gates the dashboard through `plan.Service` and passes the
  engine to the admin area and the erasure job (`internal/app/m5_seams_e2e_test.go`).

---

## 12. Tests and QA

### 12.1 Domain and pure packages (A, CI)

- `history.Build`: golden tests per end method (topBid, wheel, none), locked lots (`effective` ≠
  `total`), split bids (`text_key`, bid counts), negative manual corrections, staff bids,
  ties in place. Property test with the existing random command generator (incl. paid bids,
  splits, merges, undo, rollback): for every generated ended auction, `Σ rows.amount per lot =
  lot.Total`, `Σ lot totals = Summary.Total`, row count = bid records, every participant row's
  `bids` = distinct text keys.
- `LotKey` table (≥ 30 cases); profanity corpus and benchmark (§6.2).
- **Reconciliation (Done when 2)** `dashboard/reconcile_test.go` (Postgres): generate 40 auctions
  for one streamer over 120 days through the engine (random commands as above, several types,
  Twitch and manual sources, staff bids, an erased participant, a hidden auction), end them,
  project them; for 10 random filters (range, type, tz incl. `Europe/Moscow` and
  `America/Los_Angeles`, bucket) compare **every** figure of §5.2 from the SQL endpoints with
  `dashboard.Reference` computed from the final snapshots: exact equality, including the
  per-viewer streaks and the popular-lot groups. Plus: points total = `Σ auctions.total` over the
  filter; channel points + donations + manual = points.

### 12.2 Platform (B, D; CI on Postgres)

- **V1:** reflection test over every type in `dto/public.go`: only allow-listed field names; a JSON
  walk over responses from a fixture with every switch on finds no `amount`, `message`,
  `participantId`, `bidId`, `externalId`, `currency`, `userId`.
- Visibility matrix: for each switch combination (private, nicknames, live totals, history totals,
  board hide amounts, show chances, profanity, hidden auction, redacted nickname/lot, erased
  participant, staff bid) the expected presence/absence per endpoint.
- Canonical query: unknown param, repeated param, wrong order, bad dates, range > 366 days → 400
  with history cache headers and no DB query (counting pool acquires).
- Caching headers per class; never `Set-Cookie` on `/api/public/*` even with a session cookie
  sent; `ETag`/304 on live.
- V3: each writer (projection, settings, visibility, redaction, erasure, report action, block)
  leaves its tag in `cdn_purges`; the purge job against a fake Cloudflare (`httptest`) sends ≤ 100
  tags per call, keeps rows on failure.
- Projection: idempotent re-run; backfill of pre-M5 auctions; sweep after a version bump;
  reconcile job finds an injected mismatch and repairs it.
- Live: 2,000-lot auction, 200 concurrent `PublicLive` calls → ≤ 2 builds per second, p99 < 5 ms
  for hits; hidden/no auction → `none`.
- Dashboard access: streamer ok; moderator with `viewAmounts` ok on figures, 403 on profiles;
  without `viewAmounts` 403; other streamer's moderator 403; `PLAN_DEFAULT=free` → 403
  `plan_required`; a `grant pro` override → 200; expired override → 403.
- Admin: wrong host → 404; app cookie on admin host → 401; admin cookie on app host ignored;
  non-admin login → refused; session older than 8 h → 401; destructive action with a session
  older than 10 min → 401 `reauth_required`; every write and personal-data read leaves exactly one
  `admin_audit` row in the same transaction (a failure rolls both back); `UPDATE`/`DELETE` of
  `admin_audit` raise; `Cf-Access-Jwt-Assertion` checked when configured (valid, expired, wrong
  `aud`).
- Blocking e2e: blocked streamer's sessions and sockets end, moderators get 403 `blocked`, public
  404 `streamer_unavailable`, ingest no longer receives (listening off), unblock restores access.
- **Erasure e2e (ADR-0013):** a participant with Twitch and typed-name identities in two
  streamers' live and ended auctions, messages and inbox raw; execute → nickname "Anonymous"
  everywhere (live board, dashboard, public pages, log), texts gone, raw nulled, `erasure_log`
  rows, amounts and `/verify` unchanged, purge tags queued; then scan every `text`, `text[]`,
  `jsonb` column of every table (from `information_schema`) for the old nickname → none
  (excluding `privacy_requests.nicknames` until its 30-day redaction, which the test then runs).
- Retention: rows just before/after each boundary; audit trigger allows only > 2 years.
- Reports/privacy: Turnstile test keys (pass and fail), per-IP limits, status token oracle (same
  404), no IP stored (log capture).

### 12.3 QA in a real browser (fake Twitch login; two accounts; `PLAN_DEFAULT=free` for M5-05)

| Story | Steps | Pass when |
| --- | --- | --- |
| M5-01 | End three auctions (top bid, wheel, no winner) with Twitch and manual bids; open `/@handle` logged out (private window); open a detail; filter by type and dates | each ended auction appears within 20 s, newest first, with date, duration, type, lot and participant counts, winner and method; the detail lists every lot by place with links; no amount appears anywhere (also not in DevTools responses) |
| M5-02 | Run an auction; open `/@handle/live` in two private windows; add bids, run the timer, toggle Live totals and the board's Hide amounts | lots and timer follow within ~2 s; totals and chances disappear within ~1 s of either switch; no nicknames unless enabled; no per-person amounts; a hidden live auction shows "no auction running" |
| M5-03 | Enable Show nicknames; check Participants and Popular lots (two auctions with the same Steam link under two spellings) | rankings by bids and auctions; the two spellings count as one lot; staff (*Add cost* by the streamer) not listed |
| M5-04 | Switch Private, hide one auction, hide one nickname | public pages say private / omit the auction / omit the nickname within 30 s (purge 15 s + browser cache); the streamer's own views unchanged |
| M5-05 | With `PLAN_DEFAULT=free`: open `/dashboard`; grant Pro in the admin area; reload; compare totals with the sum of `/history` totals for the same range; moderator with and without *View amounts* | 403 shows the upgrade message; after the grant the figures load; totals equal the history sum; moderator with *View amounts* sees figures but no profiles, without it is refused |
| M5-06 | Click a viewer; scroll their bids | bids across auctions with lots, amounts, dates, messages; messages older than 12 months (seeded) say deleted |
| M5-07 | Lot named with a Russian and an English swear word (incl. a homoglyph spelling) and a nickname likewise; view public pages; switch the filter off; submit a report on a lot | masked as "с****"/"f***" publicly, raw for the streamer; off shows raw within 30 s; the report appears in the admin queue grouped with a second report on the same lot |
| M5-08 | `api admin grant @admin`; open `http://admin.localhost:5173`; log in; look up the streamer; grant/extend/revoke a trial; block and unblock (re-login asked); resolve the report with "hide lot name"; open the audit log | every action works and appears in the audit log with reason; blocked streamer's board and moderator view end, public page says unavailable; the public lot name is hidden |
| M5-09 | As a viewer, log in with the fake Twitch and file an erasure request with `verifyTwitch`; as admin execute it | status page shows done; the nickname is "Anonymous" on the live board, history, dashboard and log of both streamers; messages gone; totals unchanged; `/verify` ok |
| M5-10 | Seed `bid_texts` with `expires_at` in the past; run the job (a restart runs it only if the last run is over 20 h old) | those messages gone, newer ones kept; metric updated |
| M5-11 | §10.1 by hand | `cf-cache-check.sh` passes; the Q9 test passes or the fallback is decided; Russian timings recorded |
| M5-12 | §10.2; real phones | Playwright suite green; no horizontal scroll on the phones |

**M5 "Done when" (same build):**

1. **Repeat visits from Cloudflare:** `cf-cache-check.sh` against the Cloudflare-fronted staging:
   second requests of HTML, assets and history JSON are `HIT` and the origin's public request
   counter does not move; `/live` at ≤ ~2 origin req/s under 10 req/s polling (Q9).
2. **Dashboard reconciles:** the reconciliation test of §12.1 (exact equality with the reference
   over the final snapshots), the nightly `history.reconcile` with zero mismatches on staging, and
   the M5-05 QA step.

---

## 13. Product decisions

> **Decided by the product owner (2026-12-31):** every point below as recommended. Recorded in
> `SPEC.md` *Product decisions* → Public pages, dashboard and admin.

| # | Question | Alternatives considered | Decision and reason |
| --- | --- | --- | --- |
| PD5-1 | Which public features show nicknames? | rankings always public (SPEC row "Per person: number of bids, auctions joined — yes") | **All of them behind *Show nicknames* (off by default):** contributors per lot, most active participants, nickname filter. A ranking without names is meaningless, and "nickname lists off by default" (ADR-0013 §6) wins |
| PD5-2 | Lot totals on public pages (Q18) | one switch for live and history; history totals on by default | **Two switches:** live totals on by default (SPEC live board), history totals and chances off by default (SPEC "Who sees what"); the board's *Hide amounts* always hides live totals and chances |
| PD5-3 | How fresh must public history be? | edge 60 s TTL with stale-while-revalidate (ADR-0005) | **Purge on change, 1 h edge TTL, 30 s browser.** An ended auction appears within ~20 s; privacy actions apply within ~30 s; repeat visits never reach the origin |
| PD5-4 | Do public pages know who is logged in? | show "Edit" for the owner | **No.** Public pages never call `/api/v1`; the streamer gets "View public page" links from settings and history |
| PD5-5 | Dashboard (Pro) before billing | open to all without a check; Pro-only now (nobody can buy) | **Build the check now, `PLAN_DEFAULT=pro` until M9**, admin overrides for tests; QA with `free` (as PD-11) |
| PD5-6 | Moderators and the dashboard | streamer only | **Moderators with *View amounts* read the figures** (SPEC), not viewer profiles (M5-06 is streamer-only), from `/mod/:handle/dashboard` |
| PD5-7 | Hidden auctions in figures | excluded everywhere | **Excluded from every public figure, included in the private dashboard;** a live auction can be hidden too (blanks the live board) |
| PD5-8 | What a private page shows | 404 like an unknown handle | **"This page is private"** (profile answers `private: true`); every other public endpoint 404 `private`, live board included |
| PD5-9 | Nickname search on public pages | substring search with `pg_trgm` | **Exact, case-insensitive match**, only with *Show nicknames*. Lets a viewer find themself; resists scraping and costs one index lookup |
| PD5-10 | Bids typed by the streamer/moderators for themselves (*Add cost*) | count as a viewer | **Staff:** counted in totals (as "manual"), never listed as a participant or bidder |
| PD5-11 | What is "one bid"? | every record | **One original bid:** a split bid counts once; amounts sum every record, negative manual corrections included. `auctions.bid_count` and the history pages count the same way (2026-12-31); only the live board counts records, for the bid limit |
| PD5-12 | Streak | longest only; current only | **Both:** longest and current run of consecutive auctions joined, within the filter |
| PD5-13 | Profanity masking and scope | replace with a fixed "***"; filter everywhere | **First letter + asterisks of the same length**, on public auction names, type labels, lot names and nicknames only; on by default; one switch for history and live. The PO reviews the word lists and corpus |
| PD5-14 | Report form protection | per-IP limits only, Turnstile in M8 | **Turnstile now** (managed widget, loaded only with the form) + 5/h per IP; CSP gains `challenges.cloudflare.com` for scripts and frames |
| PD5-15 | Proving who asks for erasure (Q15, partly) | require Twitch login always | **Twitch login optional:** a verified Twitch identity is erased everywhere at once; free-text requests are judged by the admin per named streamer; the lawyer revisits in M8 |
| PD5-16 | Erasure of participant keys | delete the whole identity key too | **Rewrite `name:` keys to `erased:<id>`, keep Twitch ids,** so later bids from that Twitch account stay "Anonymous" (a suppression list in effect); lawyer confirms in M8 |
| PD5-17 | Erasure scope | always everywhere | **Verified Twitch → every streamer; free text → the streamers named in the request** |
| PD5-18 | How long the request itself is kept | 12 months | **Personal fields nulled 30 days after closing;** the row and `erasure_log` stay |
| PD5-19 | Admin access path (Q19) | `/admin` on the app host; WireGuard only | **Own hostname + Cloudflare Access + admin role + own 8-hour admin session**, re-login within 10 min for erasure, export, block, unblock |
| PD5-20 | What blocking does | end the live auction; delete data | **Freeze, don't destroy:** sessions and sockets end, the live auction stops (stays live), listening off, public pages "unavailable"; unblock restores, listening is turned on by the streamer |
| PD5-21 | Trials before M9 (Q13) | grant a 14-day trial at signup now | **Admin-managed only** (`plan_overrides` kind `trial`); automatic trials come with M9 |
| PD5-22 | Public live board content | all lots; queue; wheel spin | **Top 100 lots by amount + "N more"**, timer, totals/chances per switches; no queue, no spin |
| PD5-23 | If Cloudflare is throttled in Russia (M5-11) | alternate CDN for Russia; second edge (rejected in ADR-0009) | **Accept with budgets** (150 KB public bundle, ≤ 16 KB JSON for typical pages) if time-to-interactive ≤ 10 s on two Russian networks; otherwise the PO decides with the measurements |
| PD5-24 | "Same lot" across auctions | name only; AI-only (M6) | **First link normalised (known store id, else `url:<host><path>`), else the normalised name** (§2.3); public shows auctions, bidders, wins; money only on the dashboard |
| PD5-25 | Auction duration | timer run time | **Wall clock from creation to end** |
| PD5-26 | Browser tests for 360 px | manual only | **Playwright (Chromium) layout suite in CI** with mocked API, plus one real Android and iPhone pass |
| PD5-27 | Dashboard range | unbounded | **≤ 366 days per query, default the last 90 days,** in the browser's time zone |
| PD5-28 | Viewer profile plan | Free | **Pro**, as part of the dashboard |
| PD5-29 | "Personal data" reports | a report category | **Routed to the privacy request form,** not stored as a report |

Not re-asked: amounts never public; nickname lists off by default; erasure = "Anonymous" +
messages deleted + amounts kept; messages kept 12 months; admin role only from the CLI; public
pages need no login.

---

## 14. Docs updated with this design (2026-12-09)

- **ADR-0005** ("Revised 2026-12-09 (M5)"): history edge TTL 1 h with tag purge instead of 60 s +
  stale-while-revalidate; cache key allow-list `type, from, to, nickname, cursor`; the live
  snapshot is rebuilt lazily on request (≤ 2/s), not by a ticker; top 100 lots.
- **ADR-0009** ("Revised 2026-12-09 (M5)"): purge by `Cache-Tag` (`s:{handle}`, `html`), one
  coalesced call per 15 s within the Free limits; HTML of public routes edge-cached with tag
  `html` and purged on deploy.
- **ADR-0011** ("Revised 2026-12-09 (M5)"): admin sessions (`kind = 'admin'`, own cookie, 8 h
  absolute, 10-minute re-login), `api admin revoke`, blocked users.
- **ADR-0012** ("Revised 2026-12-09 (M5)"): entitlements before M9 = `PLAN_DEFAULT` + `plan_overrides`
  (`grant`, `trial`); dashboard gate 403 `plan_required`.
- **ADR-0013** ("Revised 2026-12-09 (M5)"): read models hold ids only (no redaction pass for them);
  `name:` keys rewritten on erasure; privacy request retention; reports and privacy requests are
  POSTs under `/api/v1`.
- **On acceptance of §13:** `SPEC.md` *Product decisions* gets a "Public pages and admin (M5)"
  block; `security.md` (reports path and Turnstile CSP, admin sessions and Access JWT, blocking,
  purge queue, dashboard rate limit); `README.md` Q9/Q11 (results), Q13/Q15/Q18/Q19 (answered or
  narrowed); `capacity.md` (read-model sizes: ~150 bytes per bid row, 500,000 rows per big
  streamer-year); `ROADMAP.md` M5 status.
