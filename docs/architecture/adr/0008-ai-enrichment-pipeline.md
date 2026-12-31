# ADR-0008: AI enrichment as queued jobs with layered caches, a monthly AI-checked-bid quota and a hard manual fallback; Claude via the official Go SDK

Status: accepted · Date: 2026-11-17 · **Revised 2026-11-17 and 2026-12-31**
(see the notes at the end; where they differ from the text above them, the notes win). Start model:
Claude Haiku; final model chosen by the eval in §6.

## Context

SPEC "AI link enrichment and rule scoring": for each bid, identify the requested title and type
from a messy message (typos, slang, mixed languages), attach a store/database link, pull facts,
score 1–10 against the streamer's plain-language rules (hard rules cap at 1; soft rules weighted),
explain per rule, and route: 7–10 auto-add, 4–6 review, 1–3 reject (thresholds configurable).
Constraints: runs on the backend only, cached per title, failures never lose a bid. AI calls take
seconds and cost money; bid messages are attacker-controlled text and may contain personal data.

Settled product rules: AI-checked bids are a **Pro** feature (also during the 14-day trial). Pro
includes a **monthly count** of AI-checked bids (number set after the eval) rather than a money
budget; when the count is used up, bids go to the manual queue. **Only the bid message text is
sent to the AI provider** — never the nickname, platform user id, amount or any other viewer
identity.

## Decision

**Pipeline (River queue `enrich`, concurrency per worker 16, global concurrency limiter):**

```mermaid
flowchart LR
  I[inbox row] --> G{plan = Pro/trial<br/>and AI on?}
  G -- no --> MAN0[manual queue<br/>reason: not on plan]
  G -- yes --> N[normalise message<br/>lowercase, strip emotes/@mentions,<br/>collapse spaces]
  N --> C1{identify cache<br/>hash(norm msg)}
  C1 -- hit --> CAT
  C1 -- miss --> Q{quota left?}
  Q -- no --> MAN[manual queue<br/>reason: quota used up]
  Q -- yes --> L1[LLM: identify<br/>input = message text only]
  L1 --> CAT{catalogue cache<br/>provider:item id}
  CAT -- miss --> SL[store / catalogue lookup<br/>Steam, TMDB, MAL...]
  SL --> CAT
  CAT --> C2{score cache<br/>rules_hash + item id}
  C2 -- miss --> L2[LLM: score vs rules<br/>input = rules + catalogue facts]
  C2 -- hit --> R
  L2 --> R[route: add / review / reject]
  R --> A[deliver to auction actor]
```

1. **Two calls, separately cached.** *Identify* depends only on the message → cache globally by
   normalised-message hash (30 days; the cache stores the hash and the resolved item, not the
   message text) and by resolved catalogue id. *Score* depends on (`rules_version_hash`, catalogue
   item) → cache per streamer rules version (until rules change). Most repeat requests
   ("silksong", "Silksong pls") never reach the model.
2. **Deterministic first.** Before the LLM: exact/fuzzy match (`pg_trgm`) against lots already in
   the auction and against the catalogue cache; a link pasted in the message is resolved directly.
   Hard rules expressible as facts (`store ∈ {steam, epic}`, `genre ∌ horror`) are compiled once
   per rules version into predicates (by one LLM call when rules are saved, reviewed by the
   streamer) and evaluated in Go; the LLM scores only the soft/fuzzy remainder.
3. **Deadline and fallback.** Each bid has an enrichment deadline (default 15 s from receipt).
   Timeouts: catalogue call 3 s, LLM call 10 s, max 2 retries with jittered backoff for 429/5xx.
   At the deadline the bid is delivered to the actor as `manual` ("AI pending"); a late result is
   attached as a suggestion but never auto-places a bid the streamer may already have handled.
   A circuit breaker (≥ 50 % errors over 1 min) skips AI globally for 2 min. River retries
   exhausted ⇒ job `discarded` (our dead-letter view) **and** bid delivered as manual.
4. **Quota (replaces the per-streamer money budget).**
   `ai_usage(streamer_id, period_start, checked_bids, input_tokens, output_tokens, cost_micros)`.
   A bid **counts once** when it first needs a model call (identify-cache miss). Cache hits,
   deterministic matches and late retries of the same bid do not count; a moderator "re-run AI"
   counts and stays rate-limited (10/min per auction). Reservation is one atomic statement
   (`UPDATE ai_usage SET checked_bids = checked_bids + 1 WHERE streamer_id=$1 AND period_start=$2
   AND checked_bids < $quota RETURNING checked_bids`); zero rows ⇒ manual queue with reason
   `quota`. The period follows the Paddle billing period (ADR-0012) so the counter resets on renewal;
   the trial gets its own (smaller, open question Q12) allowance. Tokens and cost are still
   recorded per bid for our own margin tracking. **Safety caps stay**: a global daily spend cap
   (`AI_GLOBAL_DAILY_CAP_USD`), a provider-console workspace spend limit and a kill switch.
   The quota is enforced in the worker *and* re-checked by the actor's plan gate (ADR-0012), so a
   stale worker cannot spend on a downgraded account.
