# ADR-0013: Personal data and GDPR — minimisation, fixed retention, erasure as pseudonymisation, a processor register

Status: accepted (legal bases and controller/processor roles to be confirmed by the lawyer review in
M8) · Date: 2026-11-17

## Context

The operator is a Swedish sole trader, so the GDPR applies to all processing and the Swedish
Authority for Privacy Protection (IMY) is the supervisory authority. Data subjects: streamers and
moderators (accounts), viewers who bid or donate (nicknames, messages, amounts), people who file
reports, and admins. Public history and the live board publish some of this data by design.

Settled rules: no emails stored; integration tokens encrypted at rest; IP addresses only in memory
for rate limiting or in logs kept 14 days and anonymised; bid messages kept 12 months then deleted;
an erasure request replaces the nickname with "Anonymous" everywhere and deletes that person's bid
messages while amounts stay so totals still add up; erasures are logged; only the message text is
sent to the AI provider; DPAs with UpCloud, Cloudflare, Anthropic, Paddle and Grafana Labs; donor
nickname lists are off on public pages unless the streamer opts in; profanity filter on lot names
and nicknames (streamer can switch it off); a Report link on public pages feeding an internal admin
area; lawyer review in M8. This resolves old open question Q5.

## Decision

### 1. Data inventory (what we keep, where, how long)

| Data | Where | Retention | Notes |
| --- | --- | --- | --- |
| Account: provider user id, display name, handle, role | `users`, `user_logins`, `streamers` | life of account; deleted 30 days after account deletion; a viewer's display name also goes with their erasure | no email, no avatar copy (hot-linked from the provider) |
| Sessions | `sessions` (token hash, UA summary) | 30-day sliding, deleted on expiry | no IP |
| Viewer nickname | `participants` (one row per streamer × source × source user key) | while referenced; "Anonymous" after erasure | only place nicknames live (ADR-0004) |
| Bid message text | `bid_texts` | **12 months** from receipt, or until erasure | also deleted with the auction if the streamer deletes it |
| Amount, source, time, lot | events / read models | life of the auction record | kept after erasure (linked to the pseudonymous participant) |
| Raw provider payload | `inbox.raw` | 14 days, then nulled; never stored for an erased viewer | debugging only |
| Integration OAuth tokens | `integration_connections` | until disconnect/revoke | AES-256-GCM, key outside the DB (`security.md`) |
| IP addresses | in-memory rate limiter; access logs | memory: minutes; logs: **14 days**, stored **truncated** (IPv4 /24, IPv6 /48) at write time | full IP never written to disk by us; Cloudflare's own logs are covered by its DPA |
| Error reports | self-hosted GlitchTip | 30 days | scrubbed: no request bodies, cookies, headers, IPs or query strings; user = internal id only |
| Metrics | Grafana Cloud (EU) | provider default (14 days on free tier) | no personal data and no per-user/per-streamer labels by design |
| Reports from the public Report link | `reports` | 12 months after closing | reporter IP not stored (rate-limited in memory only) |
| Erasure log | `erasure_log` | life of service | participant ids, scope, who executed, when — **not** the erased nickname |
| Admin audit log | `admin_audit` | 2 years (confirm in M8) | every admin action |
| Billing | `subscriptions`, `billing_events` | 2 years (confirm with accountant) | Paddle ids and states only; Paddle holds buyer data |
| AI identify cache | `ai_cache_identify` | 30 days | key = hash of normalised message, value = resolved item; no text |
| Backups | provider PITR (15 days), off-provider dump (30 days) | as stated | see §5 |

### 2. Erasure as pseudonymisation

Intake: a "privacy request" form linked from every public page and the privacy policy (no email
needed: the requester gives the handle(s) and nickname(s); a Twitch-sourced identity can be proven
by logging in with that Twitch account). Requests land in the admin area. For
free-text donor names an admin judges the request, for the named streamers only (decided
2026-12-31, PD5-15 and PD5-17; the lawyer confirms in M8).

Execution is one River job `privacy.erase(request_id)`, idempotent, run from the admin area:

1. Resolve the scope to `participant_id`s: by `(source, source_user_key)` across **all**
   streamers ("everywhere"), or narrower if the request is narrower.
2. In one transaction per batch: `UPDATE participants SET nickname = 'Anonymous', erased_at = now()`;
   `DELETE FROM bid_texts WHERE bid_id IN (bids of those participants)`; insert `erasure_log`.
3. **Redaction pass** over denormalised copies: `inbox.raw`, pending River job args, read-model
   tables that cache names (`history_*` leaderboards), snapshots of live auctions. This is the only
   sanctioned write to otherwise-immutable data (ADR-0004).
4. Notify live actors (`ParticipantErased`) so in-memory names are replaced; purge Cloudflare cache
   by prefix for every affected handle (ADR-0009 §7).
5. Mark the request done; the requester sees the status on the request page.

Amounts, lot totals, winners and the event log stay intact, so every auction still adds up.
Whether future bids from the same source identity are auto-pseudonymised (a suppression list keyed
by a hash of the source user key) is proposed and left to the M8 review.

A streamer's per-nickname "remove from my public history" (SPEC) is a lighter, streamer-scoped
action: it hides the nickname on that streamer's public pages only and is not a GDPR erasure.

### 3. Retention jobs

