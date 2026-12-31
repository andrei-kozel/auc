# M6 "AI enrichment" — design

Status: **accepted** (the product owner approved it with every point of §12 on 2026-12-31) ·
Date: 2026-12-31 · Stories: `ROADMAP.md` §M6 (M6-01…M6-08)
Builds on: [`m3-design.md`](m3-design.md) (inbox, intake), [`m4-design.md`](m4-design.md)
(permissions), [`m5-design.md`](m5-design.md) (plans, erasure), ADR-0004/0008/0012/0013,
`SPEC.md` "AI link enrichment and rule scoring".
Changes ADR-0008 (§9 lists how).

**Contents:** 1 Intent, scope, rules · 2 Approaches · 3 Flow · 4 Catalogue · 5 AI providers ·
6 Rules and score · 7 Domain, storage, API · 8 Frontend · 9 Privacy, limits, documents that change ·
10 Steps · 11 Tests and QA · 12 Product decisions

---

## 1. Intent, scope, rules

A streamer who takes bids by channel points reads every message by hand, works out which game or
film it means, checks it against their own rules and places the bid. M6 does the reading and
checking, and leaves the decision visible and reversible.

| In M6 | Deferred |
| --- | --- |
| Auction types Games, Movies, Series, Anime | Videos, Other and custom types: bids work as today, without AI (PD6-5) |
| Links to Steam, Epic, GOG, IMDb, Kinopoisk, MyAnimeList | Shikimori links (terms not confirmed), images, prices |
| Claude and OpenAI: one main, one backup | A streamer choosing a provider or using their own key |
| Rules per type, score 1–10 with reasons, thresholds | Rules shared between streamers |
| Channel-point bids | Money donations (M7 brings the first source; it reuses this step) |
| Monthly count of AI-checked bids per plan | Buying more checks (M9) |

Rules R1–R5, W1–W3, I1–I6, P1–P6 and V1–V8 carry over. New:

- **A1** A paid bid is in the auction's queue **before** any AI work starts. AI can only add to it.
- **A2** Only the bid's message text goes to an AI provider. The interface has no parameter for a
  nickname, user, streamer, auction, bid or amount.
- **A3** Text written by the model from a message never enters the event log, a snapshot or a cache.
  Events hold catalogue ids, catalogue titles and rule results only, so erasure (V7) keeps working.
- **A4** Links are built from catalogue ids by our code. A URL from a model is never used.
- **A5** Go computes the score and the route. The model only says whether each rule is met.
- **A6** AI never refunds unless the streamer turned that on, and never changes an amount.
- **A7** AI results are never in a public response (V1 allow-list unchanged).

## 2. Approaches

**Where the AI step runs**

| | How | Trade-off |
| --- | --- | --- |
| Before delivery (ADR-0008 as written) | The bid waits outside the auction up to 15 s | One event per bid, but every AI delay delays the bid, and a crash needs a recovery path |
| **After delivery (chosen)** | The bid enters the queue at once with "Checking…"; the result is applied as a second command | Two events per bid. An outage changes nothing for the streamer: the bid is already there |
| In the browser | — | Rejected: keys would leave the server |

**Where catalogue data lives**

| | How | Trade-off |
| --- | --- | --- |
| Ask Wikidata per bid | No storage | Rate limited after a handful of requests in our test; sends titles out per bid |
| **Own copy, refreshed (chosen)** | About 395,000 titles in Postgres | A first fill that takes hours, then fast and independent |
| Contracts with TMDB, IGDB | Richer data | Not chosen (PD6-2) |

**How rules are judged**

| | How | Trade-off |
| --- | --- | --- |
| Compile hard rules to predicates (ADR-0008 as written) | One model call when rules are saved, the streamer reviews the result | Exact, but adds a compile and review screen and fails on rules that don't map to a fact |
| **The model judges each rule against given facts, Go checks and scores (chosen)** | One call per item and rule set, cached | Simple editor in plain language. Mistakes are possible, so a hard rule only counts when it rests on a catalogue fact |

## 3. Flow

