# M4-03 engine grants (step 3) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Moderators act on their streamer's live auction within their granted permissions; a revocation takes effect on the next batch.

**Architecture:** The engine resolves every caller to an `auction.Actor` through `access` (a per-streamer grants cache for reads and admission) and, inside the actor, through `actorFor` (the actor's own authoritative copy of the grants, reloaded on `GrantsChanged`). Rate buckets move from per auction to per (auction, user) under a per-auction ceiling for moderators.

**Tech Stack:** Go, pgx, `golang.org/x/time/rate`, Prometheus client; tests against the compose Postgres.

**Spec:** `docs/superpowers/specs/2026-12-09-m4-03-engine-grants-design.md`, which argues from `docs/architecture/m4-design.md` §6.1, §6.2, §6.5, §6.7. Read both.

## Global Constraints

- Run Go tests on this Mac with `CGO_ENABLED=0` and `AUC_TEST_DATABASE_URL='postgres://auc:auc@localhost:5433/auc?sslmode=disable'`; no `-race` locally.
- `Options.Grants == nil` means streamer-only, exactly as today: every existing engine test passes unchanged.
- The streamer (`userID == streamerID`) is always `{Kind: ActorStreamer, ID, Permissions: AllPermissions}`, whatever `Grants` returns.
- Until step 7, a moderator without `auction.PermViewAmounts` is refused reads (`Subscribe`, `State`, `Verify`) with `ErrForbidden`; their commands are not refused for that reason.
- System and integration envelopes (`env.system`, `env.actor.Kind == ActorIntegration`) keep their actors and are never rate limited by the new buckets.
- `Create`, `Current`, `List`, `Table`, `SubmitCommand` and `RedemptionGroups` (the redemptions endpoints) stay streamer-only: after `get`, a non-streamer actor gets `ErrForbidden`.
- Grants cache: entries older than 30 s are reloaded; `GrantsChanged` bumps the streamer's generation so a load that started before it is not stored.
- `GrantsChanged(streamerID)` never blocks.
- Ceilings are the per-auction limiters at 3× burst and 3× rate of the per-user sizes; only moderators' commands draw from them.
- Metric names exactly: `auc_grants_reloads_total` (counter), `auc_forbidden_total` with label `kind` = `command` | `read`. No per-user or per-auction labels.
- Error frame on a dropped subscription: `realtime.ServerMessage{Type: realtime.MsgError, AuctionID: <id>, Code: realtime.ErrCodeForbidden, Message: "not allowed"}`.
- Commit messages end with `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.

## Review Focus

1. A grants load fails (database down) while activating or reloading: the actor must answer `unavailable`, never fall back to admitting the user. Test in Task 2.
2. A moderator revoked while their command sits in the mailbox and `ctl` is full: the command is refused `forbidden`. Test in Task 2.
3. The streamer moderates nobody and `Grants` returns the streamer's own row with a display name: the streamer still gets `AllPermissions` and `ActorStreamer`, not `ActorModerator`. Test in Task 1.
4. A moderator who fills their own heavy bucket must not slow the streamer; two moderators together stop at the ceiling. Test in Task 3.
5. A moderator whose View amounts is removed while subscribed loses the subscription (error frame, no further frames). Test in Task 4.

---

### Task 1: `access`, the grants cache and admission

**Files:**
- Create: `backend/internal/engine/grants.go`
- Modify: `backend/internal/engine/engine.go` (Options, Engine fields, `get`), `backend/internal/engine/api.go` (`withState`, `Verify`, `Subscribe`, `Submit`), `backend/internal/engine/metrics.go`
- Test: `backend/internal/engine/grants_test.go`

**Interfaces:**
- Produces:
  - `type Grants interface { Active(ctx context.Context, streamerID string) (map[string]moderators.Grant, error) }` (engine imports `moderators`; `*moderators.Store` satisfies it).
  - `Options.Grants Grants` (nil = streamer-only).
  - `func (e *Engine) access(ctx context.Context, streamerID, userID string) (auction.Actor, error)` — `ErrForbidden` for no grant.
  - `func (e *Engine) GrantsChanged(streamerID string)` — in this task: bumps the cache generation and evicts the entry. Task 2 adds the actor notification.
  - `func canRead(a auction.Actor) bool` — streamer, or moderator with `PermViewAmounts`.
  - `get(ctx, id, userID)` returns `(*actor, auctionRow, auction.Actor, error)`; `userID == ""` (internal) returns a zero actor and skips the check.
  - metrics fields `grantsReloads prometheus.Counter`, `forbidden *prometheus.CounterVec` (label `kind`).

- [ ] **Step 1: Write the failing tests** in `grants_test.go` with a `fakeGrants` (mutex-guarded `map[streamerID]map[userID]moderators.Grant`, a `calls` counter, an optional `err`):
  - `TestAccessStreamerModeratorStranger`: streamer → `ActorStreamer`/`AllPermissions` even when the fake returns the streamer's own row with fewer permissions; moderator → `ActorModerator` with exactly the grant's permissions; stranger → `ErrForbidden`.
  - `TestAccessCacheTTLAndGrantsChanged`: two `access` calls within 30 s make one `Active` call; after advancing the engine clock 31 s, a second call; after `GrantsChanged`, the next call reloads and sees a revoked grant as `ErrForbidden`.
  - `TestModeratorSubmitsAndReads`: with `Options.Grants` set, a moderator with `PermPlaceBids|PermEditLots|PermViewAmounts` can `Submit` a `lot.add`, `State` and `Subscribe` (receives a snapshot) on the streamer's auction.
  - `TestModeratorWithoutViewAmountsCannotRead`: Helper preset (`auction.Presets[auction.PresetHelper]`) gets `ErrForbidden` from `State` and `Verify` and `realtime.ErrForbidden` from `Subscribe`, but `Submit` of `lot.add` succeeds.
  - `TestStrangerStillForbiddenWithGrants`: a user with no grant gets `ErrForbidden` from `Submit`, `State`, `Subscribe` and never activates the actor (no lease row for the auction after the call, as the existing review-finding-6 test checks).
  - `TestGrantsLoadErrorIsNotAdmission`: fake returns an error → `access` returns that error (not nil, not `ErrForbidden`), and `Submit` does not succeed.

- [ ] **Step 2: Run, expect FAIL** (undefined `Grants`/`access`):
  `cd backend && CGO_ENABLED=0 AUC_TEST_DATABASE_URL=… go test ./internal/engine -run 'TestAccess|TestModerator|TestStranger|TestGrantsLoad' -count=1`

- [ ] **Step 3: Implement `grants.go`, the Options field and metrics.** Cache: `map[streamerID]*grantsEntry{gen int64, loadedAt time.Time, grants map[string]moderators.Grant}` under its own mutex, plus `map[streamerID]int64` generations; a load records the generation before querying and stores the result only if it is unchanged. Clock is `e.opts.Now`. `auc_forbidden_total{kind="read"}` counts read refusals.

- [ ] **Step 4: Route callers through `access`.** `get()` replaces `allowed(streamerID)` with `access` (both the live-actor branch and the row branch, before activation, so strangers still never activate). `withState` (`State`, `Table`, `Verify`): `Table`, `SubmitCommand` and `RedemptionGroups` keep the streamer-only check (`actor.Kind == ActorStreamer`, else `ErrForbidden`; add a case for each to `TestStrangerStillForbiddenWithGrants` using a moderator); `State` and `Verify` require `canRead`. `Subscribe` requires `canRead`. `Submit` passes the resolved actor on to `precheck`/`prepare` (Task 2 uses it; in this task `prepare` sets `env.actor` to it instead of `streamerActor(userID)`).

- [ ] **Step 5: Run the new tests and the whole engine package, expect PASS:**
  `go test ./internal/engine -count=1`

- [ ] **Step 6: Commit** `M4-03 engine: access with a grants cache; moderators admitted to their streamer's auction`

### Task 2: Grants in the actor and `actorFor` in the batch

**Files:**
- Modify: `backend/internal/engine/actor.go` (fields, `activate`, `batch`), `backend/internal/engine/grants.go` (`GrantsChanged` notifies the actor), `backend/internal/engine/api.go` (`precheck`)
- Test: `backend/internal/engine/grants_test.go`

**Interfaces:**
- Consumes: `Grants`, `access`, `canRead`, metrics from Task 1.
- Produces:
  - actor fields `grants map[string]moderators.Grant`, `grantsDirty atomic.Bool`.
  - `func (a *actor) loadGrants(ctx context.Context) error` (counts `auc_grants_reloads_total`).
  - `func (a *actor) actorFor(userID string) (auction.Actor, bool)` — streamer → streamer actor; grant → moderator actor; else false.
  - `func (a *actor) onGrantsReloaded()` — a hook called after every successful reload; empty in this task, Task 3 prunes buckets and Task 4 drops subscriptions in it.

- [ ] **Step 1: Write the failing tests:**
  - `TestModeratorWithoutDeleteIsForbidden`: Helper moderator `lot.delete` on a lot the streamer added → error with `auction.CodeOf(err) == auction.CodeForbidden`; same moderator `lot.add` → ok.
  - `TestRevokeAppliesToTheMailbox`: `Options.Control = 1`. Block the actor with `a.query` running a func that waits on a channel; fill `ctl` with one no-op; submit a moderator's `lot.add` in a goroutine (it is admitted by the cache and waits in the mailbox); remove the grant from the fake and call `GrantsChanged` (must return immediately although `ctl` is full); release the actor. The command's error is `forbidden`.
  - `TestGrantsReloadFailureFailsTheBatch`: after the actor is live, set the fake's error and call `GrantsChanged`; the next moderator command returns `ErrUnavailable` and does not commit (seq unchanged); clearing the error and calling `GrantsChanged` again restores service.
  - `TestActivationLoadsGrants`: the fake returns an error during activation → `Submit` returns an error and no actor is registered.

- [ ] **Step 2: Run, expect FAIL.**

- [ ] **Step 3: Implement.** `activate` calls `loadGrants` after `a.load` (on error release the lease, like the settings load). With `Options.Grants == nil`, `grants` holds nothing and `actorFor` admits only the streamer. `GrantsChanged` finds the live actor whose `streamerID` matches (scan `e.actors` under `e.mu`), tries `a.ctl <- func(a){ reload }` without blocking, and on a full channel sets `a.grantsDirty`. The batch: after the existing `a.dirty` check, `if a.grantsDirty.Swap(false)` reload; on failure set it back and `fail(ErrUnavailable)`. For each envelope that is not system and not integration, set `env.actor, ok = a.actorFor(env.userID)`; not ok → `reply{err: ErrForbidden}` and `auc_forbidden_total{kind="command"}`, then continue (before the idempotency store, so the refusal is not cached as a result). A domain `CodeForbidden` from `DecideCommand` also counts `kind="command"`. `precheck` decides with the actor resolved in `Submit`.

- [ ] **Step 4: Run the engine package, expect PASS.**

- [ ] **Step 5: Commit** `M4-03 engine: the actor holds its streamer's grants and decides each command as its sender`

### Task 3: Per-user rate buckets with a moderators' ceiling

**Files:**
- Modify: `backend/internal/engine/actor.go` (`allow`, `allowDecision`, undo credits, `onGrantsReloaded`)
- Test: `backend/internal/engine/grants_test.go`

**Interfaces:**
- Consumes: `env.actor` from Task 2, `onGrantsReloaded`.
- Produces: `type buckets struct { heavy, undo, spin *rate.Limiter; undoCredits int }`; actor field `users map[string]*buckets` (created on first command of an admitted user) and `ceiling buckets` (3× burst, rate `rate.Every(X)*3`); `allow(env *envelope)` and `allowDecision(env *envelope, size int, needCredit bool, spent *int)` take the envelope instead of the type.

- [ ] **Step 1: Write the failing tests** (small sizes via Options, e.g. `HeavyBurst: 1`; the limiters run on wall-clock time, so use a long `HeavyEvery` where a refill must not happen and a short one, about 200 ms, with `waitUntil` where it must):
  - `TestModeratorBucketDoesNotSlowTheStreamer`: moderator spends the heavy bucket (`lots.clear` twice → second `rate_limited`); the streamer's `lots.clear` still succeeds.
  - `TestModeratorsShareTheCeiling`: `HeavyBurst: 1` → ceiling 3; four moderators each send one `lots.clear`: three succeed, the fourth is `rate_limited` although its own bucket was full; the streamer still succeeds afterwards.
  - `TestCeilingRefusalRefundsTheUserToken`: after the fourth moderator is refused by the ceiling, advance until the ceiling refills one token; that moderator's next `lots.clear` succeeds without waiting for their own bucket (their token was given back).
  - `TestUndoCreditsArePerUser`: credits earned by the streamer's heavy commands are not spent by a moderator's undo when the moderator's undo bucket is empty (moderator gets `rate_limited`).
  - `TestRevokedUserBucketsAreDropped`: after revoking a moderator who sent commands, `len(a.users)` (read through `a.query`) no longer has them.

- [ ] **Step 2: Run, expect FAIL.**

- [ ] **Step 3: Implement.** Keep the semantics of today's `allow`/`allowDecision` per user (heavy, undo with credit fallback, spin, large-event heavy token); for moderators also take the matching ceiling token with `Reserve`, and when the ceiling's reservation is not immediately OK, cancel both reservations and return the longer wait. The undo credit counter moves into the user's `buckets`, and the batch's `spentCredits`/`earnedCredits` refund and grant per user. `onGrantsReloaded` deletes `users` entries for user ids `actorFor` no longer admits.

- [ ] **Step 4: Run the engine package, including the existing M1-review rate-limit tests, expect PASS.**

- [ ] **Step 5: Commit** `M4-03 engine: rate buckets per user, with a ceiling for moderators`

### Task 4: Subscriptions know their user; revoked readers are dropped

**Files:**
- Modify: `backend/internal/engine/actor.go` (`subscription`, `subscribe`, `onGrantsReloaded`), `backend/internal/engine/api.go` (`Subscribe`)
- Test: `backend/internal/engine/grants_test.go`

**Interfaces:**
- Consumes: `canRead`, `actorFor`, `onGrantsReloaded`.
- Produces: `subscription{s, cancelled, userID string, audience audience}` with `type audience string` and `const audienceFull audience = "full"` (the only value until step 7).

- [ ] **Step 1: Write the failing tests** with the existing `sink`:
  - `TestRevokeDropsTheModeratorsSubscription`: a Cohost moderator subscribes; the streamer also subscribes. Revoke the moderator and `GrantsChanged`; the moderator's sink gets exactly the forbidden error frame (constraint above); a later streamer command reaches the streamer's sink and not the moderator's.
  - `TestLosingViewAmountsDropsTheSubscription`: change the moderator's grant to Moderator preset (no View amounts) and `GrantsChanged`: same error frame and drop.
  - `TestPermissionChangeKeepsReaders`: changing a Cohost moderator to Cohost minus `PermRollback` keeps the subscription (no error frame; the next frame arrives).

- [ ] **Step 2: Run, expect FAIL.**

- [ ] **Step 3: Implement.** `Subscribe` stores the resolved user and `audienceFull`. In `onGrantsReloaded`, for each subscription whose user `actorFor` refuses or whose actor fails `canRead`: enqueue the error frame, set `cancelled`, delete it from `a.subs`.

- [ ] **Step 4: Run the engine package, expect PASS.**

- [ ] **Step 5: Commit** `M4-03 engine: subscriptions record their user; revoked readers get forbidden and are dropped`

### Task 5: Wiring and the end-to-end test

**Files:**
- Modify: `backend/internal/app/app.go` (`engine.Options{Grants: a.moderators}`, `Notifier: eng`)
- Test: `backend/internal/app/moderators_e2e_test.go`

**Interfaces:**
- Consumes: `Options.Grants`, `Engine.GrantsChanged` (satisfies `moderators.Notifier`).

- [ ] **Step 1: Write the failing test** `TestModeratorPermissionsEndToEnd`: alice claims a handle, creates an auction and adds a lot over HTTP; invites with preset `helper`; bob accepts (as in `TestInviteEndToEnd`). Bob's `POST /api/v1/auctions/{id}/commands` with `lot.add` → 200; with `lot.delete` of alice's lot → 403 with code `forbidden`; `GET /api/v1/auctions/{id}` (state) → 403. Then `alice.app.moderators.Remove(ctx, aliceID, grantID)` and `alice.app.engine.GrantsChanged(aliceID)`; bob's next `lot.add` → 403. Alice's commands keep working throughout.

- [ ] **Step 2: Run, expect FAIL** (bob's `lot.add` is 403 before the wiring):
  `go test ./internal/app -run TestModeratorPermissionsEndToEnd -count=1`

- [ ] **Step 3: Wire it.** Replace `moderators.NopNotifier{}` (and its comment) with `eng`, and set `Grants: a.moderators` in `engine.Options`; `a.moderators` is built before the engine and the moderators handler after it.

- [ ] **Step 4: Run the full Go suite, vet and lint, expect PASS:**
  `go test ./... -count=1`, `go vet ./...`, and `make lint` from the repository root.

- [ ] **Step 5: Commit** `M4-03: engine grants wired into the app; e2e moderator without Delete gets 403`
