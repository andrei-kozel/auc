# M6 Foundations Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** The three independent parts M6 stands on: a local title catalogue, two interchangeable AI providers, and the scoring rules.

**Architecture:** `internal/catalog` holds our copy of Wikidata and Steam titles in Postgres and answers lookups. `internal/enrich` holds the provider interface, one adapter per SDK, a router that fails over, and the pure scoring functions. Nothing is wired into bids yet; a second plan covers the job, the domain, the API and the screens.

**Tech Stack:** Go 1.27.5, pgx, goose migrations, `github.com/anthropics/anthropic-sdk-go/v2` v2.27.0, `github.com/openai/openai-go/v4` v4.17.0.

**Spec:** `docs/architecture/m6-design.md` (§4, §5, §6)

## Global Constraints

- A2: no parameter, log line or error of `enrich` carries a nickname, user, streamer, auction, bid or amount. Bid messages and model output are never logged.
- A4: links are built by our code from catalogue ids. A URL from a model is never used.
- A5: Go computes score and route.
- Models: `claude-haiku-5-5` and `gpt-6-luna`; effort `low`; OpenAI `store: false`; SDK retries 0; 7 s per call.
- Score: `round(1 + 9 × Σ(weight × value) / Σ weight)`, pass 1, partly 0.5, fail 0. Confidence limit 0.75, candidate gap 0.15, thresholds 7 and 3.
- At most 20 rules per type, rule text 1–200 characters, weight 1–10, verdict value at most 40 characters.
- Kinds are the auction types `games`, `movies`, `series`, `anime`.
- Local Go: `CGO_ENABLED=0 GOTOOLCHAIN=go1.27.5`; database tests need `AUC_TEST_DATABASE_URL`.
- No test calls a real outside service.

## Review Focus

- Two titles with the same name and kind and no year (*Resident Evil 4*, 2005 and 2023) → both come back, most popular first, never a silent single answer (Task 1).
- An import interrupted halfway, or a source answering 429 or 500 → the old entries stay usable and the next run continues (Task 2).
- A message that is only emotes, a mention or a phone number → empty after cleaning, so no model call (Task 3).
- Both providers slow at once → the caller gets an error inside its deadline, not after 14 s plus overhead (Task 4).
- A model returning a verdict for a rule that doesn't exist, or leaving one out → unknown ids are dropped, missing ones count as `unknown` (Task 5).

---

### Task 1: Catalogue tables and lookup

**Files:**
- Create: `backend/internal/platform/textnorm/textnorm.go`, `backend/internal/catalog/{catalog,links,store}.go`, `backend/internal/migrations/sql/00016_catalog.sql`
- Modify: `backend/internal/history/lotkey.go` (`NormalizeLotName` calls `textnorm.Title`)
- Test: `backend/internal/catalog/{links,store}_test.go`

**Interfaces produced:**

```go
package textnorm
func Title(s string) string // the body of history.NormalizeLotName, moved

package catalog
type Kind string // KindGames "games", KindMovies "movies", KindSeries "series", KindAnime "anime"
type Facts struct {
    Genres []string; Year, RuntimeMin, Episodes, Seasons int; Modes, Stores []string
} // JSON keys: genres, year, runtimeMin, episodes, seasons, modes, stores; empty ones omitted
type IDs struct{ Steam, Epic, GOG, IMDb, Kinopoisk, MAL string }
type Item struct {
    ID string // "Q190525" or "steam:1030300"
    Kind Kind; TitleEN, TitleRU, TitleOrig string; Facts Facts; IDs IDs
    Popularity int; Source string; UpdatedAt time.Time
}
func (i Item) Title() string            // EN, else original, else RU
func (i Item) Links() []auction.Link    // fixed order: steam, epic, gog, imdb, kinopoisk, mal
type Query struct{ Names []string; Kind Kind; Year int } // Kind "" = any, Year 0 = unknown
func NewStore(pool *pgxpool.Pool) *Store
func (s *Store) Lookup(ctx context.Context, q Query) ([]Item, error) // ≤ 5
func (s *Store) ByLink(ctx context.Context, url string) (Item, bool, error)
func (s *Store) Get(ctx context.Context, ids []string) ([]Item, error)
func (s *Store) Upsert(ctx context.Context, items []NamedItem) error // NamedItem{Item; Names []string}
```

`Lookup` order: a year within 1 of the asked one first, then popularity descending, then id. Tables:
`catalog_items` (id text PK, kind with CHECK, titles, year int, facts jsonb, ids jsonb, popularity int, source with CHECK `wikidata|steam`, updated_at), `catalog_names` (kind, norm, item_id FK cascade, PK of all three, index on `(norm, kind)`), `catalog_ids` (store, store_id, item_id FK cascade, PK `(store, store_id, item_id)`), `catalog_sync` (source PK, cursor text, started_at, finished_at, items bigint).