```mermaid
flowchart LR
  T[Twitch redemption] --> D[deliver: BidQueued]
  D --> E{AI applies?}
  E -- no --> O[today's auto-add setting]
  E -- yes --> N{exact name match<br/>with a lot?}
  N -- yes --> P[placed, as today]
  N -- no --> J[job ai.check]
  J --> I[identify: cache or model]
  I --> C[find in catalogue]
  C --> S[judge rules: cache or model]
  S --> R[command applyAICheck]
  R --> A[add / review / rejected]
```

1. `inbox.deliver` works as in M3. AI **applies** to a bid when it is on, the plan has it, the auction's
   type is supported, the bid reaches the minimum points and lots are named from the message. If it
   doesn't apply, the bid follows today's `autoAdd` setting exactly. If it does, `autoAdd` only does
   the exact-name match and the rest is left to AI. In the transaction that commits `BidQueued`, the
   engine inserts the job `ai.check{inboxId, auctionId}`, so a crash loses neither.
   **Bids added by hand** with a message are checked too (owner, 2026-12-31), by the bid's own id
   (`Bid.CheckKey`). Their result never moves them: the person who typed them in places them.
2. The job runs on the new queue `enrich` (16 workers per process, no engine needed until step 6).
3. **Identify.** Look up the hash of the normalised message in `ai_identify_cache`. On a miss,
   reserve one check from the allowance and ask the model for up to three candidates: title,
   original title, type, year, confidence. A message that is exactly one title of the auction's type
   needs no model.
4. **Match.** Find each candidate in the catalogue by normalised name and type; the year breaks
   ties, then popularity. A store link in the message is resolved by its id and skips the model.
   When the catalogue does not have a title the model is sure of, the title is the bid's **guess**:
   shown as "Not confirmed" with a search link. It is made from the message, so it is stored in
   `bid_texts.guess` and erased with it (A3), never in an event, a snapshot or a cache.
5. **Judge.** With rules for this type, look up `(rules hash, item)`; on a miss ask the model for a
   verdict per rule. The score and route follow §6.
6. **Apply.** The internal command `applyAICheck` runs as the integration actor. If a person placed the
   bid meanwhile, the result is attached to it and nothing moves. If the bid was split, deleted or
   refunded, the result is dropped.
7. **Deadline 20 s** from delivery for steps 3–5. After it, or on any failure, the result is
   `unavailable` with a reason and the bid stays in the queue. A late answer is dropped.
   `ai.sweep` (every 30 s) ends checks whose job was lost.

**Routes**

| Route | When | What happens |
| --- | --- | --- |
| `add` | confident match and score ≥ *add from* (7) | Joins the lot of the same item, else creates a lot with the catalogue title and links |
| `review` | score between the thresholds, or low confidence, or several candidates | Waits in the queue with candidates and reasons |
| `rejected` | score ≤ *reject up to* (3) | Waits in the queue marked "Rejected by AI"; one click refunds it |
| `links` | no rules for this type, and a sure title of the auction's type | No score. The match is shown and the streamer's normal auto-add setting applies |
| `unavailable` | failure, timeout, allowance used up, nothing recognised | Waits in the queue with the reason, also with auto-add *Always*: an unchecked bid must not slip past the rules |

**A different type.** The item's own type chooses the rules and the lot's type. A film asked for in a
Games auction is judged by the Movies rules but always goes to `review`, marked "Different type".

"The same item" means a lot whose links hold the same store id, or whose name matches the title.

## 4. Catalogue (`internal/catalog`)

**Sources (M6-01).** Checked 2026-12-31:

| Source | Finding | Use |
| --- | --- | --- |
| Wikidata | CC0 | Titles, aliases (en, ru, original), ids, genre, year, runtime, episodes, seasons, game mode |
| Steam Web API | 100,000 calls a day; key needed; no clause against commercial use | `IStoreService/GetAppList`: names and ids of games missing from Wikidata |
| TMDB, IMDb, MyAnimeList, IGDB | Commercial use needs a contract or written permission | Not called. Links built from ids in Wikidata only |
| Kinopoisk, HowLongToBeat | No official API found | Not called. Kinopoisk links built from Wikidata ids |
| Shikimori | Credit and link required; commercial terms not confirmed | Not used |

Measured: 395,475 Wikidata items have a Steam, Epic, Kinopoisk or MyAnimeList id. Games with only a GOG
id, and films and series with only an IMDb id, are included too; step 1 counts them and, above one
million items in total, keeps those with a Wikipedia article. In a test of 18
titles (half Russian) 14 led to the right entry, not always as the first result. The four misses
were a new game's short name, a cartoon found as its film, a slang word and an abbreviation; the
model turns such messages into proper titles before the lookup.

