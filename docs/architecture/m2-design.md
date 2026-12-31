# M2 "Wheel" — binding design

Status: binding for M2 · Date: 2026-11-21 · Stories: `ROADMAP.md` §M2 (M2-01…M2-05)
Builds on: [`m1-design.md`](m1-design.md) incl. §12 (what M1 actually shipped), ADR-0003/0004/0005/0010,
`SPEC.md` "Wheel". Revised ADRs: 0004, 0005, 0010 ("Revised 2026-11-21 (M2)" notes).

Three engineers build against this document in parallel. A shape listed here changes only with this
file in the same PR. Product questions are in §11.

**Contents:** 1 Scope · 2 Domain · 3 Migration `00005` · 4 Engine · 5 Own wheel list · 6 HTTP ·
7 Realtime and DTOs · 8 Frontend · 9 Work split · 10 Tests and QA · 11 Open points

---

## 1. Scope

| In M2 | Deferred |
| --- | --- |
| Normal wheel on the live auction, weights = lot effective amounts | Dropout, Battle Royale (M7) |
| Server-drawn ticket (`crypto/rand`), recorded in `WheelSpun`; every tab plays the same spin, incl. tabs that join mid-spin | Verifiable random / random.org (M7-03) |
| Re-spin; confirm the latest current spin → auction ends, method `wheel`, chance recorded | Remove a lot *from the auction wheel only* with its points returned to the others (M7, with dropout) — in M2 use "Copy lots to own list" and remove it there |
| Own wheel list (one per streamer, persisted 30 days): paste/file `name,amount`, copy auction lots, spin, "Add to auction" | Several named own lists; saving wheel results to history |
| Spin settings: duration fixed/random, dividing, centre image (built-in or https URL) | Uploads, emotes (M3), "spicy final", nesting, reverse spin |
| Winner facts: chance, chance of any lot at or below the winner | Public display of spins (M5) |

Rules carried over: R1–R5 of M1 (§1 there). New rules:

- **W1** The domain never reads a random source. `DecideContext.Random` is injected (crypto in
  production, seeded in tests), like `NewID`. The drawn ticket and duration are stored in the event.
- **W2** A spin never changes lots, bids or the timer.
- **W3** Clients never pick winners or durations; they animate exactly what the server sent.

---

## 2. Domain (`internal/auction`, engineer A)

### 2.1 Types

```go
// wheel.go (pure; existing PickWinner/WheelTotal kept)
const (
    SpinLeadMs        = 500                 // start = decide time + lead, so all tabs start together
    MinSpinMs         = 1_000
    MaxSpinMs         = 60_000
    MaxDividing       = 8                   // 1 = off
    DivideMinShareBP  = 1_000               // a slot is divided only if its share ≥ 10 %
    MaxWheelTotal     = 1<<53 - 1           // exact in a JS number
    MaxWheelItems     = DefaultMaxLots      // own list size (2,000)
)

type WheelSlot struct {
    Key    string `json:"key"`            // lot id (auction wheel) or "" (own list)
    Name   string `json:"name,omitempty"` // own list only; the auction wheel shows current lot names
    Weight int64  `json:"weight"`         // > 0
}

type Spin struct {
    ID          string      `json:"id"`          // NewID
    Seq         int64       `json:"seq,omitempty"` // auction wheel: seq of its WheelSpun (set by Apply)
    Slots       []WheelSlot `json:"slots"`
    Total       int64       `json:"total"`       // Σ weights ≤ MaxWheelTotal
    Ticket      int64       `json:"ticket"`      // uniform in [0, Total)
    WinnerIndex int         `json:"winnerIndex"` // PickWinner(weights, ticket)
    AtOrBelow   int64       `json:"atOrBelow"`   // Σ weights of slots with weight ≤ winner's
    Dividing    int         `json:"dividing"`    // 1..8, from the rules at spin time
    PrevStopPos int64       `json:"prevStopPos"` // rest position of the previous spin on this wheel
    PrevTotal   int64       `json:"prevTotal"`   // 0 = no previous spin (rest angle 0)
    StartAt     time.Time   `json:"startAt"`     // decide time + SpinLeadMs
    DurationMs  int64       `json:"durationMs"`
}
func (s Spin) EndsAt() time.Time                // StartAt + DurationMs
func (s Spin) Segments() []Segment              // §2.3
func (s Spin) StopPos() int64                   // §2.3

type Segment struct { Slot int `json:"slot"`; Piece int `json:"piece"`; From int64 `json:"from"`; Len int64 `json:"len"` }

type WheelRules struct { MinMs, MaxMs int64; Dividing int } // fixed duration: MinMs == MaxMs

// Draws the spin: ticket = random(Total); duration = MinMs + random(MaxMs−MinMs+1) (no draw when
// equal). Validates slots (≥1, weights > 0, Total ≤ MaxWheelTotal → else CodeWheelEmpty /
// CodeInvalid). prev may be nil. Random is called only after every check passed.
func DrawSpin(slots []WheelSlot, prev *Spin, rules WheelRules, now time.Time,
    random func(n int64) (int64, error), newID func() string) (Spin, error)

// RandomFrom returns a uniform sampler over [0, n) reading r, via crypto/rand.Int (rejection
// sampling, no modulo bias). Production passes crypto/rand.Reader; tests pass a seeded
// math/rand/v2 ChaCha8 (an io.Reader). Errors from r are returned.
func RandomFrom(r io.Reader) func(n int64) (int64, error)

func AuctionSlots(s Auction) []WheelSlot   // lots with Effective > 0, table order, Key = lot id
func SpinCurrent(s Auction) bool           // s.Spin != nil && Status live && keys+weights == AuctionSlots(s)
type WheelItem struct { Name string `json:"name"`; Amount int64 `json:"amount"` } // wire.go
func ValidateWheelItems(items []WheelItem) ([]WheelItem, error) // cleaned names (lot-name rules), 1 ≤ amount ≤ MaxBidAmount, ≤ MaxWheelItems, Σ ≤ MaxWheelTotal
func ItemSlots(items []WheelItem) []WheelSlot                   // Key "", Name = item name
```