5. **Provider: Anthropic Claude via `github.com/anthropics/anthropic-sdk-go`**, behind an
   `enrich.Model` interface (`Identify(ctx, msgText) (Identification, Usage, error)`,
   `Score(ctx, rules, facts) (Score, Usage, error)`) — the signatures take **no** nickname, user or
   bid id, so the data-minimisation rule is enforced by the type system, and a unit test asserts
   the serialised request body contains only the expected fields. Use **structured outputs**
   (JSON schema) so responses are always schema-valid; **prompt caching** on the stable prefix
   (system prompt + schema + the streamer's rules) — keep the volatile message after the last cache
   breakpoint; low `effort` for these classification-style calls. The **Message Batches API**
   (asynchronous, 50 % cost) is used only for non-interactive work: re-scoring the queue after a
   rules change, catalogue backfills. **Start with Haiku** in production behind the interface; the
   eval decides whether to stay.
6. **Model choice by eval.** Build an eval of ~300 real bid **messages** (message text only, no
   nicknames or amounts, collected under the same processor terms) labelled with the right
   title/type and a streamer's judgement, then compare candidates on accuracy, latency and cost per
   bid. The eval also sets the **Pro monthly quota** (target: quota × worst-case uncached cost per
   bid × (1 − expected cache hit rate) ≤ a fixed share of the €4 price after Paddle's fee).
   Reference prices (first-party API, USD per million tokens, from Anthropic's model table cached
   2026-11-03 — verify on the [pricing page](https://www.anthropic.com/pricing) before deciding):

   | Model | Input | Output | Est. cost per uncached bid (≈1.5 k in / 0.4 k out, both calls) |
   | --- | --- | --- | --- |
   | `claude-opus-5-5` | $4.00 | $20.00 | ≈ $0.014 |
   | `claude-sonnet-5-5` | $2.00 | $10.00 | ≈ $0.007 |
   | `claude-haiku-5-5` | $0.10 | $0.50 | ≈ $0.0004 |

   Token counts are estimates and exclude thinking tokens; measure with real traffic. Example: at
   Haiku prices a quota of 2,000 uncached bids costs ≈ $0.80/month worst case; at Sonnet prices the
   same quota costs ≈ $14 — more than three months of Pro. Unless the eval shows Haiku is clearly
   inadequate, the quota and price only work with a Haiku-class model.
7. **Prompt-injection containment.** The bid message is untrusted input inside a delimited field;
   the model has **no tools** and no side effects; outputs are schema-validated; the model can only
   *suggest* title/type/link/score. It never changes amounts, never refunds, never edits other lots.
   Links are accepted only from the catalogue lookup (allow-listed domains), never from model text.
   Explanations shown in the UI are rendered as plain text.
8. **Provider data handling.** Anthropic is a processor under a DPA (ADR-0013). Its API retention
   terms differ between sources (the platform docs describe no default retention of content except
   for some models, the privacy centre says deletion within 30 days —
   [API and data retention](https://platform.claude.com/docs/en/build-with-claude/api-and-data-retention),
   [privacy centre](https://privacy.claude.com/en/articles/7996866-how-long-do-you-store-personal-data));
   **record the exact terms in the processor register when signing the DPA**. Processing is in the
   US, so the transfer basis (DPF or SCCs in the DPA) is part of the lawyer review in M8.

## Alternatives considered

- **Synchronous AI in the request path**: slow ingest, fragile under provider outages.
- **One combined identify+score call**: fewer calls but kills cache reuse across streamers
  (scores are streamer-specific, identification is not).
- **Money budget per streamer** (the previous decision): exact cost control, but streamers cannot
  reason about "$5 of tokens"; a bid count is what the plan page can promise. Cost control moves to
  the quota size, the model choice and the global caps.
- **Sending nickname/context for better identification**: rejected by the data-minimisation rule;
  the message alone carries the title.
- **Self-hosted open model**: no per-token cost but GPU hosting, ops burden and weaker multilingual
  slang understanding; revisit if volume is very high.
- **Other hosted providers**: the interface keeps this open; Claude chosen for structured outputs,
  prompt caching and batch support in one first-party Go SDK.

## Consequences

- AI never blocks or loses a bid; worst case is the original manual workflow.
- Costs are bounded per streamer by the quota and globally by the daily cap. Per-streamer usage is
  stored in Postgres (`ai_usage`) and shown on the dashboard — **not** as a Prometheus label
  (per-streamer labels would blow the Grafana Cloud free-tier series limit; `capacity.md`).
- Requires an eval set and a small labelling effort before the feature ships; the quota number in
  the plan page waits for it.
- Catalogue sources (IMDb, Kinopoisk, HowLongToBeat have no official free APIs) need a terms review
  (open question Q8); the catalogue adapters are separate from the LLM and individually rate-limited
  and cached (7 days for facts, 1 day for prices).

## Revised 2026-11-17

Was: model and per-streamer **money** budget pending an eval (old open question Q3), default cap
$5/streamer/month. Changed because the owner settled: Claude via the official Go SDK starting with
Haiku, final model by eval; Pro includes a monthly **count** of AI-checked bids, exhausted ⇒
manual queue; and a new rule that only the message text is sent to the provider. Q3 is resolved;
the quota number (Q12) remains open until the eval.

## Revised 2026-12-31 (M6)

[`m6-design.md`](../m6-design.md) is binding. It changes this decision as follows:

- **AI runs after delivery.** The bid enters the auction's queue at once and the result is applied by a
  second command, instead of holding the bid for up to 15 s. An outage can then neither delay nor lose
  a bid. The deadline for a check is 20 s.
- **Two providers.** Claude (`claude-haiku-5-5`) and OpenAI (`gpt-6-luna`) behind the same interface:
  one main, the other takes over when it fails. The eval compares them.
- **No compiled rules.** The model judges each rule against the facts it was given; Go checks the basis
  and computes the score. A hard rule counts only when it rests on a catalogue fact.
- **Own catalogue copy** from Wikidata (CC0), plus Steam's app list. TMDB, IMDb, MyAnimeList and IGDB are
  not called: their free terms exclude commercial use. Lookup is by exact normalised name, without
  `pg_trgm`.
- **The allowance** counts a bid when it first needs any model call, per calendar month until M9.