**Tables.** `catalog_items(id, kind, title_en, title_ru, title_orig, year, facts jsonb, ids jsonb,
popularity, source, updated_at)` and `catalog_names(kind, norm, item_id)`. `norm` is
`history.NormalizeLotName`, moved to a shared package. Exact lookup by `norm`; no `pg_trgm`.

**Filling.** Nothing imports by itself: the owner starts and stops each source on the admin Features
page, or runs `api catalog import`. `api catalog starter` adds about 1,000 well-known titles that ship
with the program, without any request, enough to try the checks. An import lists ids with SPARQL, reads titles in batches of 400 and stores a
cursor, so it can stop and continue. It honours `Retry-After` and sends a `User-Agent` with
`CATALOG_CONTACT_URL`, which Wikimedia's policy asks for. Measured: 133,000 ids in 2 s and a batch of 400
titles with all their facts in 4 s, so the first fill takes an hour or two. A later run
reads only what changed. Two imports never run at the same time, and an unreachable source leaves the
old copy in use. **No import starts by itself, in any environment** (owner, 2026-12-31): the operator starts
one with the command, later from the admin area. The jobs `catalog.refresh` and `catalog.steam` exist
for that button.

**Facts** use fixed keys: `genres`, `year`, `runtimeMin`, `episodes`, `seasons`, `modes`, `stores`,
`exclusive`. `stores` is complete only for stores we hold ids for; a missing id is "unknown", not "not sold there".

**Console exclusives** (asked for by the owner, 2026-12-31). `exclusive` is `playstation` or `xbox` when every
platform Wikidata lists for a game belongs to that one family and no PC store id is known. A lot takes it
from its title, and the board, the bid card and the public pages show the console's logo. Video games
without any store id are therefore in the catalogue too, when they have a page on some Wikimedia site.

## 5. AI providers (`internal/enrich`)

```go
type Model interface {
    Identify(ctx context.Context, message string, kind Kind) (Identification, Usage, error)
    Judge(ctx context.Context, rules []Rule, item Item) ([]Verdict, Usage, error)
}
```

Two implementations, each with its official SDK and strict JSON-schema output:

| | Anthropic | OpenAI |
| --- | --- | --- |
| SDK | `github.com/anthropics/anthropic-sdk-go/v2` | `github.com/openai/openai-go/v4` |
| Call | Messages, `output_config.format`, effort `low` | Responses, `text.format`, `store: false` |
| First model | `claude-haiku-5-5` | `gpt-6-luna` |
| Price per 1M tokens (in / out) | $0.10 / $0.50 | $0.10 / $0.50 |

At about 1,500 tokens in and 400 out, one uncached bid costs about $0.0004 with either. Thinking
tokens come on top; the eval measures them.

**Main and backup (PD6-1).** `Router` implements `Model` over both. The main provider gets 7 s per
call. On a timeout, connection error, any HTTP error or output that fails validation, the backup gets
the same call once, with 7 s, inside the 20 s deadline. That includes 400, which is also how Claude
reports an account without credit. SDK retries are off, because the
backup is the retry. A refusal is not passed on: the bid goes to the queue. Each provider has a
circuit breaker (half of at least 10 calls in a minute failed → skipped for 2 minutes). A 401 or 403
also raises an alert, since it means a broken key. With one key configured there is no backup; with
none, the AI settings are hidden.

**Prompt safety.** The message is untrusted input in a delimited field. The model has no tools. Output
is checked against the schema and again in Go: known rule ids, known kinds, lengths, ranges. The worst
a hostile message can do is name a different title, which the reasons on the card make visible.

**Configuration:** `AI_PROVIDER`, `AI_BACKUP_PROVIDER` (`anthropic` or `openai`; unset = whichever has a
key, Anthropic first; `none` = no backup),
`ANTHROPIC_API_KEY`, `OPENAI_API_KEY`, `AI_ANTHROPIC_MODEL`, `AI_OPENAI_MODEL`, `AI_ENABLED` (kill
switch), `AI_DAILY_CAP_USD`, `AI_CHECKS_PRO`, `AI_CHECKS_TRIAL`, `STEAM_API_KEY`,
`CATALOG_CONTACT_URL`. Keys are Container Apps secrets.