A daily River job deletes `bid_texts` past `expires_at`, nulls `inbox.raw` older than 14 days,
deletes expired sessions and closed reports past retention, and reports counts as metrics. Log files
rotate at 14 days (Docker `local` log driver / journald `MaxRetentionSec=14d`); logs are not shipped
to a third party in Stage 1.

### 4. Processors and transfers

| Processor | Purpose | Data | Location | Notes |
| --- | --- | --- | --- | --- |
| UpCloud | servers, managed PostgreSQL | everything | Helsinki (FI) | DPA |
| Cloudflare | edge, WAF, cache | all traffic incl. IPs in transit | global | DPA in self-serve terms; transfer basis to confirm |
| Anthropic | AI checks | **bid message text only** (ADR-0008) | US | DPA; retention terms to record; transfer basis (DPF/SCCs) |
| OpenAI | AI checks (added 2026-12-31, m6-design) | **bid message text only** (ADR-0008) | US | DPA; abuse logs up to 30 days by default; transfer basis (DPF/SCCs). Both AI providers must be in the privacy text before real viewers' messages are sent |
| Paddle | subscriptions | buyer data collected by Paddle | UK/US | merchant of record — likely an independent controller for buyer data rather than our processor; lawyer to confirm |
| Grafana Labs | metrics/alerts | no personal data by design | EU region | DPA anyway |
| Off-UpCloud backup storage | encrypted DB dumps | everything (encrypted) | Microsoft Azure storage, EU region (decided 2026-12-31) | DPA |

Not processors of ours: Twitch and the tip services (they are the data sources). GlitchTip is
self-hosted on our UpCloud server, so it adds no processor.

### 5. Backups and erasure

Erased nicknames and deleted messages remain in backups until they age out (≤ 15 days provider
PITR, ≤ 30 days logical dumps). The privacy policy states this. The restore runbook re-applies
`erasure_log` and the retention job **before** the restored database takes traffic.

### 6. Public exposure controls

- Donor nickname lists on public pages (history and live board) are **off by default**; the
  streamer opts in. Per-person amounts are never public. Lot totals on the live board are shown
  unless the streamer hides them.
- Profanity filter on lot names and nicknames, applied at render time in public DTOs (the raw value
  is kept, so switching the filter off is instant); word lists for English and Russian; the
  streamer can switch it off for their pages.
- Report link on every public page → `reports` → admin queue (`security.md` §Admin area).

### 7. Other rights and duties

- Access/portability: the admin area exports a participant's records (nicknames, messages,
  amounts, auctions) as JSON.
- Streamer account deletion: sessions, logins, tokens and handle removed immediately (handle kept
  reserved for 90 days against impersonation); auctions and their viewer data deleted after 30 days.
- Breach notification to IMY within 72 hours; with no emails, affected users are informed in-app
  and on the public status page.

## Alternatives considered

- **Hard-deleting the person's bids**: simplest erasure, but totals and winners of past auctions
  change, contradicting the settled rule.
- **Rewriting nicknames inside event payloads**: keeps one table fewer, but breaks event
  immutability and every snapshot; rejected (ADR-0004).
- **Crypto-shredding** (encrypt each participant's nickname with a per-participant key, delete the
  key on erasure): also erases from backups, but the keys live in the same database/backups unless
  kept elsewhere; more machinery than the risk justifies now.
- **Storing full IPs for abuse investigation**: useful, but conflicts with the settled rule;
  truncated IPs plus Cloudflare's tools are enough.

## Consequences

- Every DTO joins `participants`; every code path that copies a nickname or message somewhere new
  must register that copy with the redaction pass (code-review checklist item, plus a test that
  erases a participant and greps all tables for the old nickname).
- Retention is automatic and observable; deleting messages after 12 months removes context from old
  auctions, which the history UI must handle ("message expired").
- The legal bases, the controller/processor split between auc and each streamer for viewer data,
  Paddle's role and the transfer bases are assumptions until the M8 lawyer review.

## Revised 2026-12-09 (M5)

Made concrete for M5 ([`m5-design.md`](../m5-design.md) §2, §6, §8; product decisions PD5-13…18
pending the product owner):

- **Read models hold ids only** (`history_lots`, `history_bids`, `history_participants`); nicknames
  are joined from `participants` at read time, so the redaction pass of §2 step 3 has nothing to do
  for them. The pass covers `inbox.raw` and the live actors' in-memory names
  (`engine.ParticipantsErased`); River job args carry ids only.
- **Participant keys:** erasure rewrites typed-name keys (`name:<lower nickname>`, which contain
  the name) to `erased:<participant id>`; Twitch keys (provider user ids) are kept, so later bids
  from that account stay "Anonymous" — the suppression question of §2 is answered this way until
  the M8 review.
- **Requests** are `POST /api/v1/privacy-requests` (not `/api/public`, whose edge rule allows only
  GET); a status token is shown once (stored hashed); Twitch identity can be proven by logging in.
  Personal fields of a request are nulled 30 days after it closes; `erasure_log` keeps ids.
- **Reports** are `POST /api/v1/reports` behind Turnstile; "personal data" goes to the privacy
  form instead of `reports`.
- **Retention job** `privacy.retention` (daily): `bid_texts` past `expires_at`, closed reports after
  12 months, request fields after 30 days, `admin_audit` after 2 years (a trigger keeps the table
  append-only otherwise).
- **Profanity filter:** lists seeded from LDNOOBW (CC BY 4.0) plus Russian root patterns and an
  allow-list, applied in public DTO builders only; masking keeps the first letter.