`crypto/rand.Int` "returns a uniform random value in [0, max)" and `crypto/rand.Read` "never returns
an error" (it crashes the process on failure) — [pkg.go.dev/crypto/rand](https://pkg.go.dev/crypto/rand).
`RandomFrom` still returns errors so a test reader can fail; the engine maps them to `internal`.

Model changes: `Auction.Spin *Spin json:"spin,omitempty"` (the latest spin; never cleared, kept in
the final snapshot). `DecideContext` gains `Random func(n int64) (int64, error)` and
`Wheel WheelRules`. `Winner` gains (all `omitempty`, so old events and snapshots decode):

```go
PoolTotal int64 `json:"poolTotal,omitempty"` // Σ effective of the lots that could win
AtOrBelow int64 `json:"atOrBelow,omitempty"` // Σ effective of lots with effective ≤ winner's
SpinSeq   int64 `json:"spinSeq,omitempty"`   // wheel only
```

`EndWheel EndMethod = "wheel"`. From M2 on, `auction.end` (top bid) also fills `PoolTotal` and
`AtOrBelow` (= `PoolTotal`), so history shows a chance for every method; M1 rows have zeros =
"unknown". Chance = `Effective / PoolTotal`; at-or-below chance = `AtOrBelow / PoolTotal`.
New entity kind `EntityWheel = "wheel"` (ref `wheel:`). New codes:

| Code | Meaning | HTTP (B) |
| --- | --- | --- |
| `wheel_empty` | no slot with weight > 0 | 409 |
| `spin_in_progress` | the previous spin on this wheel has not reached `EndsAt` | 409 |
| `spin_stale` | `wheel.confirm` names a spin that is not the latest, or lots changed since it | 409 |

### 2.2 Commands and events

| Wire `type` | Payload | Permission | Validation (code) | Events |
| --- | --- | --- | --- | --- |
| `wheel.spin` | `{}` | PickWinner | live (ended); `Spin == nil` or `now ≥ Spin.EndsAt()` (spin_in_progress); `AuctionSlots` non-empty (wheel_empty). Allowed with a running timer and with bids in the queue | `WheelSpun` |
| `wheel.confirm` | `{spinSeq}` | PickWinner | live; queue empty (`queue_not_empty`, `count`); `Spin != nil && Spin.Seq == spinSeq && SpinCurrent` (spin_stale). Allowed before `EndsAt` (another tab may have revealed it) | `AuctionEnded{winner: method wheel}` |

| Event | Status | Payload | Touches | Apply | Invert |
| --- | --- | --- | --- | --- | --- |
| `WheelSpun` | NEW, not undoable, not final | `{spin}` (full `Spin`, `Seq` 0 in the payload) | `wheel:` | `a.Spin = spin` with `Seq = e.Seq`; nothing else (W2) | — (`CodeNotInvertible`; no `eventPermission` entry) |
| `AuctionEnded` | existing, final | `winner` now with `poolTotal`, `atOrBelow`, `spinSeq` | unchanged | unchanged | — |

- Confirm builds the winner from the spin: `LotID = Slots[WinnerIndex].Key`, `LotName` and `Total`
  from the current lot, `Effective = Weight`, `PoolTotal = Spin.Total`, `AtOrBelow`,
  `SpinSeq`. `autosaveOf` treats `WheelConfirm` like `EndAuction` (final table to autosave).
- **Staleness is derived, not stored:** a spin is confirmable exactly while the slots (lot ids and
  weights, in order) equal `AuctionSlots(current state)`. Renaming or pinning a lot keeps it
  current; any change of an effective amount, a lot added/removed with weight > 0, or a lock change
  makes it stale. An undo that restores the exact weights makes it current again (it was drawn on
  exactly those weights). No event is needed when a spin goes stale.
- **Undo:** `WheelSpun` touches only `wheel:`, so it is never a dependent of lot events and never
  blocks undoing them. Spins themselves cannot be undone; a re-spin replaces `Spin`.
- **Timer:** independent. A spin neither pauses nor extends the timer; `AuctionEnded` stops it as in
  M1. Auto-extend never fires for wheel commands (no lot changes).