## 6. Rules and score

A rule is `{id, text (1–200 characters), kind: hard | soft, weight 1–10}`; at most 20 per type. For
each rule the model returns `{factKey, value, compare, amount, limit, result: pass | partly | fail | unknown}`.

- **Every rule is answered.** The answer has one required field per rule; one that leaves a rule out is
  not usable and goes to the backup. *Check again* asks once more when a stored verdict is unknown.
- **Numbers.** For a rule about one number the model names the title's number and the limit, and the
  server compares them; the model's own result does not count then (QA 2026-12-31: 201 minutes passed
  "not longer than 3 hours").

- **Basis.** If `factKey` names a fact we sent, the verdict is *from the catalogue*. Otherwise it is an
  *AI estimate* and is labelled so on the card (PD6-3).
- **Hard rules.** `fail` from the catalogue → score 1. `fail` as an estimate, `partly` or `unknown`
  never triggers the rule; it sends the bid to `review`.
- **Soft rules.** `score = round(1 + 9 × Σ(weight × value) / Σ weight)` with pass 1, partly 0.5,
  fail 0. `unknown` leaves both sums. With no soft verdict left and no hard rule broken, the score is 10
  when every hard rule passed, else there is no score and the bid goes to `review`.
- **Confidence.** Below 0.75, or two candidates within 0.15 of each other → `review`.

Example: prefer singleplayer (5) passes, shorter than 20 h (7) fails → 1 + 9 × 5/12 = 4.75 → **5**.

Thresholds: *add from* 7 and *reject up to* 3 by default, with `1 ≤ reject < add ≤ 10`. The numbers
0.75 and 0.15 are starting values; the eval sets them.

## 7. Domain, storage, API

**Domain.** Results live in `Auction.Checks`, a map from inbox id to `BidCheck`, not in `Bid`: moves,
splits, undo and rollback copy bids, and none of them may bring an old result back.

```go
type BidCheck struct {
    State      string        // checking | done | unavailable
    Run        int64         // seq of the event that started it; a result for another run is dropped
    Recheck    bool          // started by a person: never places or refunds
    Reason     string        // for unavailable: timeout | provider | allowance | notFound | refused | off
    Route      string        // add | review | rejected | links
    Score      int           // 1–10, 0 = none
    Override   int           // a person's score, 0 = none
    Item       *CheckItem    // id, title, type, year, links
    Candidates []CheckItem   // at most 3
    Verdicts   []CheckVerdict // rule id, text, hard, result, estimate, value
    RulesHash  string        // the rules it was judged by
}
```

Events: `BidQueued.checking` starts the first check, `CheckStarted` a later one (recheck, choose),
`BidChecked` records a result, `CheckChanged` a person's score or an undo. `applyCheck` (internal)
emits `BidChecked` and, for `add`, the existing `LotAdded` and `BidMoved` with `PlacedBy: "auto"`. A
lot keeps the title it was made from (`Lot.ItemID`): the same title joins it even after a rename, and a
remake with the same name gets its own lot, "Title (year)".

`value` is at most 40 characters and comes from the judge call, which never sees the message (A3).
Lots created by AI get the catalogue title, type and links.

**Undo and rollback.** Undoing an automatic placement returns the bid to the queue with its result, and
AI does not place it again. `ai.choose`, `ai.recheck` and `ai.override` can be undone and restore the
earlier result.
`BidChecked` itself cannot be undone. A rollback keeps each bid's newest result, so nothing is checked
or paid for twice. A bid left in "checking" without a job becomes `unavailable` through the sweep.

**Commands** (permission *Review AI*): `ai.choose{bidId, itemId}` picks a candidate and judges it,
`ai.override{bidId, score}` replaces the score, `ai.recheck{bidId}` runs the check again (10 a minute
per auction, counts towards the allowance). Each is an event, so it appears in the log with its
author. These three only change what the card shows: they never place or refund a bid, because *Review
AI* does not include *Refunds*. Accepting is the existing *place* or *create lot*; `queue.createLot`
gains an optional `itemId`, which gives the lot the catalogue title, type and links. Refunding is the
existing delete with *Refunds*.

