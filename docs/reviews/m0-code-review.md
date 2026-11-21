# M0 Code Review (`88db70b..HEAD`)

- **Date:** 2026-11-21
- **Scope:** All M0 changes since baseline (`88db70b..57f191c`, 10 commits, 112 files across backend, frontend, migrations, CI, Docker, Makefile, and docs)
- **Local checks at review time:** `go vet ./...`, `go test -race ./...`, `npm run lint:ci` (`oxlint` + `eslint`), `npm run type-check` (`vue-tsc`), and `npm run test:unit -- --run` (156/156 Vitest specs) all passed.

---

## Summary

| Severity | Count |
| --- | ---: |
| High | 13 |
| Medium | 22 |
| Low | 22 |
| Nits / Cleanups | 12 |

---

## High Severity

### Security & Auth

- [ ] **H1. Open redirect bypass in `SafeReturnTo` via `http.Redirect`'s `path.Clean`**
  - **Location:** [`backend/internal/auth/handlers.go:314-326`](../../backend/internal/auth/handlers.go#L314-L326) (used at lines 70, 136)
  - **Issue:** `SafeReturnTo` only rejects leading `//` and `/\`, allowing backslashes later in the path. Inputs such as `/./\evil.example` or `/a/../\evil.example` pass `SafeReturnTo` (Go's `url.Parse` accepts `\`), are sealed into `loginState.ReturnTo`, and are passed to `http.Redirect`. `http.Redirect` runs `path.Clean`, collapsing them to `Location: /\evil.example`, which browsers (WHATWG URL standard) resolve as `https://evil.example/`.
  - **Fix:** Reject any `\` anywhere (`strings.Contains(s, "\\")`), reject `u.User != nil || u.Opaque != ""`, and verify that `path.Clean(u.Path)` still starts with `/` and not `//`.

- [ ] **H2. Fail-open `sslmode=verify-full` guardrail in production config**
  - **Location:** [`backend/internal/config/config.go:182-184`](../../backend/internal/config/config.go#L182-L184)
  - **Issue:** `if u, err := url.Parse(c.DatabaseURL); err == nil && u.Query().Get("sslmode") != "verify-full"` skips validation whenever `url.Parse` fails (e.g. a libpq `key=value` DSN containing `%` in a password or an IPv6 literal `host=::1`, both accepted by `pgxpool.ParseConfig`). It also only inspects the first `sslmode` query parameter.
  - **Fix:** Fail closed on parse error, or parse with `pgxpool.ParseConfig` (discarding raw error text so passwords never leak) and require `TLSConfig != nil && !TLSConfig.InsecureSkipVerify && TLSConfig.ServerName != ""` with no unencrypted `Fallbacks`.

- [ ] **H3. WebSocket `Origin` check strips HTTPS scheme, allows empty `Origin` and same-host HTTP downgrade, and runs after auth/reservation**
  - **Location:** [`backend/internal/app/app.go:142-143`](../../backend/internal/app/app.go#L142-L143), [`backend/internal/app/app.go:315-323`](../../backend/internal/app/app.go#L315-L323), [`backend/internal/realtime/hub.go:145-175`](../../backend/internal/realtime/hub.go#L145-L175)
  - **Issue:**
    1. `originHosts` strips the scheme (`https://auc.example` → `auc.example`).
    2. `coder/websocket@v1.8.15`'s `authenticateOrigin` unconditionally allows empty `Origin` (`origin == ""`), allows any scheme when `strings.EqualFold(r.Host, u.Host)` (e.g. `http://auc.example` in prod), and uses `path.Match` globbing (breaking literal IPv6 origins like `http://[::1]:5173`).
    3. `Hub.ServeHTTP` runs `h.authn(r)` (session/DB lookup) and `h.reserve(ip)` before `Origin` is validated.
  - **Fix:** Replace `OriginPatterns` with `AllowedOrigins []string` in `realtime.Options`. Enforce `httpx.OriginAllowed(r.Header.Get("Origin"), h.opts.AllowedOrigins)` at the start of `Hub.ServeHTTP` (before `authn` and `reserve`), returning 403 via `httpx.WriteError`, and pass `InsecureSkipVerify: true` to `websocket.Accept`.

### Backend Correctness, Shutdown & Middleware

- [ ] **H4. `UpsertLogin` ignores `tx.Commit` errors and returns an uncommitted `userID`**
  - **Location:** [`backend/internal/auth/store.go:62-86`](../../backend/internal/auth/store.go#L62-L86)
  - **Issue:** `inserted = true` is set inside the `db.InTx` callback before `pgx.BeginFunc` calls `tx.Commit(ctx)`. Line 81 checks `if inserted` before checking `err`, silently returning `(newID, true, nil)` even if `tx.Commit` failed.
  - **Fix:** Drop `inserted` and check `if err == nil { return newID, true, nil }` before handling `errRaceLost`.

- [ ] **H5. `Hub.Drain` timeout path blocks sequentially inside `h.mu.RLock()` and fails to cancel stuck connections**
  - **Location:** [`backend/internal/realtime/hub.go:223-244`](../../backend/internal/realtime/hub.go#L223-L244)
  - **Issue:** On `case <-ctx.Done():`, `Drain` holds `h.mu.RLock()` and calls `c.ws.CloseNow()` sequentially for each connection. Because `go c.close(...)` already set `coder/websocket`'s `closing` flag, `CloseNow()` does not close the TCP socket immediately — it blocks in `waitGoroutines()` (up to 15 s *per connection*) while holding `h.mu.RLock()`, blocking `unregister()` (`h.mu.Lock()`). Meanwhile, `c.cancel()` is never called to abort active reads.
  - **Fix:** On `ctx.Done()`, call `c.cancel()` on every connection, copy the connection list, release `h.mu.RLock()`, and invoke `go c.ws.CloseNow()`.

- [ ] **H6. `Recover` runs outside `WithRequestID` and `AccessLog`, losing request IDs, 5xx metrics, and panic access logs**
  - **Location:** [`backend/internal/httpapi/router.go:115-121`](../../backend/internal/httpapi/router.go#L115-L121), [`backend/internal/httpapi/router.go:155-157`](../../backend/internal/httpapi/router.go#L155-L157), [`backend/internal/platform/httpx/httpx.go:116-133`](../../backend/internal/platform/httpx/httpx.go#L116-L133)
  - **Issue:** `httpx.Chain` places the first middleware outermost. Because `Recover` wraps `WithRequestID` and `AccessLog`, `RequestID(r.Context())` in `Recover` is always `""`, panics bypass `AccessLog` (never incrementing 5xx `auc_http_requests_total` or emitting an access log line), and no stack trace is recorded.
  - **Fix:** Place `Recover` inside `WithRequestID → RealIP → SecurityHeaders → sampledForPublic` (and inside `WithRequestID` on `NewInternalRouter`), and include `string(debug.Stack())` in the panic log.

### Auction Domain

- [ ] **H7. Authorization bypass: `AddLot` with `Amount > 0` skips `PermChangeAmounts`**
  - **Location:** [`backend/internal/auction/command.go:55`](../../backend/internal/auction/command.go#L55), [`backend/internal/auction/decide.go:30-32`](../../backend/internal/auction/decide.go#L30-L32), [`backend/internal/auction/decide.go:63-69`](../../backend/internal/auction/decide.go#L63-L69)
  - **Issue:** `AddLot.permission()` unconditionally returns `PermEditLots`, letting a Helper or Moderator without `PermChangeAmounts` inject arbitrary manual bids via `AddLot{Amount: >0}`. Because `eventPermission[EventBidPlaced]` requires `PermChangeAmounts`, that moderator is then blocked from undoing their own `AddLot`.
  - **Fix:** Return `PermEditLots | PermChangeAmounts` from `AddLot.permission()` when `c.Amount > 0`.

- [ ] **H8. Unchecked `int64` overflow in lot totals bypasses `invariants.Check` and bricks the wheel**
  - **Location:** [`backend/internal/auction/decide.go:58-69`](../../backend/internal/auction/decide.go#L58-L69), [`backend/internal/auction/decide.go:102-113`](../../backend/internal/auction/decide.go#L102-L113), [`backend/internal/auction/apply.go:86`](../../backend/internal/auction/apply.go#L86), [`backend/internal/auction/model.go:106-112`](../../backend/internal/auction/model.go#L106-L112), [`backend/internal/auction/invariants.go:34-36`](../../backend/internal/auction/invariants.go#L34-L36)
  - **Issue:** `lot.Total + c.Amount` can wrap `int64` to negative (e.g. `math.MaxInt64 + 1`). `Lot.Sum()` wraps identically, so `invariants.Check` (`l.Total != l.Sum()`) passes while `PickWinner` permanently rejects the negative weight.
  - **Fix:** Reject `amount > math.MaxInt64-lot.Total` in `decide.go` and `apply.go`, and check `b.Amount > 0`, `l.Total >= 0`, and overflow-free summation in `invariants.Check`.

- [ ] **H9. `RemoveBid` and `Invert(BidPlaced)` destroy paid bids instead of returning them to `Pending`**
  - **Location:** [`backend/internal/auction/decide.go:115-125`](../../backend/internal/auction/decide.go#L115-L125), [`backend/internal/auction/apply.go:89-102`](../../backend/internal/auction/apply.go#L89-L102), [`backend/internal/auction/undo.go:18-19`](../../backend/internal/auction/undo.go#L18-L19)
  - **Issue:** Unlike `DeleteLot`/`LotDeleted`, `RemoveBid`/`BidRemoved` deletes non-manual bids (`SourceTwitch`, etc.) unconditionally and decrements `BidCount`. Undoing a `BidPlaced` event for a paid bid permanently erases the viewer's bid, violating ADR-0004 ("paid bids are never lost").
  - **Fix:** For non-manual bids (`b.Source != SourceManual`), move the bid back into `a.Pending` without decrementing `a.BidCount` on `BidRemoved`, and remove it from `a.Pending` when restored by `placeBidAt`/`BidPlaced`.

### Frontend HTTP & WebSocket Clients

- [ ] **H10. WS client: In-flight events after `runResync` can trigger a resync loop**
  - **Location:** [`frontend/src/shared/api/ws.ts:447-455`](../../frontend/src/shared/api/ws.ts#L447-L455), [`frontend/src/shared/api/ws.ts:479-486`](../../frontend/src/shared/api/ws.ts#L479-L486)
  - **Issue:** `runResync` sets `sub.lastSeq = seq` and `sub.resyncing = false` immediately before sending `unsubscribe` + `subscribe(afterSeq: seq)`. Events from the *previous* subscription already in flight with `seq > snapshotSeq + 1` immediately fail `seq !== sub.lastSeq + 1` and re-trigger `startResync()`.
  - **Fix:** Set an `awaitingSubscribed = true` flag when restarting an existing subscription on an open socket; while set, ignore events with `seq > sub.lastSeq + 1` instead of resyncing, and clear on `MsgSubscribed`, contiguous `seq === sub.lastSeq + 1`, or socket close.

- [ ] **H11. WS client: `idleTimer` is not cleared on `4401`/`4403`, corrupting status to `'idle'` while `unauthorized = true`**
  - **Location:** [`frontend/src/shared/api/ws.ts:342-377`](../../frontend/src/shared/api/ws.ts#L342-L377), [`frontend/src/shared/api/ws.ts:521-529`](../../frontend/src/shared/api/ws.ts#L521-L529)
  - **Issue:** If the server closes with `4401` or `4403` during the `idleCloseMs` window after the last unsubscribe, `handleClose` returns early before `clearIdle()`. When `idleTimer` fires, it sets `status.value = 'idle'` while `unauthorized` stays `true`, causing future `subscribe()` calls to silently hang in `'idle'`.
  - **Fix:** Call `clearIdle()` unconditionally near the top of `handleClose()`.

- [ ] **H12. WS client: `probeSession()` races and stuck `'reconnecting'` status on unsubscribe**
  - **Location:** [`frontend/src/shared/api/ws.ts:401-412`](../../frontend/src/shared/api/ws.ts#L401-L412), [`frontend/src/shared/api/ws.ts:511-530`](../../frontend/src/shared/api/ws.ts#L511-L530)
  - **Issue:**
    1. Unsubscribing the last subscriber while `probeSession()` is in flight leaves `status.value === 'reconnecting'` permanently.
    2. A new `subscribe()` while `probeSession()` is in flight calls `connect()` without incrementing `generation`, letting the stale probe later overwrite timers or falsely trigger `goUnauthorized()`.
  - **Fix:** Track `probing: boolean` (guiding `ensureConnected()`), and on last unsubscribe bump `generation`, clear `probing`, and set `status.value = 'idle'` when `!socket && !unauthorized`.

- [ ] **H13. HTTP client: `2xx` non-JSON bodies resolve as `undefined as T`, and mid-stream read failures bypass `ApiError`**
  - **Location:** [`frontend/src/shared/api/http.ts:75-94`](../../frontend/src/shared/api/http.ts#L75-L94), [`frontend/src/shared/api/http.ts:115-125`](../../frontend/src/shared/api/http.ts#L115-L125)
  - **Issue:**
    1. `readJson()` catches `JSON.parse` errors and returns `undefined`. A `200 OK` HTML error/fallback page or truncated JSON silently resolves to `undefined as T` (setting `auth.me = undefined` while `status = 'authenticated'`).
    2. `response.text()` runs outside the `try/catch` wrapping `fetch()`, so mid-body network resets reject with raw `TypeError` instead of `ApiError(0, CodeNetwork, ...)`.
  - **Fix:** Wrap body reads in the same network/abort handling, and throw `ApiError(response.status, CodeInternal, ...)` for invalid non-empty `2xx` JSON while keeping lenient parsing for `toApiError`.

---

## Medium Severity

### Auth, Sessions, Migrations & DB

- [ ] **M1. Missing empty `sub` validation on OIDC ID tokens**
  - **Location:** [`backend/internal/auth/provider.go:142-158`](../../backend/internal/auth/provider.go#L142-L158), [`backend/internal/migrations/sql/00001_accounts.sql:15-16`](../../backend/internal/migrations/sql/00001_accounts.sql#L15-L16)
  - **Issue:** `go-oidc`'s `Verify` does not reject `Subject == ""`, and `user_logins.provider_user_id` allows `''`. An empty `sub` from any provider (especially once Kick/VK ID are added) would merge unrelated users onto one account.
  - **Fix:** Reject `idt.Subject == ""` (and validate `nonce != ""` with `subtle.ConstantTimeCompare`), and add `CHECK (provider <> '' AND provider_user_id <> '')` to `user_logins`.

- [ ] **M2. Session revocation race and silent re-extension of deleted sessions**
  - **Location:** [`backend/internal/auth/sessions.go:117-150`](../../backend/internal/auth/sessions.go#L117-L150), [`backend/internal/auth/store.go:185-188`](../../backend/internal/auth/store.go#L185-L188)
  - **Issue:** `touchSession` runs `UPDATE sessions SET ... WHERE token_hash = $1` without checking `AND expires_at > now()` or `tag.RowsAffected() == 0`, so a concurrently deleted session still gets a refreshed 30-day `Set-Cookie` and cache entry. Independently, an in-flight `lookupToken` DB query can write a just-revoked session back into `s.cache` after `Destroy`/`DestroyAll`.
  - **Fix:** Filter `WHERE token_hash = $1 AND expires_at > now()`, return `ErrNotFound` when `RowsAffected() == 0`, forget the cache entry on `ErrNotFound`, and guard cache writes with a monotonic revocation epoch.

- [ ] **M3. Duplicate/conflicting `Set-Cookie` headers and premature cookie clearing on `Callback`, `Logout`, and `LogoutAll`**
  - **Location:** [`backend/internal/auth/handlers.go:128-134`](../../backend/internal/auth/handlers.go#L128-L134), [`backend/internal/auth/handlers.go:163-188`](../../backend/internal/auth/handlers.go#L163-L188), [`backend/internal/auth/sessions.go:156-202`](../../backend/internal/auth/sessions.go#L156-L202), [`backend/internal/httpapi/router.go:96`](../../backend/internal/httpapi/router.go#L96)
  - **Issue:** `Attach` can slide-touch an old session right before `Callback`/`Logout`/`LogoutAll`; `Callback` emits both a clear-cookie and a new-cookie `Set-Cookie` for `__Host-auc_session` in one response (violating RFC 6265 §4.1.1); and `Destroy`/`DestroyAll` clear the browser cookie *before* deleting rows from Postgres (wiping the cookie even on DB 503).
  - **Fix:** Emit `clearCookie` only after DB deletion succeeds, revoke the prior session in `Callback` without emitting a clear-cookie header before `Create`, and skip sliding touch on auth lifecycle endpoints.

- [ ] **M4. DB failures silently converted to `401 Unauthorized` in `Sessions.Attach` and WS `authn`**
  - **Location:** [`backend/internal/auth/sessions.go:156-165`](../../backend/internal/auth/sessions.go#L156-L165), [`backend/internal/realtime/hub.go:145-149`](../../backend/internal/realtime/hub.go#L145-L149), [`backend/internal/app/app.go:137-140`](../../backend/internal/app/app.go#L137-L140)
  - **Issue:** Neither distinguishes `auth.ErrNotFound` from Postgres errors; transient DB outages log nothing and return `401`, forcing authenticated clients to log out.
  - **Fix:** Only treat `auth.ErrNotFound` as unauthenticated; log unexpected errors and return `503 Service Unavailable`.

- [ ] **M5. Concurrent `migrations.Up` races on River migrations**
  - **Location:** [`backend/internal/migrations/migrations.go:44-71`](../../backend/internal/migrations/migrations.go#L44-L71)
  - **Issue:** Goose releases its Postgres advisory lock when `p.Up(ctx)` returns; `rivermigrate.Migrator.Migrate` runs afterwards without an advisory lock, so simultaneous startups can race.
  - **Fix:** Hold a PostgreSQL session advisory lock on a pinned connection across `rivermigrate.Migrate` (or all of `Up`).

- [ ] **M6. `MIGRATE_ON_START` runs under the 5-second runtime `statement_timeout`**
  - **Location:** [`backend/internal/app/app.go:71-86`](../../backend/internal/app/app.go#L71-L86), [`backend/internal/platform/db/db.go:39-43`](../../backend/internal/platform/db/db.go#L39-L43)
  - **Issue:** Unlike `cmd/api migrate` (`StatementTimeout: 5 * time.Minute`), `app.New` runs `migrations.Up` on the runtime pool (`5s`). Any DDL migration or lock wait > 5 s fails startup with `SQLSTATE 57014`.
  - **Fix:** Use a short-lived migration pool with `StatementTimeout: 5 * time.Minute` when `MIGRATE_ON_START` is true.

- [ ] **M7. WebSocket revocation mismatch on account switch (`Callback`) and single-device `Logout`**
  - **Location:** [`backend/internal/auth/handlers.go:128-135`](../../backend/internal/auth/handlers.go#L128-L135), [`backend/internal/auth/handlers.go:163-174`](../../backend/internal/auth/handlers.go#L163-L174), [`backend/internal/app/app.go:153`](../../backend/internal/app/app.go#L153)
  - **Issue:** Logging in as user B while logged in as user A destroys A's session without closing A's open WebSockets. Conversely, single-device `Logout` invokes `OnLogout(u.ID)` → `hub.CloseUser`, terminating WebSockets on *all other* logged-in devices of that user with `4401`.
  - **Fix:** Close the previous user's sockets on account switch, and bind WS connections to their session token hash so `Logout` closes only that session's sockets while `LogoutAll` closes all sockets for `userID`.

### HTTP, Realtime, App & DTOs

- [ ] **M8. Unbounded goroutine spawn storm on slow WebSocket consumers**
  - **Location:** [`backend/internal/realtime/conn.go:33-39`](../../backend/internal/realtime/conn.go#L33-L39), [`backend/internal/realtime/conn.go:134-139`](../../backend/internal/realtime/conn.go#L134-L139)
  - **Issue:** Every `enqueue` call while `c.send` is full spawns a new `go c.close(...)` blocked inside `c.closeOnce.Do(...)` for up to 10 s.
  - **Fix:** Guard spawning with `closing atomic.Bool` (`if c.closing.CompareAndSwap(false, true) { go c.close(...) }`).

- [ ] **M9. WebSocket `MaxPerIP` IPv6 `/128` bypass and `MaxConns` TOCTOU race**
  - **Location:** [`backend/internal/realtime/hub.go:117`](../../backend/internal/realtime/hub.go#L117), [`backend/internal/realtime/hub.go:150-154`](../../backend/internal/realtime/hub.go#L150-L154), [`backend/internal/realtime/hub.go:251-290`](../../backend/internal/realtime/hub.go#L251-L290)
  - **Issue:** `perIP` keys by exact `/128` `netip.Addr` rather than `/64` `netip.Prefix` (allowing one IPv6 `/64` to exhaust `MaxConns`). `reserve()` checks `len(h.conns)` before `register()` populates it, so concurrent upgrade bursts exceed `MaxConns`. Also `hub.go:152` returns error code `"rate_limited"` on 503 instead of `"unavailable"`.
  - **Fix:** Key `perIP` by normalized `/32` or `/64` `netip.Prefix` (after `.Unmap()`), track `h.reserved int` for `MaxConns`, and return `"unavailable"` for 503.

- [ ] **M10. Rate limiter burst truncates to `0` for `RATE_*_PER_IP < 1/3` (or `< 1/2`), blocking all traffic**
  - **Location:** [`backend/internal/app/app.go:156-157`](../../backend/internal/app/app.go#L156-L157), [`backend/internal/platform/httpx/ratelimit.go:36-42`](../../backend/internal/platform/httpx/ratelimit.go#L36-L42)
  - **Issue:** `config.Load` permits any positive float; e.g. `0.2 * 3` truncates to `0`, making `rate.NewLimiter(rps, 0)` reject every request.
  - **Fix:** Clamp `burst = max(1, burst)` in `httpx.NewIPLimiter` and use `max(1, int(math.Ceil(...)))` in `app.go`.

- [ ] **M11. Unrate-limited, unsampled log-flooding DoS on unmatched 404 routes**
  - **Location:** [`backend/internal/httpapi/router.go:46-122`](../../backend/internal/httpapi/router.go#L46-L122), [`backend/internal/platform/httpx/accesslog.go:45-63`](../../backend/internal/platform/httpx/accesslog.go#L45-L63)
  - **Issue:** Unmatched routes bypass rate limiting and sampling (`status >= 400`), and `AccessLog` logs the full `r.URL.Path` (up to 64 KiB) verbatim whenever segments are under 24 chars.
  - **Fix:** Log a fixed placeholder (e.g. `r.Method + " <unmatched>"`) or truncate unmatched paths after redaction, and apply a fallback rate limiter to unmatched routes.

- [ ] **M12. `IPLimiter` `maxKeys` flood pins table and locks out legitimate new users**
  - **Location:** [`backend/internal/platform/httpx/ratelimit.go:45-93`](../../backend/internal/platform/httpx/ratelimit.go#L45-L93)
  - **Issue:** At `len(l.buckets) >= maxKeys` (200k), `Allow` rejects all new IPs without on-demand eviction until the 1-min ticker evicts entries idle for > 3 min. ~1,100 req/s rotating across 200k IPs/IPv6 `/64`s keeps all new users locked out indefinitely.
  - **Fix:** Evict a bounded sample of idle/oldest entries on demand at capacity (or use a bounded LRU/clock cache). Also move `r.CancelAt(now)` inside `l.mu` to avoid transient over-inflated `Retry-After` under concurrent requests from one IP.

- [ ] **M13. Partial startup failure in `App.Serve` leaks bound listeners; `Drain` lacks forced fallback on expired `ctx`**
  - **Location:** [`backend/internal/app/app.go:200-221`](../../backend/internal/app/app.go#L200-L221), [`backend/internal/app/app.go:270-297`](../../backend/internal/app/app.go#L270-L297)
  - **Issue:** If a later listener or `worker.Start` fails, `closeAll()` closes the DB pool without closing already-started HTTP servers. In `Drain`, if `ctx` expires during `websockets` or soft worker stop, `worker.StopAndCancel(ctx)` and `s.srv.Shutdown(ctx)` return immediately without stopping workers or closing listeners before `pool.Close()`.
  - **Fix:** Close bound servers in `closeAll()` (and on `Shutdown` error), and give `worker.StopAndCancel` a short fresh grace timeout if `ctx` is already expired.

- [ ] **M14. `httpx.DecodeJSON` accepts trailing `}`/`]`; WS `readLoop` ignores trailing JSON; `MaxBytesError` maps to 400**
  - **Location:** [`backend/internal/platform/httpx/httpx.go:226-236`](../../backend/internal/platform/httpx/httpx.go#L226-L236), [`backend/internal/realtime/conn.go:83-89`](../../backend/internal/realtime/conn.go#L83-L89)
  - **Issue:** `dec.More()` returns `false` before `}` or `]`, so `{"handle":"abc"}}` succeeds; `conn.go` skips trailing checks entirely; `*http.MaxBytesError` is mapped to `400` instead of `413` by callers like `ClaimHandle`.
  - **Fix:** Check `if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF)` in both places and map `*http.MaxBytesError` to HTTP 413.

- [ ] **M15. Nil pointer dereference and domain pointer aliasing in DTO builders**
  - **Location:** [`backend/internal/httpapi/dto/build.go:37`](../../backend/internal/httpapi/dto/build.go#L37), [`backend/internal/httpapi/dto/build.go:50`](../../backend/internal/httpapi/dto/build.go#L50), [`backend/internal/httpapi/dto/build.go:62`](../../backend/internal/httpapi/dto/build.go#L62), [`backend/internal/httpapi/dto/build.go:85`](../../backend/internal/httpapi/dto/build.go#L85)
  - **Issue:** `NewBid` and `NewPublicLot` (with `ShowNicknames: true`) panic if `v.Names == nil`. `NewLot` and `NewBid` copy `LockedPercent` and `OriginalAmount` pointers directly from domain state instead of cloning values.
  - **Fix:** Guard `v.Names == nil` (defaulting to `Anonymous`) and deep-copy `*LockedPercent` / `*OriginalAmount`.

### Auction Domain

- [ ] **M16. `WheelTotal` silently overflows `uint64` and skips negative weights; `PickWinner` breaks `CodeOf`**
  - **Location:** [`backend/internal/auction/wheel.go:12-49`](../../backend/internal/auction/wheel.go#L12-L49)
  - **Issue:** `WheelTotal` silently skips negative weights and wraps `uint64`, diverging from `PickWinner`; `PickWinner` returns plain `errors.New` instead of `errorf(CodeInvalid, ...)`.
  - **Fix:** Have `WheelTotal(weights []int64) (uint64, error)` share validation with `PickWinner` and return `errorf(CodeInvalid, ...)`.

- [ ] **M17. `DecideUndo` checks `StatusLive` too late**
  - **Location:** [`backend/internal/auction/undo.go:59-108`](../../backend/internal/auction/undo.go#L59-L108)
  - **Issue:** Calling `DecideUndo` on an ended auction with dependents returns `*DependentsError` instead of failing immediately with `CodeEnded`.
  - **Fix:** Guard `if s.Status != StatusLive` at entry to `DecideUndo`.

- [ ] **M18. `New()` leaves `Timer.State == ""` and `Clone()` breaks `DeepEqual` on a fresh auction**
  - **Location:** [`backend/internal/auction/model.go:61-80`](../../backend/internal/auction/model.go#L61-L80), [`backend/internal/auction/model.go:154-162`](../../backend/internal/auction/model.go#L154-L162)
  - **Issue:** `New` leaves `Timer.State == ""` (not `TimerStopped`) and `Lots: nil`, whereas `Clone()` allocates `Lots: []Lot{}` (breaking `reflect.DeepEqual(a, a.Clone())` and flipping JSON `null` to `[]`).
  - **Fix:** Initialize `Timer: Timer{State: TimerStopped}, Lots: []Lot{}, Pending: []Bid{}` in `New`.

- [ ] **M19. `ApplyInPlace` skips bid ID uniqueness; `LotRestored` silently inflates `BidCount` if a paid bid is missing from `Pending`**
  - **Location:** [`backend/internal/auction/apply.go:24-88`](../../backend/internal/auction/apply.go#L24-L88), [`backend/internal/auction/decide.go:150-152`](../../backend/internal/auction/decide.go#L150-L152)
  - **Issue:** Neither `ApplyInPlace` nor `placeBidAt` checks bid ID uniqueness across all lots and `Pending`. `LotRestored` falls back to `a.BidCount++` when a non-manual bid is missing from `Pending`, doesn't normalize `nil` `lot.Bids`, and doesn't guard `NextLotNumber`.
  - **Fix:** Add a `hasBid(id)` check across all lots and `Pending`, return `CodeConflict` if a paid bid is missing from `Pending` in `LotRestored`, and normalize `lot.Bids` + `NextLotNumber`.

### Frontend Auth, Router & Views

- [ ] **M20. WS client: `goUnauthorized()` does not pause active `resyncTimer`s, and no client-side liveness detection exists**
  - **Location:** [`frontend/src/shared/api/ws.ts:342-347`](../../frontend/src/shared/api/ws.ts#L342-L347), [`frontend/src/shared/api/ws.ts:418-420`](../../frontend/src/shared/api/ws.ts#L418-L420), [`frontend/src/shared/api/ws.ts:464-486`](../../frontend/src/shared/api/ws.ts#L464-L486)
  - **Issue:** Active `onResync` retry timers keep polling after `4401`; also `heartbeatMs` is unused and `offline`/`visibilitychange` are not handled, leaving half-open sockets stuck in `'open'`.
  - **Fix:** Clear `sub.resyncTimer` in `goUnauthorized()`, stop rescheduling while `unauthorized`, restart pending resyncs in `reconnect()`, and add liveness/offline handling before M1.

- [ ] **M21. Router guard triggers duplicate `GET /api/v1/me` when API is unreachable; auth store `loadError` / `fetchMe` races**
  - **Location:** [`frontend/src/router/guards.ts:44-55`](../../frontend/src/router/guards.ts#L44-L55), [`frontend/src/features/auth/store.ts:28-114`](../../frontend/src/features/auth/store.ts#L28-L114)
  - **Issue:**
    - Unreachable protected navigation fails `ensureLoaded()` (`status` stays `'idle'`), redirects to `/login` (`guestOnly: true`), which immediately calls `ensureLoaded()` a second time.
    - `setAnonymous()` and `claimHandle()` do not clear `loadError.value = null`, so `/login` can falsely show the unreachable banner after logout.
    - An in-flight `fetchMe()` can resolve after `logout()`/`claimHandle()` and overwrite store state; calling `fetchMe()` while authenticated briefly flips `isAuthenticated` to `false`.
  - **Fix:** Short-circuit `guestOnly` in `authGuard` when `auth.loadError !== null`; clear `loadError` and increment a monotonic epoch in `setAnonymous()` and `claimHandle()`.

- [ ] **M22. `HandleOnboardingView` and `LoginView` edge-case state bugs**
  - **Location:** [`frontend/src/features/auth/views/HandleOnboardingView.vue:53-100`](../../frontend/src/features/auth/views/HandleOnboardingView.vue#L53-L100), [`frontend/src/features/auth/views/LoginView.vue:45-49`](../../frontend/src/features/auth/views/LoginView.vue#L45-L49)
  - **Issue:**
    - In `HandleOnboardingView`, `CodeHasHandle` swallows `fetchMe()` errors and bounces right back to `/onboarding/handle` with no error shown.
    - `<AInput>` stays editable while `submitting` is `true`, so a stale `409 handle_taken` marks the newly typed handle unavailable.
    - In `LoginView`, `redirecting` remains `true` if the user navigates Back from Twitch via bfcache, leaving the login button unclickable.
  - **Fix:** Surface `fetchMe()` errors on `CodeHasHandle`, disable `<AInput>` while `submitting` and guard `handle.value === value` before `markUnavailable`, and reset `redirecting.value = false` on window `pageshow`.

---

## Low Severity

### Infra, CI & Tooling

- [ ] **L1. `Makefile` `make dev` trap recursion risk & `-include .env` secret parsing** — [`Makefile:3-4`](../../Makefile#L3-L4), [`Makefile:17-21`](../../Makefile#L17-L21)
  - `trap 'kill 0' INT TERM` under `/bin/sh` (`dash`) sends `SIGTERM` to the shell itself while `TERM` is still trapped to `kill 0`. Use `trap 'trap - INT TERM; kill 0; wait' INT TERM`. Note also that `-include .env` evaluates `$` and `#` inside secret values.
- [ ] **L2. CI vs `security.md` drift** — [`.github/workflows/ci.yml:39-95`](../../.github/workflows/ci.yml#L39-L95) vs [`docs/architecture/security.md:168-169`](../../docs/architecture/security.md#L168-L169)
  - GitHub Actions are pinned by major tag (`@v7`/`@v4`) rather than commit SHA, and `npm audit` is not yet included in the `frontend` CI job.

### Backend (Auth, DB, Config, HTTP, Realtime, Jobs, CLI)

- [ ] **L3. CDN cache-busting amplification & reserved-handle DB hit on `PublicStreamer`** — [`backend/internal/auth/handlers.go:271-290`](../../backend/internal/auth/handlers.go#L271-L290)
  - `NormalizeHandle` strips arbitrary leading/trailing whitespace and case, allowing cache-busting URL variants to bypass Cloudflare; line 273 checks `== HandleInvalid` instead of `!= HandleOK`, sending reserved handles (`admin`, etc.) to Postgres.
- [ ] **L4. `OIDCProvider.discover` holds a mutex across 10 s of network I/O** — [`backend/internal/auth/provider.go:70-89`](../../backend/internal/auth/provider.go#L70-L89)
  - Concurrent callers block on `p.mu.Lock()` and ignore their own `ctx.Done()`. Use `singleflight.Group` or unlock around discovery.
- [ ] **L5. `loginStateAAD` does not bind the provider name** — [`backend/internal/auth/handlers.go:35`](../../backend/internal/auth/handlers.go#L35)
  - Include `h.Provider.Name()` in the AAD (`auc/login-state/v1:<provider>`) to prevent future IdP mix-up when Kick/VK ID are added.
- [ ] **L6. `Callback` does not reject empty `code` before calling `Provider.Exchange`** — [`backend/internal/auth/handlers.go:116`](../../backend/internal/auth/handlers.go#L116)
  - Validate `code != ""` before making an outbound token exchange request.
- [ ] **L7. `bid_texts` lacks an index on `streamer_id` and cross-tenant FK integrity** — [`backend/internal/migrations/sql/00002_participants.sql:7-31`](../../backend/internal/migrations/sql/00002_participants.sql#L7-L31)
  - Add `UNIQUE (streamer_id, id)` on `participants`, a composite FK `(streamer_id, participant_id)` on `bid_texts`, and an index on `bid_texts (streamer_id)`.
- [ ] **L8. Config validation edge cases** — [`backend/internal/config/config.go:116-117`](../../backend/internal/config/config.go#L116-L117), [`backend/internal/config/config.go:150-156`](../../backend/internal/config/config.go#L150-L156), [`backend/internal/config/config.go:225-240`](../../backend/internal/config/config.go#L225-L240)
  - Validate `WSMaxConns > 0`, `WSMaxPerIP > 0`, `http`/`https` + empty `RawQuery`/`Fragment`/`User` on `PUBLIC_BASE_URL`, and reject `ALLOWED_ORIGINS` parsing to 0 origins (e.g. `","`).
- [ ] **L9. Sub-millisecond `Options.StatementTimeout` silently disables Postgres `statement_timeout`** — [`backend/internal/platform/db/db.go:39-43`](../../backend/internal/platform/db/db.go#L39-L43)
  - `timeout.Milliseconds()` truncates positive values `< 1ms` to `0` (disabling timeouts in Postgres); reject negative values and clamp sub-ms positive durations to `1ms`.
- [ ] **L10. `NewInternalRouter` lacks access logging, metrics, and body limit; external `/internal/...` 404s pollute `"internal"` metrics** — [`backend/internal/httpapi/router.go:152-169`](../../backend/internal/httpapi/router.go#L152-L169), [`backend/internal/platform/obs/metrics.go:100-101`](../../backend/internal/platform/obs/metrics.go#L100-L101)
- [ ] **L11. WS `handle` reflects oversized `auctionId` (up to 16 KiB) in error frames; `Hub.Publish` panics on malformed `json.RawMessage`** — [`backend/internal/realtime/conn.go:97-99`](../../backend/internal/realtime/conn.go#L97-L99), [`backend/internal/realtime/hub.go:200-201`](../../backend/internal/realtime/hub.go#L200-L201)
- [ ] **L12. `AccessLog` invokes `OnDone` before `rec.hijacked` override; `Hijack` does not unwrap** — [`backend/internal/platform/httpx/accesslog.go:38-44`](../../backend/internal/platform/httpx/accesslog.go#L38-L44), [`backend/internal/platform/httpx/accesslog.go:97-104`](../../backend/internal/platform/httpx/accesslog.go#L97-L104)
- [ ] **L13. `cmd/api` CLI ergonomics & missing audit log on `admin grant`** — [`backend/cmd/api/main.go:61-132`](../../backend/cmd/api/main.go#L61-L132)
  - Validate `cmd` before `config.Load()`, send CLI subcommand logs to `os.Stderr`, wire `signal.NotifyContext` for `migrate`/`admin`, and emit a structured audit log on `admin grant`.
- [ ] **L14. River `MaxWorkers: 10` equals default `DB_MAX_CONNS: 10`** — [`backend/internal/jobs/jobs.go:55-63`](../../backend/internal/jobs/jobs.go#L55-L63)
  - Risks DB pool starvation in all-roles mode; bound `MaxWorkers` below `DBMaxConns` and add `UniqueOpts` to `SessionCleanupArgs`.

### Auction Domain

- [ ] **L15. Transient `MaxBids` limit failure during multi-event `DecideUndo` batches** — [`backend/internal/auction/undo.go:97-117`](../../backend/internal/auction/undo.go#L97-L117)
  - Enforcing `MaxBids` on every intermediate inverse step fails batches whose net `BidCount` delta is `0` when currently at the cap; check `scratch.BidCount <= maxBids` once after applying the batch.
- [ ] **L16. Static `eventPermission[EventBidPlaced]` hardcodes `PermChangeAmounts`** — [`backend/internal/auction/command.go:65-72`](../../backend/internal/auction/command.go#L65-L72)
  - Replace with `undoPermission(e Event)` so viewer-bid placements (`Source != SourceManual`) use `PermPlaceBids`.
- [ ] **L17. Pointer aliasing in `placeBidAt` between `BidRemoved` and `BidPlaced` events** — [`backend/internal/auction/decide.go:157`](../../backend/internal/auction/decide.go#L157)
  - Deep-clone `c.Bid` (sharing a `cloneBid` helper across `decide.go` and `apply.go`).
- [ ] **L18. Defensive validation gaps in `Decide`, `DecideUndo`, and `Event.UnmarshalJSON`** — [`backend/internal/auction/decide.go:30`](../../backend/internal/auction/decide.go#L30), [`backend/internal/auction/event.go:57`](../../backend/internal/auction/event.go#L57), [`backend/internal/auction/event.go:192-197`](../../backend/internal/auction/event.go#L192-L197)
  - Guard `cmd == nil` and `e.Payload == nil`; reject `raw.V < 1` and `"payload": null` in `Event.UnmarshalJSON`; validate `log` ordering/tail coverage in `DecideUndo`.

### Frontend

- [ ] **L19. WS client: `1012` `reconnectInMs` uncapped and `onOnline` doesn't reset backoff `attempt`** — [`frontend/src/shared/api/ws.ts:171-179`](../../frontend/src/shared/api/ws.ts#L171-L179), [`frontend/src/shared/api/ws.ts:285-289`](../../frontend/src/shared/api/ws.ts#L285-L289)
  - Clamp `hinted` to `Math.min(ms, backoff.maxMs)` (avoiding 32-bit `setTimeout` overflow) and reset `attempt = 0` in `onOnline()`.
- [ ] **L20. HTTP client: custom `AbortController.abort(reason)` misclassified as `CodeNetwork`; `Retry-After: 0` / `Infinity` handling** — [`frontend/src/shared/api/http.ts:60`](../../frontend/src/shared/api/http.ts#L60), [`frontend/src/shared/api/http.ts:119`](../../frontend/src/shared/api/http.ts#L119), [`frontend/src/shared/i18n/apiErrorMessage.ts:12-15`](../../frontend/src/shared/i18n/apiErrorMessage.ts#L12-L15)
  - Rethrow when `options.signal?.aborted` (excluding `TimeoutError`), check `Number.isFinite(n)` in `parseRetryAfter`, and require `retryAfter > 0` before rendering `"Try again in N s."`.
- [ ] **L21. Router `afterAuth()` misses `/login#...`, `/login/`, and `/onboarding/handle`** — [`frontend/src/router/guards.ts:24-27`](../../frontend/src/router/guards.ts#L24-L27), [`frontend/src/router/guards.ts:59-61`](../../frontend/src/router/guards.ts#L59-L61)
  - Parse pathname with `new URL(target, 'http://return-to.invalid').pathname` and fall back to `'/'` for `/login`, `/login/`, and `/onboarding/handle`.
- [ ] **L22. Minor UX/i18n bugs in auth/home views**
  - [`useHandleAvailability.ts:77-83`](../../frontend/src/features/auth/useHandleAvailability.ts#L77-L83): shows/announces `"Checking…"` for 1–2 char handles even though no request will run.
  - [`HomeView.vue:29`](../../frontend/src/features/home/HomeView.vue#L29): logout error toast repeats `"Try again."` / `"Попробуйте ещё раз."` twice.
  - [`HandleOnboardingView.vue:101`](../../frontend/src/features/auth/views/HandleOnboardingView.vue#L101): checks `error.code === CodeUnauthorized` while `store.ts:10` checks `error.status === 401`.

---

## Nits & Minor Cleanups

- [`backend/internal/auth/sessions.go:213`](../../backend/internal/auth/sessions.go#L213): `setCookie` uses `time.Until(expires)` instead of `expires.Sub(s.now())`, bypassing the injectable clock.
- [`backend/internal/auth/handlers.go:178,192,240`](../../backend/internal/auth/handlers.go#L178): `LogoutAll`, `Me`, and `ClaimHandle` ignore `ok` from `UserFrom`.
- [`backend/internal/auth/store.go:214`](../../backend/internal/auth/store.go#L214): `GrantAdmin` checks `who[0] == '@'` before `strings.TrimSpace(who)`.
- [`backend/internal/auth/provider.go:153`](../../backend/internal/auth/provider.go#L153): consider capping `DisplayName` length (e.g. 64 chars) before storing in `user_logins`.
- [`backend/internal/auth/authtest/fakeoidc.go:97-101`](../../backend/internal/auth/authtest/fakeoidc.go#L97-L101): `LastAuthorizeQuery` returns the internal `url.Values` map without cloning.
- [`backend/internal/httpapi/router.go:51-68`](../../backend/internal/httpapi/router.go#L51-L68): `/healthz` exposes `Instance` (defaults to `os.Hostname()`) and neither `/healthz` nor `/readyz` sets `Cache-Control: no-store`.
- [`backend/internal/platform/obs/metrics.go:60-62`](../../backend/internal/platform/obs/metrics.go#L60-L62): `Metrics.Handler()` panics with duplicate collector registration if called more than once.
- [`backend/internal/platform/httpx/httpx.go:66-72`](../../backend/internal/platform/httpx/httpx.go#L66-L72) & [`ratelimit.go:95-105`](../../backend/internal/platform/httpx/ratelimit.go#L95-L105): call `ip.Unmap()` defensively in `TruncateIP`/`limitKey`, and guard against comma-separated `X-Forwarded-For` in `CLIENT_IP_HEADER`.
- [`backend/internal/auction/decide.go:61-68`](../../backend/internal/auction/decide.go#L61-L68): `AddLot.LotType` is unvalidated; `AddLot` calls `ctx.NewID()` before validating `manualBid`.
- [`frontend/src/features/auth/handle.ts:4-11`](../../frontend/src/features/auth/handle.ts#L4-L11) & [`en.ts:71`](../../frontend/src/shared/i18n/messages/en.ts#L71): unused exports `HANDLE_PATTERN`/`normalizeHandle` and unused i18n key `home.handleLabel`.
- [`frontend/src/features/auth/views/HandleOnboardingView.vue:32-37`](../../frontend/src/features/auth/views/HandleOnboardingView.vue#L32-L37): replacing `'f'` with `'F'` in `'foo'` is a reactivity no-op (`Object.is`), leaving `'Foo'` displayed in the input until the next edit.
- [`frontend/src/shared/lib/returnTo.ts:2`](../../frontend/src/shared/lib/returnTo.ts#L2): frontend allows 2048 chars while backend `SafeReturnTo` rejects > 512 bytes; also wire `getRealtimeClient().close()` / `onUnauthorized` into the auth store before M1 adds board subscriptions.

---

## Test Gaps & Weak Assertions

### Weak Assertions
- [`backend/internal/auth/auth_test.go:138`](../../backend/internal/auth/auth_test.go#L138): `_ = store.pool.QueryRow(...).Scan(&stored)` ignores scan errors (assert `err == nil` and `bytes.Equal(stored, hashToken(cookie.Value))`).
- [`backend/internal/httpapi/dto/auction_test.go:45`](../../backend/internal/httpapi/dto/auction_test.go#L45): asserts absence of `"500` (with leading quote), which does not match numeric JSON `500`.
- [`backend/internal/realtime/hub_test.go:72,176`](../../backend/internal/realtime/hub_test.go#L72): `f.dial` omits `Origin` (masking empty-origin acceptance); line 176 uses `time.Sleep(50ms)` instead of polling.
- [`frontend/src/router/__tests__/guards.spec.ts:54-59`](../../frontend/src/router/__tests__/guards.spec.ts#L54-L59): test title claims `/login` skips the API, but `expect(api.fn).not.toHaveBeenCalled()` runs before navigating to `/login`.

### Missing High-Value Tests
- **Auth / Config / Migrations:** `LogoutAll` / `DestroyAll`; OIDC nonce mismatch, expired/tampered login cookie, PKCE failure, empty `sub`; session fixation on `Callback` + single `Set-Cookie`; `ClaimHandle` 409 `handle_taken`; `Secure: true` cookies; `SafeReturnTo` with `/./\evil.example`; `GrantAdmin` by UUID; prod config refusals (`TWITCH_ISSUER`, non-HTTPS `ALLOWED_ORIGINS`, non-URL `DATABASE_URL`); concurrent `migrations.Up` and `00002_participants.sql` constraints.
- **HTTP / Realtime / App:** `Hub.Drain(ctx)` timeout with unresponsive client; `MaxConns` concurrent cap and IPv6 `/64` grouping; `Origin` scheme mismatch and `Origin: null`; `Recover` + `WithRequestID` + `AccessLog` integration; `DecodeJSON` trailing `}`/`]`; `RateLimit` 429 + `Retry-After` and `maxKeys`; `NewInternalRouter` auth; `/readyz` 503 during drain/DB outage; `dto` `Names == nil`.
- **Auction Domain:** JSON round-trip for populated `LotDeleted`/`LotRestored`, `Position: &0`, `OriginalAmount`/`Enrichment`; paid bids (`SourceTwitch`) in undo and property tests; `int64` overflow protection; `AddLot{Amount: >0}` without `PermChangeAmounts`.
- **Frontend:** `ws.spec.ts` tests for last-unsubscribe during `probeSession()`, `subscribe()` racing `probeSession()`, `4401`/`4403` during `idleCloseMs`, `4401` during `resyncTimer`, and in-flight events after `runResync`; `http.spec.ts` `200 OK` non-JSON and mid-stream read errors; `guards.spec.ts` 503 call-count assertion; `store.spec.ts` `fetchMe` races and `loadError` reset; `HandleOnboardingView.spec.ts` stale availability responses and edit-while-submitting; `apiErrorMessage.ts` unit tests.

---

## What Is Done Well

- **Crypto (`internal/platform/crypto`):** Versioned AES-256-GCM keyring with fresh 96-bit `crypto/rand` nonces, length-prefixed AAD binding header + caller context, generic `ErrDecrypt`, rotation (`NeedsRotation`), secret-safe errors, and fuzz/tampering tests.
- **No-email privacy invariant (ADR-0011):** Minimal `openid` scope, no email columns anywhere, and automated DB + log scans asserting zero email leakage (`migrations_test.go`, `app_test.go`).
- **Session & DB hygiene:** 256-bit opaque tokens stored strictly as 32-byte SHA-256 hashes with DB `CHECK`, no IPs in `sessions`, `__Host-` + `HttpOnly` + `SameSite=Lax` + `SameOrigin` CSRF middleware, password-safe `db.Open` errors, and isolated disposable DBs in `dbtest`.
- **Pure auction domain & exact wheel math:** Zero external imports, pure `Decide`/`Apply`/`Invert`, no personal data in events/snapshots, and exact integer ticket ranges in `PickWinner`.
- **Clean HTTP/DTO/observability boundaries:** Separate `dto` package with `tygo` CI drift checks, strict route-group middleware separation, bounded Prometheus label cardinality, and dedicated WS server-timeout regression test (`TestSurvivesServerTimeouts`).
- **Frontend discipline:** Strict `MessageSchema` parity (`en`/`ru`), solid client-side CSRF and `returnTo` sanitization, accessible landmarks/live regions, and dependency-injected unit tests.