- [x] Write `links_test.go`: ids `{Steam:"1030300", IMDb:"tt1", Kinopoisk:"447301", MAL:"5114"}` give `https://store.steampowered.com/app/1030300`, `https://www.imdb.com/title/tt1/`, `https://www.kinopoisk.ru/film/447301/`, `https://myanimelist.net/anime/5114`; an id with characters outside its pattern gives no link
- [x] Write `store_test.go`: `TestLookupFindsRussianAndAlias`, `TestLookupSameNameReturnsBothByPopularity`, `TestLookupYearComesFirst`, `TestLookupKindFilters`, `TestByLinkSteamURL`, `TestUpsertReplacesNames` (a removed alias is no longer found)
- [x] Run `go test ./internal/catalog/ ./internal/history/`; expect build failures, then implement until they pass
- [x] Run `go test ./internal/migrations/` (up and down); commit "Catalogue: titles, names and links"

### Task 2: Import from Wikidata and Steam

**Files:**
- Create: `backend/internal/catalog/{wikidata,steam,import,jobs}.go`
- Modify: `backend/internal/config/config.go` (`STEAM_API_KEY`, `CATALOG_CONTACT_URL`), `backend/cmd/api/main.go` (`api catalog import [wikidata|steam]`), `backend/internal/app/app.go` (periodic `catalog.refresh` weekly and `catalog.steam` daily, only with their setting), `.env.example`
- Test: `backend/internal/catalog/{wikidata,steam,import}_test.go` with recorded answers in `testdata/`

**Interfaces produced:** `NewImporter(ImporterOptions{Pool, Logger, HTTP, SPARQLURL, SteamURL, ContactURL, SteamKey, Pause})`, `(*Importer).Wikidata(ctx) (int, error)`, `(*Importer).Steam(ctx) (int, error)`.

Approach: one SPARQL query per id property lists entity ids as CSV (133,000 Steam ids took 1.9 s), then batches of 400 with `VALUES` read labels, aliases (en, ru), original title, ids, class, genres, date, runtime, episodes, seasons, modes and sitelink count (= popularity). Kind: Steam, Epic or GOG id → games; MyAnimeList id → anime; otherwise by class, film → movies, series → series, else skipped. Batches run in id order; `catalog_sync.cursor` holds the last finished id.