After a change of rules or thresholds, waiting bids keep their score, marked "Older rules", and can be
rechecked one by one. There is no bulk rescoring in M6.

**Migrations.** `00016_catalog.sql`: `catalog_items`, `catalog_names`, `catalog_ids`, `catalog_sync`.
`00017_ai_enrichment.sql`:
`ai_rules(streamer_id, kind, rules jsonb, hash, version)`, `ai_checks(inbox_id, auction_id, state,
provider, model, tokens, cost_micros, created_at, finished_at)`, `ai_identify_cache(hash, kind,
candidates of item ids, expires_at)`, `ai_score_cache(rules_hash, item_id, item_updated_at,
verdicts)`, `ai_usage(streamer_id, period_start, checks, cost_micros)`, `ai_spend(day,
cost_micros)`. No column holds a message or a title taken from one.

**HTTP.** `GET/PUT /api/v1/ai/settings` (on/off, thresholds, minimum points, automatic refunds) and
`GET/PUT /api/v1/ai/rules/{kind}`, both versioned like settings. A moderator with *Edit AI rules and
settings* may edit rules; the settings stay the streamer's. `GET /api/v1/ai/status` returns used and
total checks. `Entitlements` gains `AI bool` and `AIChecks int`.

**Automatic refunds (PD6-4).** Off by default. It applies only when a hard rule
failed on a catalogue fact or the score rests on no estimate. `applyAICheck` then also emits
`PaidBidsRemoved` with outcome `refund`. The authority is the streamer's setting: only the streamer can
turn it on, the version of the setting is stored in the event, and the log says "Refunded automatically
by AI rules". It runs only on the first check, never after a recheck.

## 8. Frontend

Bid card in the queue:

```text
┌──────────────────────────────────────────┐
│ 5,000 pts                        Twitch  │
│ viewer42  19:10                          │
│ ✦ S.T.A.L.K.E.R. 2 · game · 2024         │  the message on hover, focus or tap
│ Steam  Epic  GOG                         │
│ 5/10 · Review                        ▾   │
│   ✓ Available on Steam                   │
│   ✗ Shorter than 20 h: about 40 h        │
│     (AI estimate)                        │
│ [Create lot] [Place in lot] [Delete]     │
└──────────────────────────────────────────┘
```

- **The title replaces the message**; without a title the message stays. Every bid of a type with a
  catalogue has a link: the title's own, else those of the lot it matches, else a search on Steam, IMDb
  or MyAnimeList (owner, 2026-12-31).
- States: "Checking…" (the buttons already work), a score with its route, candidates as a short list
  to pick from, "Rejected by AI" with *Refund* first, and one quiet line when AI was unavailable.
- Reasons are folded on phones. Score colours always come with a word.
- Settings gain **AI checks**: switch, used/total this month, two thresholds, minimum points,
  automatic refunds (with a warning), and the rule editor with a tab per type. Without Pro it shows
  what the feature does and that it needs Pro.
- The queue can be filtered by *All*, *Needs review*, *Rejected*.
- en and ru texts; works at 360 px without sideways scrolling.

## 9. Privacy, limits, documents that change

- **What leaves the server:** message text to the active provider; rules and catalogue facts to the
  same. OpenAI keeps abuse logs up to 30 days by default. Anthropic's documentation says content is
  not kept by default for Haiku; its privacy centre has named 30 days before. The register records
  the terms of both contracts when they are signed.
- **Both providers must be in the privacy text and the processor register before real viewers' messages
  are sent.** Until then staging uses the streamer's own test bids.
- Messages are normalised before sending: `@mentions`, e-mail addresses, phone numbers and links other
  than store links are removed.
- **Allowance:** a check is counted once per bid, when the bid first needs a model call of either kind.
  Results from the caches are free and keep working when the allowance is used up. A switch to the
  backup counts nothing extra; a recheck that calls a model counts again. It is reserved in one atomic
  statement, per calendar month (UTC) until M9 brings billing periods. A trial's allowance is a total.
- **Limits:** a daily spend cap for the whole app; a spend limit in each provider's console.
- **Metrics:** checks by route and reason, latency, provider calls by outcome, failovers, spend, catalogue
  age. No label holds a streamer.