- **One live auction:** spins and confirm need a live auction; confirm frees the slot as any end does.
  The own list (§5) is independent of auctions.
- `Check` additions: if `Spin != nil`: slots non-empty, weights > 0, Σ = `Total` ≤ MaxWheelTotal,
  `0 ≤ Ticket < Total`, `WinnerIndex == PickWinner(...)`, `AtOrBelow` correct, `Dividing` 1..8,
  `MinSpinMs ≤ DurationMs ≤ MaxSpinMs`.

### 2.3 Wheel layout (dividing) and stop position — exact

Input: slots `w_0..w_{n−1}` (> 0), `T = Σw`, dividing `d`.

1. `k_i = d` if `d > 1 && w_i·10000 ≥ DivideMinShareBP·T && w_i ≥ d`, else `k_i = 1`.
2. Piece `j` of slot `i` covers slot-local offsets `[⌊j·w_i/k_i⌋, ⌊(j+1)·w_i/k_i⌋)`.
3. If every `k_i = 1`: segment order = slot order. Otherwise each piece gets a round: `j` for a
   divided slot; `r mod d` for an undivided slot, where `r` is its rank among undivided slots
   (0-based, slot order). Segments are sorted by `(round, slot index, piece)`.
4. `From` = Σ `Len` of earlier segments; segments tile `[0, T)`.
5. Ticket `t` → slot `i` and offset `o = t − Σ_{m<i} w_m` (PickWinner); the piece `j` containing
   `o`; `StopPos = From(i,j) + (o − pieceStart(i,j))`.

Segments are visual only: every slot owns exactly `w_i` positions, so the chance is unchanged. At
most `n + 10·(d−1)` segments (only slots ≥ 10 % are divided).

### 2.4 Rendering formula (A provides reference vectors, C implements)