- [x] One real batch of 400 with every field: 3.8 s, 94 KB (2026-12-31)
- [x] Put a trimmed real answer in `testdata/`
- [x] Tests: `TestWikidataMapsGameFilmSeriesAnime`, `TestWikidataSkipsPeople`, `TestImportResumesAfterFailure` (the server fails on batch 2, the second run asks for batch 2 first), `TestImportHonoursRetryAfter`, `TestImportSendsContactUserAgent`, `TestImportNeedsContactURL`, `TestSteamAddsOnlyUnknownApps`, `TestSteamUsesIfModifiedSince`, `TestSteamKeyNeverInErrors`
- [x] Implement; run the tests
- [ ] Run the real import into a local database (needs the owner's `CATALOG_CONTACT_URL`); record count, duration and table size here; repeat the 18-title check from the design
- [ ] Confirm the form of Steam's answer with a real key
- [x] Commit "Catalogue: import from Wikidata and Steam"

Measured with 17 requests on 2026-12-31, before the real import: 560,622 items listed, IMDb-only
films and series included (their two list queries took 24 s and 21 s of the 60 s allowed). Batches of
400 took 1.2, 1.2 and 14.2 s, so 1,402 batches with a pause of 1 s take about 1 to 2.5 hours. Of 1,200
random items 1,142 were kept; the rest mostly had no English, Russian or original title. One item
takes about 1.0 KB with indexes: roughly 550 MB. In one week 7,342 of the Steam and 34,776 of the
Kinopoisk items changed. 35,312 video games with a page on some Wikimedia site have none of the ids we list by
(mostly console games); they were added afterwards for the console logos (design §4).

### Task 3: The model interface and both providers

**Files:**
- Create: `backend/internal/enrich/{enrich,clean,prompt,schema,validate,anthropic,openai}.go`
- Test: `backend/internal/enrich/{clean,validate,anthropic,openai}_test.go`

**Interfaces produced:**

```go
package enrich
type Candidate struct{ Title, OriginalTitle string; Kind catalog.Kind; Year int; Confidence float64 }
type Identification struct{ Candidates []Candidate } // ≤ 3, best first; empty = nothing recognised
type Rule struct{ ID, Text string; Hard bool; Weight int }
type Result string // ResultPass "pass", ResultPartly "partly", ResultFail "fail", ResultUnknown "unknown"
type Verdict struct{ RuleID string; Result Result; FactKey, Value string }
type Usage struct{ Provider, Model string; InputTokens, OutputTokens, CostMicros int64 }
type Model interface {
    Identify(ctx context.Context, message string, kind catalog.Kind) (Identification, Usage, error)
    Judge(ctx context.Context, rules []Rule, item catalog.Item) ([]Verdict, Usage, error)
}
var ErrRefused, ErrInvalidOutput error
type ProviderError struct{ Provider string; Status int; Err error } // Status 0 = no answer
func CleanMessage(s string) string
func NewAnthropic(ProviderOptions) Model
func NewOpenAI(ProviderOptions) Model // ProviderOptions{APIKey, Model, BaseURL string; HTTP *http.Client}
```

`CleanMessage` removes `@mentions`, e-mail addresses, phone numbers (9 or more digits) and links outside the store hosts, and collapses spaces. Both adapters share the prompts, the schemas and `validate.go`. Usage is returned with errors too when the provider reported it.

- [x] `clean_test.go`: `"@bob Сталкер 2 давай"` → `"Сталкер 2 давай"`; `"cyberpunk 2077"` and `"1984"` unchanged; `"+46 70 123 45 67"`, `"a@b.se"` and `"@bob"` → `""`; a Steam link stays, `https://evil.example/x` goes
- [x] Provider tests against `httptest`: the request body has the exact model, low effort, a strict schema, `store:false` (OpenAI), the message, and only the expected keys; an answer that starts with a thinking block is read correctly; refusal → `ErrRefused`; cut-off answer, wrong JSON, `schema_enforcement_failed` → `ErrInvalidOutput`; 429 → `ProviderError{Status:429}` after exactly one request; no error text contains the key or the message
- [x] `validate_test.go`: confidence outside 0–1, unknown kind, a fourth candidate, a 300-character title, an unknown rule id, a `FactKey` we did not send (kept as an estimate: `FactKey` becomes `""`)
- [x] Implement, run, commit "AI: one interface, Claude and OpenAI behind it"

### Task 4: Main and backup

**Files:**
- Create: `backend/internal/enrich/{router,breaker,config}.go`
- Modify: `backend/internal/config/config.go`, `.env.example`
- Test: `backend/internal/enrich/router_test.go`, `backend/internal/config/config_test.go`

**Interfaces produced:** `NewRouter(RouterOptions{Primary, Backup Model; CallTimeout time.Duration; Metrics *Metrics}) *Router` (implements `Model`), `FromConfig(config.Config, *Metrics) (Model, bool)`; `false` = no key configured. Settings: `AI_ENABLED` (default true), `AI_PROVIDER` (default `anthropic`), `AI_BACKUP_PROVIDER` (default the other one when it has a key), both keys, `AI_ANTHROPIC_MODEL`, `AI_OPENAI_MODEL`, `AI_DAILY_CAP_USD` (5), `AI_CHECKS_PRO` (1000), `AI_CHECKS_TRIAL` (100).

- [x] Tests: `TestRouterFailsOverOnce` for timeout, no connection, 401, 403, 408, 429, 500 and `ErrInvalidOutput`; `TestRouterKeepsRefusal` (backup not called); `TestRouterStopsWithCallerDeadline`; `TestRouterWithoutBackup`; `TestBreakerOpensAtHalfOfTen`, `TestBreakerClosesAfterTwoMinutes`; `TestRouterSumsUsage`; config: an unknown provider and the same provider twice are refused, one key only gives no backup
- [x] Implement, run, commit "AI: the backup provider takes over when the main one fails"

### Task 5: Score and route

**Files:**
- Create: `backend/internal/enrich/score.go`
- Test: `backend/internal/enrich/score_test.go`

**Interfaces produced:**

```go
type Thresholds struct{ AddFrom, RejectUpTo int } // DefaultThresholds{7, 3}; Valid(): 1 ≤ reject < add ≤ 10
type Judged struct {
    Score int // 0 = none
    NeedsReview, HardFail, UsesEstimate bool
    Verdicts []Verdict // one per rule, in rule order
}
type Route string // RouteAdd "add", RouteReview "review", RouteRejected "rejected", RouteLinks "links"
func Score(rules []Rule, verdicts []Verdict) Judged
func Decide(j Judged, hasRules, sureMatch, sameType bool, t Thresholds) Route
func SureMatch(c []Candidate) bool
func ValidateRules(rules []Rule) error
```

- [x] Table tests: singleplayer (5) pass and length (7) fail → 5; hard fail from a fact → 1 and `rejected`; hard fail as an estimate → `review`, never `rejected`; hard unknown with soft 10 → `review`; only hard rules, all pass → 10; all soft unknown, no hard → no score and `review`; no rules → `links`; different type with score 10 → `review`; 0.75 sure and 0.74 not; 0.90 and 0.76 not sure, 0.90 and 0.74 sure
- [x] Property test (1,000 random cases): improving one verdict never lowers the score; the score is always 0–10
- [x] Implement, run, commit "AI: score and route"

## Self-review

Design §4 → Tasks 1 and 2; §5 → Tasks 3 and 4; §6 → Task 5. The design's step 3 (eval) and steps 5–9 are in the second plan. The design names one migration; the catalogue gets its own (`00016`), and the AI tables follow in `00017`.