- **Documents:** ADR-0008 (after delivery, no compiled rules, two providers, no `pg_trgm`), ADR-0013
  (OpenAI, `ai_*` tables), `SPEC.md` (sources, providers, estimates), `security.md`, `README.md` Q8.

## 10. Steps

Each step merges green. The feature stays hidden until step 8 because no key is configured.

| # | Step | Story |
| --- | --- | --- |
| 1 | Catalogue tables, Wikidata and Steam import, lookup. Starts with a one-hour check of import speed and of the fields Steam returns | M6-01, M6-04 |
| 2 | `enrich.Model`, both providers, router, breaker, fakes | M6-03 |
| 3 | Eval command and message set; choose models and numbers | M6-02 |
| 4 | Rules: storage, API, scoring in Go | M6-05, M6-06 |
| 5 | Domain: `applyAICheck`, events, overrides, undo and rollback | M6-06, M6-07 |
| 6 | Job, caches, allowance, caps, sweep | M6-08 |
| 7 | Settings and rule editor | M6-05 |
| 8 | Bid card, candidates, filter, overrides | M6-07 |
| 9 | Browser QA, documents, staging keys | all |

Steps 1, 2 and 4 are independent. Step 3 needs 1 and 2; step 6 needs 1, 2, 4 and 5.

**Eval (step 3).** About 300 messages in `backend/internal/enrich/testdata`: written by us in Russian,
English and mixed, with typos, slang, jokes, several titles in one message and attempts to manipulate
the AI (PD6-11). The owner checks the labels. The
command compares both providers on right title, right type, rule agreement, latency and cost, and
prints a table. It runs by hand, since every run costs money (a few cents), never in CI.

## 11. Tests and QA

- **A1:** the provider hangs, fails, returns rubbish, or the process is killed at each step → the bid is
  in the queue, can be placed by hand, and is never placed twice.
- **A2:** the recorded request bodies of both providers contain the message and nothing else about the
  viewer, streamer or bid.
- **A3:** the erasure test of M5 runs with AI on; the scan of every table finds neither name nor message.
- **A4/A7:** no link outside the allowed hosts; public responses unchanged.
- Router: each error class fails over once; a refusal does not; the breaker opens and closes.
- Score: a table of cases, and a property test that a better verdict never lowers a score.
- Domain: `applyAICheck` joins the random command generator; replay, undo and rollback stay exact.
- Allowance: 100 parallel checks with 10 left → exactly 10 run.
- Browser QA per story with a fake provider, on desktop and at 360 px, then once with real keys.

**Done when:** the A1 tests pass, and on the labelled set at least 90 % of titles are right and at
least 90 % of rule verdicts agree with the labels. Below that, thresholds or models change first.

## 12. Product decisions

| # | Question | Decision |
| --- | --- | --- |
| PD6-1 | Two providers | **Decided 2026-12-31:** one main, the other takes over automatically |
| PD6-2 | Catalogue | **Decided 2026-12-31:** Wikidata plus Steam |
| PD6-3 | Missing facts | **Decided 2026-12-31:** AI estimate, labelled; never triggers a hard rule |
| PD6-4 | Low scores | **Decided 2026-12-31:** a person confirms the refund; automatic refunds can be turned on |
| PD6-5 | Which types | **Decided 2026-12-31:** Games, Movies, Series, Anime. Others keep today's behaviour |
| PD6-6 | AI and the auto-add setting | **Decided 2026-12-31:** with AI on and rules set, the thresholds decide; an exact name match still joins at once |
| PD6-7 | Default for Pro | **Decided 2026-12-31:** off until the streamer turns it on, because messages then go to an outside company |
| PD6-8 | Allowance until the eval | **Decided 2026-12-31:** 1,000 checks a month for Pro, 100 in total for a trial (about $0.40 and $0.04 before thinking tokens). M6 ships before billing (M9), so until then every streamer with the default Pro plan has it |
| PD6-9 | Daily spend cap | **Decided 2026-12-31:** $5 for the whole app; AI pauses until the next day when it is reached |
| PD6-10 | Main provider at the start | **Decided 2026-12-31:** Claude, with OpenAI as backup, until the eval says otherwise |
| PD6-11 | Real viewers' messages in the eval | **Decided 2026-12-31:** not yet. Start with written examples; repeat with real messages once both providers are in the privacy text |