Pointer at 12 o'clock; segment `s` is drawn clockwise from `From/T·360°`. With `stopDeg(pos, T) =
(360 − (pos + 0.5)/T·360) mod 360` (0 when `T = 0`), `startDeg = stopDeg(PrevStopPos, PrevTotal)`,
`endDeg = stopDeg(StopPos, Total)`, `turns = max(2, round(DurationMs / 1500))`,
`delta = 360·turns + ((endDeg − startDeg) mod 360)`, progress `p = clamp((serverNow − StartAtMs) /
DurationMs, 0, 1)`, `ease(p) = 1 − (1 − p)³`: **rotation(p) = startDeg + delta·ease(p)**
(degrees, clockwise). A writes `backend/internal/auction/testdata/wheel/*.json` from a Go test
(`-update`): `{spin, segments, stopPos, samples: [{p, rotationDeg}]}` for ≥ 8 cases (no dividing,
dividing with 1/2/several divided slots, one slot, first spin, tiny slice of weight 1 in a 10⁹ pool).

---

## 3. Migration `backend/internal/migrations/sql/00005_wheel.sql` (engineer B)

```sql
-- M2 Wheel: wheel endings in auctions, and each streamer's own wheel list.

-- +goose Up
ALTER TABLE auctions DROP CONSTRAINT auctions_end_method_check;
ALTER TABLE auctions ADD CONSTRAINT auctions_end_method_check CHECK (end_method IN ('topBid','none','wheel'));
ALTER TABLE auctions
    ADD COLUMN winner_effective   bigint,
    ADD COLUMN winner_pool        bigint,   -- Winner.PoolTotal; NULL for auctions ended before M2
    ADD COLUMN winner_at_or_below bigint,
    ADD COLUMN winner_spin_seq    bigint;

-- One own wheel list per streamer (m2-design §5). Names may be viewer nicknames: the list
-- expires 30 days after its last change (expires_at) and is deleted then.
CREATE TABLE wheel_lists (
    streamer_id    uuid PRIMARY KEY REFERENCES streamers (user_id) ON DELETE CASCADE,
    version        integer NOT NULL CONSTRAINT wheel_lists_version_positive CHECK (version > 0),
    items          jsonb NOT NULL,                     -- []auction.WheelItem
    item_count     integer NOT NULL CONSTRAINT wheel_lists_item_count CHECK (item_count BETWEEN 0 AND 2000),
    last_spin      jsonb,                              -- {spin: auction.Spin, listVersion, clientSpinId}
    updated_at     timestamptz NOT NULL DEFAULT now(),
    expires_at     timestamptz NOT NULL
);
CREATE INDEX wheel_lists_expires_at_idx ON wheel_lists (expires_at);

-- +goose Down
-- Fails while auctions ended by the wheel exist (by design: it would lose their method).
DROP TABLE wheel_lists;
ALTER TABLE auctions DROP COLUMN winner_spin_seq, DROP COLUMN winner_at_or_below,
    DROP COLUMN winner_pool, DROP COLUMN winner_effective;
ALTER TABLE auctions DROP CONSTRAINT auctions_end_method_check;
ALTER TABLE auctions ADD CONSTRAINT auctions_end_method_check CHECK (end_method IN ('topBid','none'));
```

The commit transaction writes the new columns from `SummaryOf` (B extends the `UPDATE auctions`).

---

## 4. Engine (engineer B)

- `Options.Random func(n int64) (int64, error)`, default `auction.RandomFrom(crypto/rand.Reader)`;
  passed in every `DecideContext` built by the actor (incl. precheck). Tests inject a seeded one.
- Wheel rules: `settings.WheelRules(dto.Settings) auction.WheelRules`; the actor holds them next to
  the timer rules with the same version guard. `SettingsChanged(streamerID, version, timer, wheel)`.
- Rate limit per auction (as the M1 heavy/undo buckets): `SpinCommands = [wheel.spin]`, burst 3,
  then one per 2 s → 429 `rate_limited`. With `spin_in_progress` this bounds spins to about one per
  spin duration. `wheel.confirm` is not limited.
- **Diff (revised in review):** the differ caches which spin the client holds (id, seq) and its
  `current` flag, and compares after every event (generic, no event-type switch): a full `spin`
  op only when a new spin was drawn; otherwise a `spin.current` op when `current` flips (a lot
  change that makes a spin stale, an undo that restores its weights). `current` is computed
  from the Effective amounts the differ already has; nothing spin-related is built or
  allocated per event when nothing changed.
- View: `dto.Spin` built from `auction.Spin` (+ `Segments()`, `StopPos()`). Auction-wheel slots
  carry no names (key = lot id + weight); clients show the lots' current names (a deleted lot
  → "—"), so a 2,000-lot spin stays small and never changes on a rename.
- Codes (§2.1) in `codes.go`; metrics `auc_wheel_spins_total{wheel="auction"|"own"}`.
- **Rollout (ADR-0010 revised):** config `WHEEL_ENABLED` (default `true`). The first production
  deploy of M2 runs with `false`: `wheel.spin`/`wheel.confirm` and `POST /wheel/spin` answer 503
  `unavailable`, but the binary already reads `WheelSpun`. Flip to `true` in the next deploy, so a
  rollback to the previous release never meets an event type it cannot read.

---

## 5. Own wheel list (engineer B: `internal/wheel`; domain helpers from A)

| Aspect | Decision |
| --- | --- |
| Shape | one list per streamer: `items: [{name, amount}]`, ≤ 2,000 items, amount 1..10⁹, default 1 on import |
| Storage | `wheel_lists` row, optimistic `version` (like settings) |
| Lifetime | `expires_at = updated_at + 30 days` (edit or spin bumps it). An expired list reads as empty with its version (no spin); a daily River job `wheel.expire` wipes its items and spin. The row and its version stay, so versions never go backwards (revised in review) |
| Spin | `POST /api/v1/wheel/spin {version, clientSpinId}`: one transaction — `SELECT … FOR UPDATE`; stale `version` → 409 `conflict` (body `seq` = current version); same `clientSpinId` as `last_spin` → return it (idempotent retry); one of the previous 32 spins' ids → 409 `spin_stale` (a late retry never re-draws); `now < last_spin.EndsAt` → 409 `spin_in_progress`; `auction.DrawSpin(ItemSlots(items), prev, rules, now, Random, NewID)`; store `last_spin`; commit; then `hub.PublishUser(streamerID, wheel{version, spin})` |
| Rate limit | per user in memory (`x/time/rate`), burst 3, then one per 2 s → 429 (single instance; Stage 2 moves it to Valkey) |
| Broadcast | user message `wheel` to all the streamer's sockets (no subscription); tabs that connect later `GET /api/v1/wheel`, which includes `spin` with its `startAtMs`, so they join mid-spin |
| History | own-list spins are never events and never in history |
| Add to auction | client sends `lots.replace{mode:"append", reason:"import", sourceName:"wheel", lots: items → SavedLot{name, amount}}`; lot and bid caps apply |
| Copy auction lots | client builds items from lots with `effective > 0` (`amount = effective`), then `PUT` |
| Settings | duration and dividing from the streamer's settings at spin time; recorded in the spin |
| `current` | `spin.listVersion == version` |

---

## 6. HTTP API (engineer B)

Auction wheel: no new endpoints — `wheel.spin` and `wheel.confirm` go through `POST
/api/v1/auctions/{id}/commands` (response `{seq, firstSeq}`; the spin arrives as a `spin` op).

| Method, path | Request | 2xx | Errors |
| --- | --- | --- | --- |
| `GET /api/v1/wheel` | — | 200 `OwnWheel` (empty list: version 0 when none; its version when expired) | — |
| `PUT /api/v1/wheel` (1 MiB chain) | `OwnWheelWrite{version, items}` | 200 `OwnWheel` (version+1); then `wheel{version}` to the user's sockets | 400 invalid · 409 conflict (`seq` = current) · 403 handle_required |
| `POST /api/v1/wheel/spin` | `OwnSpinRequest{version, clientSpinId}` | 200 `Spin` | 400 bad_request · 409 conflict · 409 spin_in_progress · 409 spin_stale · 409 wheel_empty · 429 rate_limited · 503 unavailable |

`GET/PUT /api/v1/settings` gain the `wheel` section (§7.2); a PUT without it keeps the stored one. `AuctionSummary.winner` and
`AuctionMeta.winner` carry the new winner fields.

---

## 7. Realtime and DTOs (engineer B; consumed by C)

### 7.1 Protocol

| Change | Detail |
| --- | --- |
| `AuctionState.spin` | `Spin \| null` (`tstype:"Spin | null,required"`), in every snapshot and `reset` |
| op `spin` | `{op:"spin", spin: Spin}` — replace `spin` (emitted only for a new spin; `spin` absent = null) |
| op `spin.current` | `{op:"spin.current", current: bool}` — set `spin.current` (lot weights changed or were restored) |
| user message `wheel` | `{type:"wheel", version, spin?}`: own list changed (`version` > local → refetch) and/or a new own spin (`spin.id` ≠ local → play it). `ServerMessage` gains `Spin *dto.Spin` |
| fixtures | `engine/testdata/ops`: spin; spin then a lot change (current → false); undo restoring weights (current → true); confirm |

### 7.2 DTOs

```go
type Spin struct {                                  // dto/wheel.go
    ID          string         `json:"id"`
    Seq         int64          `json:"seq,omitempty"`       // auction wheel
    Slots       []WheelSlot    `json:"slots"`
    Segments    []WheelSegment `json:"segments"`
    Total       int64          `json:"total"`
    StopPos     int64          `json:"stopPos"`
    WinnerIndex int            `json:"winnerIndex"`
    AtOrBelow   int64          `json:"atOrBelow"`
    PrevStopPos int64          `json:"prevStopPos"`
    PrevTotal   int64          `json:"prevTotal"`
    StartAtMs   int64          `json:"startAtMs"`           // server clock, Unix ms
    DurationMs  int64          `json:"durationMs"`
    Dividing    int            `json:"dividing"`
    Current     bool           `json:"current"`             // confirmable (auction) / list unchanged (own)
}
type WheelSlot struct { Key string `json:"key"`; Name string `json:"name,omitempty"`; Weight int64 `json:"weight"` } // auction wheel: no name
type WheelSegment struct { Slot int `json:"slot"`; Piece int `json:"piece"`; From int64 `json:"from"`; Len int64 `json:"len"` }
type OwnWheel struct { Version int `json:"version"`; Items []auction.WheelItem `json:"items"`; Spin *Spin `json:"spin" tstype:"Spin | null,required"`; ExpiresAt *time.Time `json:"expiresAt,omitempty"` }
type OwnWheelWrite struct { Version int `json:"version"`; Items []auction.WheelItem `json:"items"` }
type OwnSpinRequest struct { Version int `json:"version"`; ClientSpinID string `json:"clientSpinId"` } // [A-Za-z0-9_-]{1,64}
// Winner (dto): + PoolTotal, AtOrBelow, SpinSeq (omitempty); Method adds "wheel".

// Settings gains:
type WheelSettings struct {
    Duration    WheelDuration `json:"duration"`
    Dividing    int           `json:"dividing"`    // 1..8, default 1 (off)
    CenterImage CenterImage   `json:"centerImage"`
}
type WheelDuration struct {
    Mode    string `json:"mode"`    // fixed | random, default fixed
    FixedMs int64  `json:"fixedMs"` // 1000..60000, default 12000
    MinMs   int64  `json:"minMs"`   // random: 1000..60000, default 8000
    MaxMs   int64  `json:"maxMs"`   // random: MinMs..60000, default 16000
}
type CenterImage struct {
    Kind    string `json:"kind"`              // none | builtin | url, default builtin
    Builtin string `json:"builtin,omitempty"` // logo | star | crown | gift | trophy | dice, default logo
    URL     string `json:"url,omitempty"`     // kind url
}
```

tygo: map `auction.WheelItem` → `commands.WheelItem` (as `SavedLot` today).

**Centre image URL validation (server, `settings.Validate`):** `url.Parse` ok, scheme `https`, host
non-empty, no userinfo, ≤ 2,048 chars, no whitespace or control characters. The server never
fetches it (no SSRF surface). It is the streamer's own setting and is rendered **only by privileged
clients** (the streamer's tabs; moderators from M4). Public pages (M5) must never render it unless
a proxy is added then.

---

## 8. Frontend contract (engineer C)

### 8.1 State

- `LiveAuction.spin: Spin | null` (from snapshot; op `spin` replaces it).
- `features/wheel/store.ts` — `useOwnWheelStore`: `{ version, items, spin, phase }`; `load()` on
  entering `/wheel` and on every reconnect; handles the `wheel` user message; edits auto-save
  (debounce 800 ms) with `PUT {version, items}`; 409 → refetch + toast.
- Commands: `wheel.spin`, `wheel.confirm{spinSeq}` via the existing `send()`; own spin via
  `POST /wheel/spin` with `clientSpinId = crypto.randomUUID()`, retried with the same id on
  network/503 (as `send()`).

### 8.2 Playback (`features/wheel/geometry.ts`, `useSpinPlayback.ts`)

- Pure `rotationAt(spin, p)` per §2.4, checked against A's vectors (±1e-6°).
- Progress from `useServerClock().serverNow()` (M1 clock offset). A tab that loads mid-spin starts
  at the current progress; after `EndsAt` it shows the rest position and the result.
- Wheel at rest without a spin: rotation 0; after a spin: `endDeg` of the latest spin.
- **Reduced motion** (`matchMedia('(prefers-reduced-motion: reduce)')`): no rotation; the wheel is
  drawn at its start angle; the winner is revealed at `EndsAt`, the same
  moment as in animating tabs. The countdown ("Spinning · result in N s") is the same for everyone.
- Rendering: one `<canvas>` drawn once per spin/layout and rotated with a CSS transform (no redraw
  per frame); labels only where a name of at least 12 px fits, none for a single lot; colours from a fixed palette by lot number (auction)
  or slot index (own list). Above 300 segments labels are off.
- Dev overlay `?wheelDebug=1`: shows `p`, rotation in degrees and `serverNow − startAtMs` (for QA).
- **Winner and elimination animations** (added after M4, 2026-12-08; none with reduced motion):
  at `EndsAt` the wheel stops and the other slices dim, the winner flashes, the pointer taps, the
  hub pops and a ring and confetti burst from the hub (`WheelEffects.vue`, an overlay canvas that
  runs frames only while particles fly). The result dialog opens 900 ms later in every animating
  tab; the subtitle names the winner at `EndsAt`, so a reduced-motion tab still reveals nothing
  early. When a slice leaves the wheel at rest (an own-list item removed, a lot deleted, merged
  or emptied) it flashes for 250 ms, breaks into shards, and after 250 ms the others grow into the
  gap over 650 ms (`removal.ts` decides what counts as a removal). These are the only times the
  wheel canvas redraws per frame. M7's dropout wheel reuses the elimination.

### 8.3 Screens (UI design `docs/ui/auc — Twitch auction UI.html`: "3 · Wheel", "3b · Winner reveal")

| Story | Component (`features/wheel/` unless noted) |
| --- | --- |
| M2-01 | route `/wheel` → `views/WheelView.vue` with source switch **Auction / Own list** (Auction disabled without a live auction); `WheelCanvas.vue`; `WheelSlotList.vue` (names, chances; hidden numbers when *Hide amounts*); `SpinButton.vue` (disabled reasons: spinning, empty, ended; warnings, not blocks: timer running, N bids in queue); board top bar "Spin wheel" → `/wheel` |
| M2-02 | `useSpinPlayback.ts`, `geometry.ts`, reduced-motion path, dev overlay |
| M2-03 | `settings/components/WheelSection.vue`: duration fixed/random, dividing 1–8, centre image (built-in picker, https URL with live preview); `CenterImage.vue` |
| M2-04 | `OwnListEditor.vue` (table name/amount, paste `name,amount` per line, `.txt`/`.csv` file, "Copy lots from the auction", clear); "Add to auction" (confirm dialog shows lot/bid cap impact) |
| M2-05 | `WinnerReveal.vue` (winner, chance %, "lots at or below this one" %, Re-spin, Confirm); `ConfirmWinnerDialog.vue` (auction only; `queue_not_empty` → link to the queue; `spin_stale` → "lots changed since this spin, spin again"); `history/AuctionResultView.vue` shows method and both chances |

Centre image: `<img referrerpolicy="no-referrer" decoding="async">` clipped to the hub; on `error`
or 5 s without `load` → built-in `logo`, and the settings preview shows "image could not be
loaded". Built-in images live in `frontend/src/features/wheel/assets/centre/{id}.svg`, ids exactly
as in §7.2.

**CSP (C, `vite.config.ts`):** production builds inject
`<meta http-equiv="Content-Security-Policy" content="default-src 'self'; img-src 'self' data: https:;
connect-src 'self'; script-src 'self'; style-src 'self'; font-src 'self'; object-src 'none';
base-uri 'self'; form-action 'self'">` (not in dev, where Vite needs inline scripts/HMR). `img-src
https:` is required for arbitrary centre-image hosts; `frame-ancestors` needs the HTTP header and
comes with the Caddy deploy config. If `style-src 'self'` breaks the built app, C reports which
inline styles need it rather than adding `'unsafe-inline'` silently.

i18n: all new text in `en`/`ru`, codes `wheel_empty`, `spin_in_progress`, `spin_stale` mapped in
`commandErrors.ts`.

---

## 9. Work split

| Engineer | Owns |
| --- | --- |
| A — domain | `backend/internal/auction/**` (incl. `testdata/wheel/`) |
| B — platform | `backend/internal/{engine,realtime,httpapi,app,config,migrations,settings,wheel}/**`, `backend/tygo.yaml`, generated TS, `internal/jobs` (`wheel.expire`) |
| C — frontend | `frontend/**` except `generated/` |

Interfaces, first PRs (day 1–2): A merges `wire.go` additions (`wheel.spin`, `wheel.confirm`,
`WheelItem`) and every §2.1 signature with stubs; B merges DTOs (§7.2), the protocol change and
generated TS with handlers returning 501, plus two hand-written spin fixtures; A's geometry vectors
land with M2-02.

| Story | A | B | C |
| --- | --- | --- | --- |
| M2-01 | `AuctionSlots`, `DrawSpin`, `WheelSpun`, `wheel.spin`, `Spin` in state + `Check` | `Random` option, spin rate limit, view + `spin` op, `WHEEL_ENABLED` | `/wheel`, canvas, slot list, spin button |
| M2-02 | `StartAt`, duration draw, `PrevStop*`, `StopPos`, vectors | `spin` in snapshot/reset, fixtures | playback, reduced motion, mid-spin join |
| M2-03 | `WheelRules`, `Segments()` | settings `wheel` section + validation, rules to actors | settings section, centre image, CSP |
| M2-04 | `WheelItem`, `ValidateWheelItems`, `ItemSlots` | `wheel_lists`, `internal/wheel`, endpoints, user message, expiry job | own list editor, import, copy, add to auction |
| M2-05 | `wheel.confirm`, `Winner` fields, top-bid pool fields, staleness, autosave | migration 00005, summary columns, codes | reveal, confirm dialog, history chances |

---

## 10. Tests and QA

### 10.1 Fairness (A, `internal/auction/wheel_fairness_test.go`, runs in CI)

Deterministic: every random source is `math/rand/v2.NewChaCha8(seed)` used as an `io.Reader`
through the production `RandomFrom`, so the production sampler is what is tested.

1. **Exact mapping:** for several weight sets with `T ≤ 20,000` (incl. weights 1 and one dominant
   slot) and every `d` in 1..8: enumerate every ticket in `[0, T)`; the count per winning slot equals
   `w_i` exactly; `StopPos` of each ticket lies in a segment of the winning slot; segments tile
   `[0, T)` and per-slot segment lengths sum to `w_i`. (Catches off-by-one and layout bugs that a
   statistical test cannot.)
2. **End-to-end chi-square (the M2 "Done when"):** auction with 11 lots, totals 100, 200, …, 1000
   plus one lot locked at 15 % (weights from `Effective`, so locks are covered). 10,000 spins
   through `DecideCommand(wheel.spin)` + `Apply`, advancing `Now` past `EndsAt` each time. Count
   winners; `χ² = Σ (O−E)²/E` with `E = N·w_i/T` (smallest `E` ≈ 155). df = 10; **fail if
   χ² > 29.588 (α = 0.001)**. Run with 5 fixed seeds; all must pass (the seeds are fixed, so there
   are no flakes, and passing five unrelated seeds shows they were not cherry-picked).
3. **Negative controls (the test must discriminate):** with the same seeds and N, the χ² check must
   **fail** for (a) a uniform pick over slots, (b) weights = `Total` ignoring the lock, (c) slots
   paired with reversed weights. Power: with N = 10,000 a ~11 % relative error on a 15 % slot is
   detected about half the time; gross errors (a–c) give χ² in the hundreds or more.
4. **Sampler power test:** 1,000,000 draws of `PickWinner` with `RandomFrom` over the same weights,
   same α; detects ~1 % relative errors. `RandomFrom(n)` range test (`0 ≤ x < n`, n = 1, 2, 7,
   2⁵³−1) and a reader that fails → error.
5. Domain: spin does not change lots/timer (W2); `spin_in_progress`, `wheel_empty`, `spin_stale`
   (lot change, lock change, newer spin), undo restoring weights → current again; confirm with
   pending bids → `queue_not_empty`; JSON round trip of `WheelSpun` and of an M1 `AuctionEnded`
   without the new fields; geometry vectors.

### 10.2 Backend and frontend

- **B:** spin replays identically after restart (ticket from the log, not redrawn); idempotent
  retry of `wheel.spin` returns the same seq and spin; rate limit 429; `WHEEL_ENABLED=false` →
  503; own list: version conflict, idempotent `clientSpinId`, expiry, PublishUser fan-out to two
  sockets; settings URL validation table; DTO privacy test still passes; ops fixtures.
- **C:** `rotationAt` vs vectors; playback joins mid-spin at the right progress; reduced motion;
  own-list import parser (amount default 1); ops with `spin`.

### 10.3 QA in a real browser (`make dev`, Chrome + Firefox)

| Story | Steps | Pass when |
| --- | --- | --- |
| M2-01 | Auction with lots 100/200/700 → `/wheel` → Spin | Slices 10/20/70 %; one winner shown; lots unchanged on the board; event appears in the log tail (`verify` ok) |
| M2-02 | Tabs A and B on `/wheel`; spin in A. Open tab C during the spin. Reload B mid-spin. With `?wheelDebug=1` compare rotation readouts. Emulate reduced motion in B (DevTools → Rendering) and spin again | Same winner in all tabs; readouts within ~50 ms of progress; C and reloaded B continue from the current angle, not from the start; reduced-motion tab shows no rotation and reveals at the same moment |
| M2-03 | Settings: fixed 5 s → spin; random 3–10 s → spin 5×; dividing 4 with a 70 % lot; centre image built-in `crown`; then URL `https://…/img.png`; then a broken https URL; then `http://` and `javascript:` URLs | Duration as set (random values vary, inside range, identical across tabs); the 70 % lot appears as 4 spread slices, others whole; images render; broken URL falls back to the logo; non-https refused with a message; no CSP errors in the console of a production build (`npm run build && npm run preview`) |
| M2-04 | Own list: paste `Alice,5` `Bob` `Carol,10` → Bob gets 1; import a `.csv`; spin in tab A while tab B is on the own list; "Copy lots from the auction", remove one, spin; "Add to auction" | Tab B plays the same spin; no auction event is written for own spins; added lots appear in the auction with those amounts; list survives a reload |
| M2-05 | Spin; Confirm → auction ends. New auction: spin, then add cost to any lot, then Confirm. Spin with bids in the queue, Confirm. Spin, re-spin, confirm the first (stale tab). Open `/history` | Ended with method wheel and the chance shown in history; changed lots → "spin again"; queue bids → "place or delete queued bids"; older spin refused; both chances match `weight/total` of the confirmed spin |
| Fairness | CI job `go test ./internal/auction -run Fairness` | green; reports χ² per seed |

---

## 11. Open points for the product owner

> **Decided (2026-11-21).** Product owner: (1) **spinning is blocked** while the auction timer is
> `running` (paused or stopped is fine) or bids wait in the queue — `wheel.spin` is refused with
> `timer_running` or `queue_not_empty` (with `count`, as in M1), and the UI explains why; the own
> wheel list is not affected · (3) own wheel list deleted 30 days after its last change · (4)
> "remove a lot from the wheel" deferred to M7. Team lead: (2) reduced motion reveals at the same
> moment as everyone else — accepted · (5) centre image from any https host, `img-src 'self' data:
> https:`, no proxy; `security.md` updated · **`WHEEL_ENABLED` is dropped**: there is no production
> deploy yet, so no rollback can meet `WheelSpun`; the rule "a new event type ships readable one
> release before it is written" applies from the first production deploy on (ADR-0010).

1. **Spinning while the timer runs or bids wait in the queue** is allowed, with a warning; only
   *confirm* is strict (fresh spin, empty queue). Alternative: block spinning until the timer is
   stopped and the queue is empty.
2. **Reduced motion** reveals the winner at the same moment as everyone else (no early spoiler),
   not instantly. OK?
3. **Own wheel list lifetime:** kept 30 days after the last change, then deleted (the names may be
   viewers' nicknames). OK, or shorter/longer?
4. **"Remove a lot from the wheel with its points returned"** on the auction wheel is deferred to
   M7 (dropout). In M2 the streamer copies the lots to the own list and removes it there (spins on
   the own list do not end the auction). OK?
5. **Centre image from any https host** means `img-src https:` in the CSP and the streamer's (later
   moderators') browsers contacting that host. Alternative: an image proxy on our side (hides IPs,
   allows a strict CSP, but adds a fetcher we must harden). `security.md` (which says `img-src` for
   catalogue CDNs only) needs the lead to update it either way.

## 12. Changes after code review and QA (2026-11-21)

These amend the sections above; where they conflict, this section wins (§4–§7 were already
updated in place for the spin-op change).

| Area | Change |
| --- | --- |
| Spin ops (§7) | Auction-wheel spin slots carry only lot key and weight — clients resolve names from the lots ("—" for a deleted lot); own-list slots keep names. A full `spin` op is sent only when the spin id/seq changes; `{op:"spin.current", current}` flips staleness. `current` is computed from the effective amounts the differ already has, so a spin costs nothing per later event. |
| Staleness (§2.2) | Any change that restores the exact weights makes a spin current again, not only undo — fair, because the spin was drawn on exactly those weights. |
| Own list (§5, §6) | Versions never go backwards: expiry wipes items and spin but keeps the row and version; an expired list reads empty with its real version; creating with version 0 over it is a 409 with the current version. The last 32 `clientSpinId`s are remembered; a late retry of an older one is 409 `spin_stale`, never a re-draw. Versions above 2^31−1 are 400. The editor is read-only while a spin plays. |
| Settings (§6) | A `PUT /settings` without `wheel` keeps the stored wheel section. The centre-image URL scheme is stored lowercase. |
| Reduced motion (§8.2) | The wheel stays at its start angle and jumps to the result at the end time (drawing it at the end angle during the countdown would reveal the winner early). |
| Colours (§8) | Colours are assigned per segment so neighbouring slices never match (also last vs first, at any dividing); a divided lot's pieces may differ in colour. |
| Clock (§8) | A `hello` that changes the clock offset replays playback; the reveal timer re-checks server time before revealing. A spin is revealed at most once per tab. |
| Fairness (§10) | Exactness comes from enumeration: every ticket goes through `DecideCommand(wheel.spin)` and each lot must win exactly its effective amount; plus `slotOf` vs `PickWinner` for every ticket and a biased source through the production path as a negative control. The χ² tests stay as a smoke check; their power is stated honestly in the test comments. |
| Debug overlay | Only in dev builds or with `VITE_WHEEL_DEBUG=1`. |
