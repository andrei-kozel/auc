# M1 "Live auction core" — binding design

Status: binding for M1 · Date: 2026-11-21 · Stories: `ROADMAP.md` §M1 (M1-01…M1-13)
Builds on: ADR-0002/0003/0004/0005/0010/0012/0013, [`README.md`](README.md), `SPEC.md`.
Revised ADRs: 0003, 0004, 0005, 0012 (each has a "Revised 2026-11-21" note).

Three engineers build against this document in parallel. Where something is not specified here,
the owner of the file decides (see §9) and must not change a shape listed here without updating
this file in the same PR. Things the product owner or team lead must settle are in §11.

**Contents:** 1 Scope · 2 Domain (`internal/auction`) · 3 Migration `00003` · 4 Engine
(`internal/engine`) · 5 HTTP API · 6 WebSocket protocol and ops · 7 Frontend contract ·
8 Settings, saves, import/export · 9 Work split · 10 Test plan · 11 Open points

---

## 1. Scope and fixed rules

| In M1 | Not in M1 (later milestone) |
| --- | --- |
| One instance; lease + epoch fencing implemented (ADR-0003) | Owner forwarding, Valkey fan-out (Stage 2) |
| Commands over REST only; WS is server→client (+ subscribe/unsubscribe) | WS `cmd` message (kept as option) |
| Streamer is the only privileged user (all permissions) | Moderators, grants, per-audience DTOs (M4) |
| Undo exposed in the UI only for "clear all" (generic `undo` command exists) | Log UI, undo any event, rollback (M4) |
| Manual queue entries (`queue.add`) | Integrations, inbox (M3) |
| Ended auctions listed privately (`/history`) | Public pages (M5) |

Rules that every part obeys:

- **R1** Every lot total equals the sum of its bid records (`auction.Check`). Nothing stores a bare number.
- **R2** Events and snapshots carry participant ids and bid ids only. Nicknames live in `participants`, messages in `bid_texts` (ADR-0004, ADR-0013).
- **R3** An event is persisted before it is acknowledged or broadcast.
- **R4** The engine and HTTP layers never switch on command or event types. All type-specific logic is in `internal/auction`.
- **R5** Clients never compute authoritative state. They apply server ops in `seq` order; no optimistic UI.

---

## 2. Domain additions (`internal/auction`, engineer A)

### 2.1 Model changes

```go
type Auction struct {
    ID, StreamerID string
    Name           string    // 1..100 runes                                    NEW
    Type           string    // games|movies|series|anime|videos|other|custom:<id>  (validated)
    TypeLabel      string    // display name of a custom type, "" for built-ins   NEW
    Status         Status    // live | ended
    Seq            int64
    CreatedAt      time.Time                                                     // NEW
    EndedAt        time.Time `json:"endedAt,omitzero"`                          // NEW
    Winner         *Winner   `json:"winner,omitempty"`                          // NEW
    Timer          Timer
    NextLotNumber  int
    Lots           []Lot
    Pending        []Bid
    BidCount       int
}

type Winner struct {                                                             // NEW
    LotID     string    `json:"lotId,omitempty"` // empty when method = none
    LotName   string    `json:"lotName,omitempty"`
    Total     int64     `json:"total"`
    Effective int64     `json:"effective"`
    Method    EndMethod `json:"method"` // "topBid" | "none"
}

type Timer struct {
    State        TimerState // stopped | running | paused
    EndsAt       time.Time  `json:"endsAt,omitzero"`       // running only
    RemainingMs  int64      `json:"remainingMs,omitzero"`  // stopped/paused: value shown
    RunMs        int64      `json:"runMs,omitzero"`        // NEW: time run before the current run
    RunningSince time.Time  `json:"runningSince,omitzero"` // NEW: running only
}

// Lot: LockedPercent *float64  →  LockedBP *int `json:"lockedBp,omitempty"`   CHANGED
//      basis points, 1..9999 (25.5 % = 2550). Integers avoid float drift in the "< 100 %" rule.
// Bid: + FromQueue bool `json:"fromQueue,omitempty"`                           NEW
//      true for every bid that entered through the pending queue (queue.add now, BidReceived in M3)
```

`auction.New` stays for tests; production state always starts from `AuctionCreated` (seq 1).

**Limits** (constants; `Entitlements` gets `MaxLots` next to `MaxBids`, zero = default):

| Constant | Value | Notes |
| --- | --- | --- |
| `DefaultMaxBids` | 10,000 | exists; bid records incl. pending (M1-12) |
| `DefaultMaxLots` | 2,000 | NEW abuse bound, see §11 OP-2 |
| `MaxBidAmount` | 1,000,000,000 | per bid; keeps `total × 9999` inside int64 |
| `MaxLotNameLength` | 200 | exists |
| `MaxNicknameLength` / `MaxMessageLength` | 64 / 500 runes | queue entries |
| `MaxAuctionNameLength` / `MaxTypeLabelLength` | 100 / 40 runes | |
| `MaxTimerMs` | 86,400,000 (24 h) | timer value and `|deltaMs|` |
| `MaxSplitParts` / `MaxMergeSources` / `MaxUndoTargets` | 20 / 50 / 50 | |

**Permissions:** append `PermGroupLots` and `PermEditSettings` after `PermUndoOthers` (before
`permEnd`). Existing bit values do not change.

**Errors:** add `Limit string` to `*auction.Error` (`"bids"`, `"lots"`), set on `CodeLimit`.
Add `CodeUnknownCommand Code = "unknown_command"`.

### 2.2 Effective amount, leader, chance (M1-07)

```go
// Effective returns each lot's effective amount, aligned with lots.
//   unlocked lot:  effective = Total
//   locked lot:    effective = round_half_up( U × bp / (10000 − ΣbpLocked) )
//   where U = Σ Total of unlocked lots. If U == 0 every locked lot is 0.
func Effective(lots []Lot) []int64
// Leader is the id of the unique lot with the strictly highest effective amount > 0, else "".
func Leader(s Auction) string
```

- `Lot.Total` stays the sum of the lot's bids (R1). Effective is derived, never stored in events.
- Effective drives the winning chance, the leader (auto-extend, end by top bid) and later the wheel (M2).
- **Chance** is display arithmetic done by the client: `chance = effective / Σeffective × 100`,
  shown with 2 decimals; `Σeffective = 0` → show "—". Effective is in the lot DTO (§6.3).
- Lock rule: `1 ≤ bp ≤ 9999` and `Σ bp of all locked lots (after the change) < 10000`.
  A manual amount edit (`lot.addCost`, `lot.setAmount`) of a locked lot unlocks it (SPEC).

### 2.3 Personal data plumbing (decision 7)

```go
type ParticipantRef struct { Source Source; Key string; Nickname string }
type BidText struct { BidID, ParticipantID, Message string; ReceivedAt time.Time }

func NormalizeNickname(raw string) (display, key string, err error)
//   display = trimmed, inner whitespace collapsed, ≤ 64 runes, "" → "Anonymous"
//   key     = "name:" + strings.ToLower(display)
func ParticipantRefs(cmd Command) []ParticipantRef      // nil for most commands
func BindParticipants(cmd Command, ids []string) Command // same order as ParticipantRefs
```

- Typed nicknames (`queue.add`) → participant `source=manual, key=name:<lower>`.
- The acting user's own manual bids (`lot.add` with amount, `lot.addCost`, `lot.setAmount`,
  `lots.replace`) → participant `source=manual, key=user:<userId>`, nickname = the user's display
  name. The engine resolves it once per user and passes it as `DecideContext.ActorParticipantID`.
- Messages never enter events. `DecideCommand` returns them in `Decision.Texts`; the engine writes
  them to `bid_texts` in the commit transaction. **Message lookup key** for a bid is
  `bid.SplitGroupID` if set, else `bid.ID` (split parts share the original's text).

### 2.4 Entry points (the A↔B interface)

```go
type DecideContext struct {
    Now                time.Time
    Actor              Actor
    Entitlements       Entitlements
    Rules              TimerRules  // NEW: the streamer's timer settings
    ActorParticipantID string      // NEW: manual participant of Actor
    Log                []Event     // NEW: in-memory tail (read-only), used by Undo
    NewID              func() string
}

type TimerRules struct {
    InitialMs              int64
    ExtendOnNewLotMs       int64 // 0 = off
    ExtendOnLeaderChangeMs int64 // 0 = off
    ExtendOnBidMs          int64 // 0 = off
    SkipAboveMs            int64 // 0 = never skip
}

type Decision struct {
    Events   []Event
    Texts    []BidText    // to bid_texts in the same transaction
    Autosave []SavedLot   // non-nil: overwrite the streamer's autosave slot in the same tx
}

func DecodeCommand(typ string, payload json.RawMessage) (Command, error) // strict: unknown fields → CodeInvalid
var ClientCommandTypes []string                                          // every decodable wire type
func DecideCommand(s Auction, cmd Command, ctx DecideContext) (Decision, error)
func Decide(s Auction, cmd Command, ctx DecideContext) ([]Event, error)  // kept; = DecideCommand(...).Events
func Create(p CreateParams, ctx DecideContext) (Event, error)            // AuctionCreated, seq 1
type CreateParams struct { ID, StreamerID, Name, Type, TypeLabel string }
func ExpireTimerCommand() Command        // internal, built by the actor when its time.Timer fires
func IsFinal(t EventType) bool           // AuctionEnded
func SummaryOf(s Auction) Summary        // row fields of `auctions` (§3); Stats only when ended
func TableOf(s Auction) []SavedLot       // current lot table as a save
func (r EntityRef) String() string       // "lot:<id>", "bid:<id>", "timer:", "auction:<id>"
```

- `DecodeCommand` only knows the wire types in §2.5. Internal commands (`restoreLot`, `placeBidAt`,
  `expireTimer`, …) are unexported and never decodable. Unknown type → `CodeUnknownCommand`.
- `DecideCommand` handles `undo` by calling `DecideUndo(s, ctx.Log, …)`; the engine passes its
  tail and does not know undo exists. Targets outside the tail → `CodeNotFound`.
- Auto-extend events are appended by `DecideCommand` (§2.7), never by the engine.
- Add `EntityAuction EntityKind = "auction"`. **Touches must be complete:** every lot whose header
  or bid list changes and every bid that is added, removed, moved or changed must be in the event's
  touches; auction fields → `auction`; timer → `timer`. The engine's diff (§6.4) relies on it; a
  property test proves it (§10.1).

### 2.5 Commands (wire)

All wire structs, constants and `SavedLot`/`SplitPart` live in **`internal/auction/wire.go`**
(json tags = wire names; fields filled by the server are `json:"-"`). tygo turns that file into
`frontend/src/shared/api/generated/commands.ts`. "Events" lists what `DecideCommand` returns;
"+ext" means an auto-extend `TimerChanged` may follow (§2.7).

| Wire `type` | Go | Payload | Permission | Validation (reject code) | Events |
| --- | --- | --- | --- | --- | --- |
| `lot.add` | `AddLot` **changed** | `{name, amount?}` | EditLots (+ChangeAmounts if amount>0) | name 1..200 (invalid); 0≤amount≤Max (invalid); lots<MaxLots, bids<MaxBids (limit) | LotAdded [+BidPlaced] +ext(newLot, leader) |
| `lot.rename` | `RenameLot` | `{lotId, name}` | EditLots | lot exists (not_found) | LotRenamed or none |
| `lot.delete` | `DeleteLot` **rule changed** | `{lotId}` | Delete | lot exists | LotDeleted +ext(leader) |
| `lot.addCost` | `AddCost` **changed** | `{lotId, amount}` | ChangeAmounts | 1≤amount≤Max; cap | BidPlaced [+LotLockChanged→null] +ext(leader) |
| `lot.setAmount` | `SetLotAmount` | `{lotId, amount}` | ChangeAmounts | 0≤amount≤Max; delta=amount−Total; delta=0 → none | BidPlaced(manual, Amount=delta, may be <0) [+LotLockChanged→null] +ext(leader) |
| `lot.pin` | `PinLot` | `{lotId, pinned}` | EditLots | same value → none | LotPinned |
| `lot.lock` | `LockLot` | `{lotId, lockedBp: int\|null}` | ChangeAmounts | lock rule §2.2 (invalid) | LotLockChanged +ext(leader) |
| `lot.merge` | `MergeLots` | `{targetLotId, sourceLotIds[]}` | GroupLots | 1..50 distinct sources, ≠ target, all exist | LotsMerged +ext(leader) |
| `lots.clear` | `ClearLots` | `{}` | Delete | no lots → none | LotsReplaced{reason:"clear"} |
| `lots.replace` | `ReplaceLots` | `{mode:"replace"\|"append", reason:"load"\|"import", sourceName?, lots: SavedLot[]}` | EditLots+ChangeAmounts (+Delete if replace) | 1..MaxLots lots after; each SavedLot valid; lock rule over result; bid cap | LotsReplaced |
| `bid.remove` | `RemoveBid` | `{lotId, bidId}` | Delete | bid in that lot | BidRemoved +ext(leader) |
| `queue.add` | `AddPendingBid` | `{nickname, message, amount}` | ChangeAmounts | nickname ≤64, message ≤500, 1≤amount≤Max, cap | BidQueued +ext(bid) · Texts |
| `queue.place` | `PlacePendingBid` | `{bidId, lotId}` | PlaceBids | bid pending (not_found), lot exists | BidMoved +ext(leader) |
| `queue.createLot` | `CreateLotFromBid` | `{bidId, name}` | PlaceBids | bid pending; name 1..200; lots<MaxLots | LotAdded + BidMoved +ext(newLot, leader) |
| `queue.split` | `SplitBid` | `{bidId, parts:[{lotId, amount}]}` | Split | bid pending; 2..20 parts; distinct existing lots; each ≥1; Σ = bid.Amount (invalid); cap | BidSplit +ext(leader) |
| `queue.delete` | `DeletePendingBid` | `{bidId}` | Delete | bid pending | BidRemoved{lotId:""} |
| `timer.start` | `StartTimer` | `{}` | Timer | running → none | TimerChanged{start} |
| `timer.pause` | `PauseTimer` | `{}` | Timer | not running (conflict) | TimerChanged{pause} |
| `timer.reset` | `ResetTimer` | `{}` | Timer | — | TimerChanged{reset} |
| `timer.add` | `AddTime` | `{deltaMs}` | Timer | ≠0, \|·\|≤24 h | TimerChanged{add} |
| `timer.set` | `SetTime` | `{remainingMs}` | Timer | 0..24 h | TimerChanged{set} |
| `auction.rename` | `RenameAuction` | `{name}` | EditSettings | 1..100 | AuctionRenamed or none |
| `auction.setType` | `SetAuctionType` | `{type, typeLabel?}` | EditSettings | built-in key, or `custom:[a-z0-9-]{1,40}` with label 1..40 | AuctionTypeChanged or none |
| `auction.end` | `EndAuction` | `{winnerLotId: string\|null}` | PickWinner | non-null: lot exists and has the max effective amount, max>0 (conflict); null: always allowed | AuctionEnded (final) |
| `undo` | `Undo` | `{seqs: int[]}` | per `DecideUndo` (ADR-0004) | 1..50; in tail | inverse events + UndoApplied |

Changes to existing commands: `AddLot` loses `lotType` and `participantId` from the wire (lots
inherit the auction type; the participant comes from `ctx.ActorParticipantID`); `AddCost` loses
`participantId`. `RemoveBid` stays lot-only; pending deletion is `queue.delete`.
**`DeleteLot` rule changed:** a bid returns to the pending queue if `FromQueue || Source != manual`;
other manual bids are discarded. The same rule applies to `lots.clear` and `lots.replace`.

Timer semantics (Decide computes the full `to` value; Apply just assigns it):

| Command | From → To |
| --- | --- |
| start | stopped/paused → running, `EndsAt = now + RemainingMs` (if `RemainingMs == 0`, use `Rules.InitialMs`), `RunningSince = now` |
| pause | running → paused, `RemainingMs = max(0, EndsAt − now)`, `RunMs += now − RunningSince` |
| reset | any → stopped, `RemainingMs = Rules.InitialMs`, `RunMs` accumulated if running (total time is never reset) |
| add | running: `EndsAt += delta` (if ≤ now the actor's timer fires at once); else `RemainingMs = clamp(RemainingMs + delta, 0, 24 h)` |
| set | running: `EndsAt = now + ms`; else `RemainingMs = ms` |
| expire (internal, system actor) | only if running and `EndsAt ≤ now`, else no events: → stopped, `RemainingMs = 0`, `RunMs += EndsAt − RunningSince` |

### 2.6 Events

Every event keeps its before-values so it can be inverted. "Undo-only" events are produced only
by undo (they carry `Causation`); `DecideUndo` already refuses to target them, so they need no
`Invert`. "Not undoable" = `Invert` returns `CodeNotInvertible` but the event is not final (it does
not block undo of other events). All payloads are `v: 1`.

| Event | Status | Payload (JSON) | Touches | Apply | Invert |
| --- | --- | --- | --- | --- | --- |
| `AuctionCreated` | NEW, not undoable | `{id, streamerId, name, type, typeLabel, createdAt, timer}` | auction, timer | requires `Seq==0`; sets fields, `Status=live`, `NextLotNumber=1`, empty lots/pending | — |
| `AuctionRenamed` | NEW | `{from, to}` | auction | `Name=to` | `auction.rename{from}` |
| `AuctionTypeChanged` | NEW | `{from:{type,typeLabel}, to:{…}}` | auction | set both | `auction.setType{from}` |
| `LotAdded` | exists | `{lot, index}` | lot + its bids | exists | `DeleteLot` |
| `LotRenamed` | exists | `{lotId, from, to}` | lot | exists | rename back |
| `LotDeleted` | exists (rule §2.5) | `{lot, index, returnedBidIds, discardedBidIds}` | lot + bids | returned bids are appended to pending | `restoreLot` |
| `LotRestored` | exists | `{lot, index}` | lot + bids | exists | — (undo-only) |
| `LotPinned` | NEW | `{lotId, from, to}` | lot | `Pinned=to` | `lot.pin{from}` |
| `LotLockChanged` | NEW | `{lotId, fromBp, toBp}` (`null` = unlocked) | lot | `LockedBP=toBp` | `lot.lock{fromBp}` (re-validated) |
| `BidPlaced` | exists | `{lotId, bid, position?}` | lot, bid | exists (amount may be negative for `lot.setAmount`) | `RemoveBid` |
| `BidRemoved` | **extended**: `lotId:""` = pending | `{lotId, bid, index}` | lot (if any), bid | removes from lot or pending, `BidCount--` | lot: `placeBidAt`; pending: internal `requeueBid` → `BidQueued` |
| `BidQueued` | NEW | `{bid, index}` | bid | insert into `Pending` at index, `BidCount++` | internal `removeQueued` → `BidRemoved{lotId:""}`; not invertible for paid bids |
| `BidMoved` | NEW | `{bidId, from:{lotId,index}, to:{lotId,index}, placedByFrom, placedByTo}` (`lotId:""` = pending; `to.index` = position after removal) | bid, from-lot, to-lot | verify bid at `from`; remove; set `PlacedBy=placedByTo`; insert at `to` | internal `moveBid` back (restores `placedByFrom`) |
| `BidSplit` | NEW | `{source, sourceIndex, parts:[{lotId, bid}]}` | source bid, part bids, part lots | remove source from pending; append each part bid to its lot; `BidCount += len(parts)−1` | internal `unsplit` → `SplitReverted` |
| `SplitReverted` | NEW, undo-only | same as `BidSplit` | same | remove parts (by id); insert source into pending at `sourceIndex` | — |
| `LotsMerged` | NEW | `{targetLotId, sources:[{lot, index}], movedBidIds}` (sources ascending by index, full lots) | target, sources, moved bids | remove sources; append their bids in source order to target | internal `unmerge` → `MergeReverted` |
| `MergeReverted` | NEW, undo-only | same | same | remove moved bids from target; re-insert sources at their indices (ascending) | — |
| `LotsReplaced` | NEW | `{reason:"clear"\|"load"\|"import"\|"undo", removed:[Lot], returnedBidIds, discardedBidIds, added:[Lot]}` | all removed and added lots and their bids | remove `removed` lots: returned bids → end of pending, discarded → `BidCount--`; append `added`: a bid currently in pending is taken out of pending, any other bid → `BidCount++` | internal `replaceLots{remove: ids(added), add: removed}` → `LotsReplaced{reason:"undo"}` |
| `TimerChanged` | NEW | `{reason:"start"\|"pause"\|"reset"\|"add"\|"set"\|"extend"\|"undo", from, to}` | timer | `Timer=to` | internal `restoreTimer{from}` (not offered in the M1 UI) |
| `TimerEnded` | NEW, not undoable, system actor | `{endsAt, from, to}` | timer | `Timer=to` | — (name as in ADR-0010) |
| `AuctionEnded` | NEW, **final** | `{winner, timerFrom, timerTo}` | auction, timer | `Status=ended`, `EndedAt=at`, `Winner`, `Timer=timerTo` (stopped, remaining kept) | — |
| `UndoApplied` | exists | `{targets}` | — | marker | — |

`lots.replace` details: new lot ids/numbers come from `NewID`/`NextLotNumber`; a `SavedLot` with
`amount > 0` becomes one manual bid by `ActorParticipantID`; `pinned` and `lockedBp` are copied.
`lots.clear` and `lots.replace{mode:"replace"}` set `Decision.Autosave = TableOf(before)`;
`auction.end` sets it to `TableOf(after)`.

**Undo permission (ADR-0004; revised after the M1 code review).** Undoing your own event needs the permission of the command that produced it; undoing someone else's also needs Undo others. Where one event type comes from several commands, the payload (or the next event) decides: `LotAdded` → EditLots (`lot.add`) or PlaceBids (`queue.createLot`, recognised by its `BidMoved` of a pending bid into the new lot as the next event, same actor and time); `LotsReplaced` → Delete (`reason:"clear"`), EditLots+ChangeAmounts+Delete (`load`/`import` that removed lots, i.e. mode replace), EditLots+ChangeAmounts (nothing removed: append, or a replace into an empty table). All others as their command: `LotRenamed`/`LotPinned` → EditLots; `LotDeleted`/`BidRemoved` → Delete; `LotLockChanged`/`BidPlaced`/`BidQueued` → ChangeAmounts; `BidMoved` → PlaceBids; `BidSplit` → Split; `LotsMerged` → GroupLots; `TimerChanged` → Timer; `AuctionRenamed`/`AuctionTypeChanged` → EditSettings. A paid bid's arrival (`BidPlaced` or `BidQueued` with `source ≠ manual`) is not invertible for anyone — bids are never lost; it leaves the queue only by being placed, split or deleted with `queue.delete`. Undo-only events (`LotRestored`, `SplitReverted`, `MergeReverted`) are never targets. Undo refuses in this order: not found / already undone / part of an undo; not invertible or across a final event (`not_invertible`); permission (`forbidden`); then dependents — and each dependent is checked the same way before the client is asked to confirm them.

### 2.7 Auto-extend (M1-03)

Evaluated by `DecideCommand` after the primary events, on a scratch copy, only when the timer is
running at that moment:

| Trigger | Fires when | Commands |
| --- | --- | --- |
| newLot | the command added a lot | `lot.add`, `queue.createLot` |
| leaderChange | `Leader(after) != Leader(before)` and `Leader(after) != ""` (ties make no leader, so a tie never extends) | all except `timer.*`, `auction.*`, `lots.clear`, `lots.replace`, `undo` |
| bid | a new bid entered the auction from outside | `queue.add` (M3: `BidReceived`) |

`remaining = EndsAt − now`; if `SkipAboveMs > 0 && remaining > SkipAboveMs` → no extension.
Otherwise extend by the **largest** fired rule (rules do not add up), as one
`TimerChanged{reason:"extend"}` with `Causation = 0`. Extensions are separate events and are not
undone together with the bid that triggered them.

---

## 3. Migration `backend/internal/migrations/sql/00003_auctions.sql` (engineer B)

```sql
-- Live auction core (M1). No viewer personal data in these tables: events and snapshots carry
-- participant ids and bid ids only (ADR-0004, ADR-0013).

-- +goose Up
CREATE TABLE auctions (
    id            uuid PRIMARY KEY,                       -- UUIDv7
    streamer_id   uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    name          text NOT NULL CONSTRAINT auctions_name_len CHECK (char_length(name) BETWEEN 1 AND 100),
    type          text NOT NULL CONSTRAINT auctions_type_format CHECK (
                      type IN ('games','movies','series','anime','videos','other')
                      OR type ~ '^custom:[a-z0-9-]{1,40}$'),
    type_label    text NOT NULL DEFAULT '' CONSTRAINT auctions_type_label_len CHECK (char_length(type_label) <= 40),
    status        text NOT NULL DEFAULT 'live' CONSTRAINT auctions_status_check CHECK (status IN ('live','ended')),
    created_at    timestamptz NOT NULL,
    ended_at      timestamptz,
    end_method    text CONSTRAINT auctions_end_method_check CHECK (end_method IN ('topBid','none')),
    winner_lot_id uuid,
    winner_name   text,                                   -- lot name (streamer data, not viewer data)
    winner_total  bigint,
    lot_count     integer,                                -- filled when ended
    bid_count     integer,
    total         bigint,
    final_seq     bigint,
    CONSTRAINT auctions_ended_consistent CHECK (
        (status = 'ended') = (ended_at IS NOT NULL AND end_method IS NOT NULL AND final_seq IS NOT NULL))
);
-- M1-12 and SPEC "Plans": one live auction per streamer on every plan (ADR-0012, revised).
CREATE UNIQUE INDEX auctions_one_live_per_streamer ON auctions (streamer_id) WHERE status = 'live';
CREATE INDEX auctions_ended_idx ON auctions (streamer_id, ended_at DESC, id DESC) WHERE status = 'ended';

-- Append-only event log (ADR-0004). data = the domain Event as JSON (envelope + payload).
CREATE TABLE auction_events (
    auction_id    uuid NOT NULL REFERENCES auctions (id) ON DELETE CASCADE,
    seq           bigint NOT NULL CONSTRAINT auction_events_seq_positive CHECK (seq > 0),
    type          text NOT NULL,
    at            timestamptz NOT NULL,
    actor_kind    text NOT NULL,
    actor_id      uuid,                                   -- NULL for system
    causation     bigint,
    client_cmd_id text CONSTRAINT auction_events_cmd_id_len CHECK (char_length(client_cmd_id) <= 64),
    touches       text[] NOT NULL DEFAULT '{}',           -- EntityRef.String()
    data          jsonb NOT NULL,
    PRIMARY KEY (auction_id, seq)
);
CREATE INDEX auction_events_actor_idx ON auction_events (auction_id, actor_id, seq);

CREATE TABLE auction_snapshots (
    auction_id uuid NOT NULL REFERENCES auctions (id) ON DELETE CASCADE,
    seq        bigint NOT NULL,
    v          smallint NOT NULL,                         -- snapshot format version, 1
    state      jsonb NOT NULL,                            -- auction.Auction as JSON
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (auction_id, seq)
);

CREATE TABLE auction_leases (
    auction_id     uuid PRIMARY KEY REFERENCES auctions (id) ON DELETE CASCADE,
    owner_instance text NOT NULL,
    owner_addr     text NOT NULL DEFAULT '',              -- used by Stage 2 forwarding
    epoch          bigint NOT NULL CONSTRAINT auction_leases_epoch_positive CHECK (epoch > 0),
    acquired_at    timestamptz NOT NULL,
    expires_at     timestamptz NOT NULL
);
CREATE INDEX auction_leases_owner_idx ON auction_leases (owner_instance);

CREATE TABLE streamer_settings (
    streamer_id uuid PRIMARY KEY REFERENCES streamers (user_id) ON DELETE CASCADE,
    version     integer NOT NULL CONSTRAINT streamer_settings_version_positive CHECK (version > 0),
    settings    jsonb NOT NULL,                           -- dto.Settings without version
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE saves (
    id           uuid PRIMARY KEY,
    streamer_id  uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    kind         text NOT NULL CONSTRAINT saves_kind_check CHECK (kind IN ('named','autosave','safety')),
    name         text NOT NULL CONSTRAINT saves_name_len CHECK (char_length(name) BETWEEN 1 AND 100),
    auction_type text NOT NULL DEFAULT 'other',
    type_label   text NOT NULL DEFAULT '',
    lots         jsonb NOT NULL,                          -- []SavedLot (no bid records, no nicknames)
    lot_count    integer NOT NULL,
    total        bigint NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX saves_named_name_key ON saves (streamer_id, lower(name)) WHERE kind = 'named';
CREATE UNIQUE INDEX saves_slot_key ON saves (streamer_id, kind) WHERE kind <> 'named';
CREATE INDEX saves_streamer_idx ON saves (streamer_id, updated_at DESC);

-- ADR-0013: messages are deleted with their auction. Nullable: M3 inbox bids exist before one.
ALTER TABLE bid_texts ADD COLUMN auction_id uuid REFERENCES auctions (id) ON DELETE CASCADE;
CREATE INDEX bid_texts_auction_id_idx ON bid_texts (auction_id) WHERE auction_id IS NOT NULL;

-- +goose Down
DROP INDEX bid_texts_auction_id_idx;
ALTER TABLE bid_texts DROP COLUMN auction_id;
DROP TABLE saves;
DROP TABLE streamer_settings;
DROP TABLE auction_leases;
DROP TABLE auction_snapshots;
DROP TABLE auction_events;
DROP TABLE auctions;
```

Participants need no schema change: manual keys are `name:<lower>` and `user:<uuid>`.

---

## 4. Engine (`internal/engine`, engineer B)

### 4.1 Layout

```
internal/engine/
  engine.go       Engine, Options, public API, registry (activation, singleflight per id)
  actor.go        actor goroutine: mailbox, batching, commit, publish, timer, idle unload
  store.go        Store interface + pgx implementation (all SQL below)
  lease.go        acquire, batched renew loop, release
  idem.go         clientCmdId LRU (10 min), seeded from auction_events on load
  view.go         domain state → dto.AuctionState / dto.Lot / dto.Bid (names + texts joined)
  diff.go         probe before/after each event → []dto.Op (§6.4)
  tail.go         ring of the last 1,000 events: domain Event + serialised dto.LiveEvent
  errors.go       exported errors
  testdata/ops/   golden fixtures for the client (§6.5)
```

Imports: `auction`, `httpapi/dto`, `realtime` (protocol types only), `platform/db`. Nothing imports
`engine` except `app` and `httpapi`.

### 4.2 Public API

```go
type Options struct {
    InstanceID     string
    LeaseTTL       time.Duration // 10 s
    RenewEvery     time.Duration // 3 s
    IdleAfter      time.Duration // 30 min
    Mailbox        int           // 256
    MaxBatch       int           // 64
    SnapshotEvery  int           // 200
    TailSize       int           // 1000
    IdemTTL        time.Duration // 10 min
    Entitlements   auction.Entitlements // M1: from config (MAX_BIDS_PER_AUCTION, MAX_LOTS_PER_AUCTION)
    NewID          func() string        // uuid.NewV7
    Now            func() time.Time
}

func New(pool *pgxpool.Pool, logger *slog.Logger, metrics *obs.Metrics, opts Options) *Engine
func (e *Engine) Start(ctx context.Context)            // lease renewal loop + idle sweeper
func (e *Engine) Drain(ctx context.Context) error      // §4.8

func (e *Engine) Create(ctx context.Context, userID string, req dto.CreateAuctionRequest) (dto.AuctionSummary, error)
func (e *Engine) Submit(ctx context.Context, userID, auctionID string, req dto.CommandRequest) (dto.CommandResult, error)
func (e *Engine) State(ctx context.Context, userID, auctionID string) (dto.AuctionState, error) // live: actor; ended: final snapshot
func (e *Engine) Table(ctx context.Context, userID, auctionID string) ([]auction.SavedLot, error)
func (e *Engine) Verify(ctx context.Context, userID, auctionID string) (dto.VerifyResult, error)
func (e *Engine) SettingsChanged(streamerID string, rules auction.TimerRules)

// realtime.Feed:
func (e *Engine) Subscribe(ctx context.Context, p realtime.Principal, auctionID string, afterSeq int64, s realtime.Subscriber) (cancel func(), err error)
```

Access in M1: the auction's `streamer_id` must equal `userID` → `auction.Actor{Kind: streamer, ID:
userID, Permissions: AllPermissions}`; otherwise `ErrForbidden`. Unknown id → `ErrNotFound`.

### 4.3 Submit path

1. Validate `clientCmdId` (`^[A-Za-z0-9_-]{1,64}$`) and `expectSeq ≥ 0` → `ErrBadRequest`.
2. `cmd, err := auction.DecodeCommand(req.Type, req.Payload)` (domain error passes through).
3. `a := registry.get(ctx, auctionID)` — activates if needed (§4.5). `ErrNotOwner` → retry acquire
   every 250 ms for up to 3 s (smooths blue/green handoff, no forwarding in M1), then `ErrUnavailable`.
4. Access check (§4.2).
5. Participants, outside the actor: `refs := auction.ParticipantRefs(cmd)` → upsert (SQL below) →
   `cmd = auction.BindParticipants(cmd, ids)`; resolve the actor's own `user:` participant (cached
   per actor). New names go into the envelope so the actor's name cache is updated before the diff.
6. Send the envelope to the mailbox with `select` on `ctx`; full → `ErrBusy` immediately.
7. Wait for the reply or `ctx.Done()`. A cancelled request may still commit; the client retries
   with the same `clientCmdId`.

```sql
INSERT INTO participants (id, streamer_id, source, source_user_key, nickname)
VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (streamer_id, source, source_user_key) DO UPDATE
   SET nickname = CASE WHEN participants.erased_at IS NULL THEN EXCLUDED.nickname ELSE participants.nickname END
RETURNING id, nickname;
```

### 4.4 Actor loop

One goroutine per live auction. Channels: `mailbox chan envelope` (cap 256, commands),
`ctl chan control` (cap 64: subscribe, unsubscribe, state/table/verify queries, settings,
participant-erased later), `time.Timer` for the deadline, idle ticker (1 min).

```
loop:
  select mailbox | ctl | timer.C | idle tick | stop
  batch: the received envelope + up to 63 more taken WITHOUT blocking (no artificial wait;
         under load, commands queue during the previous commit and form the next batch)
         timer fire → append ExpireTimerCommand() as a system envelope
  for each envelope:
     dup := idem.get(userID, clientCmdId)         → reply cached result, skip
     expectSeq != 0 && != state.Seq              → reply conflict{seq}, skip
     d, err := auction.DecideCommand(state, cmd, ctx{Now: now(), Log: tail+batch events, …})
     err                                         → reply err (cached in idem), skip
     for each event: probe → state.ApplyInPlace(e) → probe → ops (§6.4); collect
  commit(batch events, texts, autosave, summary change)        // one transaction, §4.6
  ok:      tail.append; idem.put; reply {firstSeq, seq} per command; publish ONE `events`
           message to every subscriber; rearm timer; maybe snapshot (§4.7)
  fenced:  reply unavailable to all; stop actor WITHOUT snapshot; registry forgets it
  db err:  reply unavailable to all; state is dirty → reload from DB (snapshot + events) before
           the next batch; if reload fails, stop the actor
```

- Apply is done **in place** on the live state; a failed commit reloads. (The README's "scratch
  copy" would deep-copy up to 10,000 bids per batch; commit failures are rare.)
- After every event the actor may run `auction.Check` in dev/test builds (`ENV=dev`); a violation
  is logged at error level and stops the actor.
- Subscribe and queries are served between batches, so a snapshot always matches a `seq` boundary.
- Timer: after load and after every commit, if `Timer.State == running` → `timer.Reset(EndsAt −
  now)` (≥ 0); otherwise stop it. A fire whose `EndsAt` moved yields no events (Decide returns
  none) and the timer is re-armed.
- Idle unload: no subscribers, no command for `IdleAfter`, timer not running → snapshot (if
  `seq > lastSnapshotSeq`), release lease, exit.

### 4.5 Activation (load)

1. Read `auctions` row: missing → `ErrNotFound`; `status = ended` → commands get `auction.CodeEnded`,
   subscribe/state are served from the final snapshot without an actor.
2. Acquire the lease (ADR-0003 statement, unchanged):

```sql
INSERT INTO auction_leases (auction_id, owner_instance, owner_addr, epoch, acquired_at, expires_at)
VALUES ($1, $2, $3, 1, now(), now() + $4::interval)
ON CONFLICT (auction_id) DO UPDATE
   SET owner_instance = EXCLUDED.owner_instance, owner_addr = EXCLUDED.owner_addr,
       epoch = auction_leases.epoch + 1, acquired_at = now(), expires_at = EXCLUDED.expires_at
 WHERE auction_leases.expires_at < now() OR auction_leases.owner_instance = EXCLUDED.owner_instance
RETURNING epoch;                                   -- no row → ErrNotOwner
```

3. Latest snapshot (`ORDER BY seq DESC LIMIT 1`, may be none) and events
   `WHERE seq > max(0, snapSeq − TailSize) ORDER BY seq`. Replay those after `snapSeq` with
   `ApplyInPlace`; keep the last `TailSize` as the tail (their `LiveEvent` JSON is rebuilt lazily on
   the first resume that needs it, with current names).
4. `auction.Check(state)`; failure → `ErrInternal`, error log, metric, no actor.
5. Names: `SELECT id, nickname FROM participants WHERE id = ANY($ids in state)`; texts:
   `SELECT bid_id, message FROM bid_texts WHERE bid_id = ANY($text keys)`.
6. Idempotency seed: events of the tail with `client_cmd_id IS NOT NULL AND at > now() − 10 min`
   → `(actor_id, client_cmd_id) → {firstSeq, seq}`. This keeps retries safe across a restart or deploy.
7. Settings → `TimerRules`; arm the timer (an `EndsAt` already in the past fires at once →
   `TimerEnded{endsAt}`, ADR-0010).

### 4.6 Commit transaction (fenced group commit)

```sql
BEGIN;
SELECT 1 FROM auction_leases
 WHERE auction_id = $1 AND owner_instance = $2 AND epoch = $3 FOR SHARE;   -- 0 rows → ROLLBACK, fenced
-- events: tx.CopyFrom("auction_events", seq, type, at, actor_kind, actor_id, causation,
--         client_cmd_id, touches, data)   -- data = json.Marshal(auction.Event)
INSERT INTO bid_texts (bid_id, streamer_id, auction_id, participant_id, message, received_at, expires_at)
     VALUES … ;                                   -- Decision.Texts; expires_at = received_at + 12 months
UPDATE auctions SET name=…, type=…, type_label=…, status=…, ended_at=…, end_method=…,
       winner_lot_id=…, winner_name=…, winner_total=…, lot_count=…, bid_count=…, total=…, final_seq=…
 WHERE id = $1;                                   -- only if SummaryOf(before) != SummaryOf(after)
INSERT INTO saves (…kind='autosave'…) ON CONFLICT (streamer_id, kind) WHERE kind <> 'named'
       DO UPDATE SET name=…, lots=…, lot_count=…, total=…, auction_type=…, type_label=…, updated_at=now();
                                                  -- only if a Decision.Autosave is set (last one wins)
-- if the batch ended the auction:
INSERT INTO auction_snapshots (auction_id, seq, v, state) VALUES (…);       -- final snapshot
DELETE FROM auction_snapshots WHERE auction_id = $1 AND seq < $finalSeq;
UPDATE auction_leases SET expires_at = now() WHERE auction_id = $1 AND epoch = $3;
COMMIT;
```

`FOR SHARE` makes a concurrent acquire (`ON CONFLICT DO UPDATE` takes a row lock) wait until this
batch commits, so a new owner always loads every committed event; the `(auction_id, seq)` primary
key remains the second guard (ADR-0003, revised). After an ending batch the actor publishes, then
exits; its subscribers keep their sockets and receive nothing further.

Lease renewal (every 3 s, one statement per instance):
`UPDATE auction_leases SET expires_at = now() + $ttl WHERE owner_instance = $me AND auction_id = ANY($ids)
RETURNING auction_id, epoch` — an actor missing from the result or with another epoch is stopped
(no snapshot). If renewal has failed for longer than `TTL − 3 s`, actors reply `unavailable` until
it succeeds. Release: `UPDATE auction_leases SET expires_at = now() WHERE auction_id=$1 AND
owner_instance=$me AND epoch=$e` (epoch kept, ADR-0010).

### 4.7 Snapshots

- Every 200 events: after commit, if `seq − lastSnapshotSeq ≥ 200` and no snapshot write is in
  flight → `state.Clone()` and write in a goroutine:
  `INSERT INTO auction_snapshots … SELECT … WHERE EXISTS (SELECT 1 FROM auction_leases WHERE
  auction_id=$1 AND owner_instance=$me AND epoch=$e)`, then keep the newest 3.
- Synchronously on idle unload and drain (same fenced insert), and inside the commit transaction
  at end (§4.6).

### 4.8 Shutdown (ordered drain, ADR-0010)

`app.Drain` becomes: readiness wait → **`engine.Drain`** → `hub.Drain` (1012) → workers → HTTP
servers → pool. `engine.Drain`: stop activations (`ErrUnavailable`), each actor rejects new
envelopes with `unavailable`, finishes its current batch, writes a snapshot, releases its lease and
exits; wait for all or `ctx`. Sockets close after that, so reconnecting clients find the lease free
on the new colour. In-flight HTTP commands get 503 and are retried by the client with the same
`clientCmdId`; the seeded idempotency map (§4.5 step 6) returns the original result if the old
colour had committed it.

### 4.9 Errors (engine → HTTP/WS)

| Source | Code | HTTP | Body extras |
| --- | --- | --- | --- |
| `auction.CodeInvalid` | `invalid` | 400 | — |
| `auction.CodeUnknownCommand` | `unknown_command` | 400 | — |
| `ErrBadRequest` (clientCmdId, body) | `bad_request` | 400 | — |
| `ErrNotFound` (auction) | `auction_not_found` | 404 | — |
| `ErrForbidden`, `auction.CodeForbidden` | `forbidden` | 403 | — |
| `auction.CodeNotFound` (lot/bid gone) | `not_found` | 409 | — |
| `auction.CodeConflict`, stale `expectSeq` | `conflict` | 409 | `seq` |
| `auction.CodeLimit` | `limit` | 409 | `limit: "bids"\|"lots"` |
| `auction.CodeEnded` | `ended` | 409 | — |
| `auction.CodeNotInvertible` | `not_invertible` | 409 | — |
| `auction.CodeDependents` | `dependents` | 409 | `seqs` |
| `ErrLiveAuctionExists` (create) | `live_auction_exists` | 409 | `auctionId` |
| `ErrHandleRequired` (create) | `handle_required` | 403 | — |
| `ErrBusy` (mailbox full) | `busy` | 503 + `Retry-After: 1` | — |
| `ErrUnavailable` (drain, DB, not owner, fenced) | `unavailable` | 503 + `Retry-After: 1` | — |
| anything else | `internal` | 500 | — |

### 4.10 Metrics (no per-auction labels)

`auc_actors_live` (gauge), `auc_actor_mailbox_depth` (histogram), `auc_actor_batch_size`,
`auc_event_commit_seconds`, `auc_commands_total{code}` (bounded set above),
`auc_lease_lost_total`, `auc_snapshot_writes_total`, `auc_actor_reloads_total`.

---

## 5. HTTP API (engineer B; DTOs in `internal/httpapi/dto`, TS via tygo)

All under `/api/v1`, session required (`auth.RequireUser`), JSON, `no-store`. The commands and saves
routes get a **1 MiB** body limit (mount them in their own chain; the group default stays 64 KiB).

| Method, path | Request | 2xx response | Errors |
| --- | --- | --- | --- |
| `POST /auctions` | `CreateAuctionRequest` | 201 `AuctionSummary` | 400 invalid · 403 handle_required · 409 live_auction_exists |
| `GET /auctions/current` | — | 200 `CurrentAuction` | — |
| `GET /auctions?status=ended&cursor=&limit=` | — | 200 `AuctionList` (newest first, limit ≤ 50, default 20) | 400 |
| `GET /auctions/{id}` | — | 200 `AuctionState` | 403 · 404 auction_not_found |
| `POST /auctions/{id}/commands` | `CommandRequest` | 200 `CommandResult` | §4.9 |
| `GET /auctions/{id}/verify` | — | 200 `VerifyResult` (rate-limited 1/10 s per user) | 403 · 404 |
| `GET /settings` | — | 200 `Settings` (defaults with `version: 0` if no row) | — |
| `PUT /settings` | `Settings` | 200 `Settings` (version+1) | 400 invalid · 409 conflict (`seq` = current version) |
| `GET /saves` | — | 200 `SaveList` | — |
| `GET /saves/{id}` | — | 200 `Save` | 404 not_found |
| `POST /saves` | `SaveWriteRequest` | 201 `Save` | 400 · 409 save_name_taken · 409 limit (`limit: "saves"`, 50 named) |
| `PUT /saves/{id}` | `SaveWriteRequest` | 200 `Save` (old content → safety slot) | 403 save_readonly (autosave/safety) · 404 · 409 save_name_taken |
| `DELETE /saves/{id}` | — | 204 (content → safety slot) | 403 save_readonly · 404 |

```go
// dto/auction.go (additions; existing Lot/Bid restructured)
type CreateAuctionRequest struct { Name string `json:"name"`; Type string `json:"type"` } // custom label resolved server-side from settings
type CurrentAuction struct { Auction *AuctionSummary `json:"auction" tstype:"AuctionSummary | null,required"` }
type AuctionSummary struct {
    ID, Name, Type, TypeLabel, Status string
    CreatedAt time.Time; EndedAt *time.Time `json:"endedAt,omitempty"`
    Winner *Winner `json:"winner,omitempty"`
    LotCount, BidCount *int `json:",omitempty"`; Total *int64 `json:"total,omitempty"` // ended only
}
type AuctionList struct { Items []AuctionSummary `json:"items"`; NextCursor string `json:"nextCursor,omitempty"` }
type CommandRequest struct {
    ClientCmdID string          `json:"clientCmdId"`
    Type        string          `json:"type"`
    Payload     json.RawMessage `json:"payload"`      // TS: unknown; typed via generated/commands.ts
    ExpectSeq   int64           `json:"expectSeq,omitempty"`
}
type CommandResult struct { Seq int64 `json:"seq"`; FirstSeq int64 `json:"firstSeq"` } // FirstSeq 0 = nothing changed
type VerifyResult struct { OK bool `json:"ok"`; Seq int64 `json:"seq"`; Problems []string `json:"problems"` }
// dto.go: ErrorBody gains optional Seq *int64, Seqs []int64, AuctionID string, Limit string;
// new Code* constants for every code in §4.9 and save_name_taken, save_readonly.
```

`Verify` runs `auction.Check` on the live state, replays the whole log from seq 1 into a fresh
state and compares it with the live state, and lists every lot whose total differs from its bid sum.
It exists so QA (and support) can prove the M1 "Done when" in production too.

---

## 6. WebSocket protocol and ops (engineer B; client by C)

### 6.1 `realtime/protocol.go` changes

| Direction | Message | Fields | Change |
| --- | --- | --- | --- |
| C→S | `subscribe` | `auctionId`, `afterSeq` (0 = no baseline) | unchanged |
| C→S | `unsubscribe` | `auctionId` | unchanged |
| S→C | `hello` | `serverTime`, `heartbeatMs` | unchanged |
| S→C | `snapshot` | `auctionId`, `seq`, `state: dto.AuctionState` | NEW |
| S→C | `events` | `auctionId`, `events: dto.LiveEvent[]` (consecutive seqs) | NEW, replaces `event` |
| S→C | `error` | `auctionId?`, `code`, `message` | codes: bad_request, auction_not_found, forbidden, unavailable, busy, rate_limited |
| S→C | `settings` | `version` | NEW: the user's settings changed, refetch |
| — | `subscribed`, `event` | — | REMOVED |

`ServerMessage` gains `State *dto.AuctionState`, `Events []dto.LiveEvent`, `Version int`; tygo for
`realtime` gets `frontmatter: 'import type * as dto from "./dto"'`. Close codes are unchanged
(1012 restart, 4008 resync, 4401, 4403, 1008).

**One `events` frame per commit batch** (not one frame per event): a 64-command batch can produce
~190 events and would overflow the 64-frame send queue and force a 4008 on every busy moment.

### 6.2 Subscribe and resume rules (served in the actor goroutine between batches)

| Case | Server sends |
| --- | --- |
| `afterSeq == 0`, or `afterSeq > seq`, or `afterSeq + 1 < tail.firstSeq` | `snapshot{seq, state}` |
| `tail.firstSeq − 1 ≤ afterSeq ≤ seq` | `events{events: afterSeq+1 … seq}` (may be empty: confirms the subscription) |
| ended auction (no actor) | `snapshot` from the final snapshot; nothing after |
| not allowed / missing / draining / mailbox full | `error{code}` |

After the first frame, every committed batch arrives as one `events` frame, in order. Hub changes:
`conn` implements `realtime.Subscriber{Enqueue([]byte)}`; `conn.handle(subscribe)` calls
`Feed.Subscribe(...)` and stores the returned cancel in `c.subs` (called on unsubscribe/close);
`Hub.Publish` and `byAuction` are removed (the actor owns its subscriber set); the `Authorizer`
option is dropped (the engine authorises); add `Hub.PublishUser(userID, msg)` for `settings`.

### 6.3 DTOs (`dto/live.go`)

```go
type AuctionState struct {
    Seq     int64       `json:"seq"`
    Auction AuctionMeta `json:"auction"`
    Timer   Timer       `json:"timer"`
    Lots    []Lot       `json:"lots"`    // server order
    Pending []Bid       `json:"pending"` // queue order (arrival); display sort is client-side
    Limits  Limits      `json:"limits"`
}
type AuctionMeta struct {
    ID, Name, Type, TypeLabel, Status string
    CreatedAt time.Time; EndedAt *time.Time `json:"endedAt,omitempty"`; Winner *Winner `json:"winner,omitempty"`
}
type Winner struct { LotID string `json:"lotId,omitempty"`; LotName string `json:"lotName,omitempty"`; Total, Effective int64; Method string }
type Timer struct {
    State          string `json:"state"`                    // stopped | running | paused
    EndsAtMs       int64  `json:"endsAtMs,omitempty"`       // running: deadline, Unix ms
    RemainingMs    int64  `json:"remainingMs"`              // stopped/paused
    RunMs          int64  `json:"runMs"`
    RunningSinceMs int64  `json:"runningSinceMs,omitempty"` // running
}
type Limits struct { MaxBids int `json:"maxBids"`; MaxLots int `json:"maxLots"` }
type LotHeader struct {
    ID string; Number int; Name string; Type string `json:"type,omitempty"`; Links []Link
    Pinned bool; LockedBP *int `json:"lockedBp,omitempty"`; Total int64; Effective int64
}
type Lot struct { LotHeader `tstype:",extends"`; Bids []Bid `json:"bids"` } // Go json flattens the embed
type Bid struct { // existing fields, plus:
    ParticipantID string `json:"participantId"`
    FromQueue     bool   `json:"fromQueue,omitempty"`
    // Amount stays *int64 (View amounts). Message joined by lookup key (§2.3), "" after retention.
}
type LiveEvent struct {
    Seq int64 `json:"seq"`; Type string `json:"type"`; At time.Time `json:"at"`
    Actor EventActor `json:"actor"`; Causation int64 `json:"causation,omitempty"`; Ops []Op `json:"ops"`
}
type EventActor struct { Kind string `json:"kind"`; ID string `json:"id,omitempty"` }
```

### 6.4 Ops vocabulary (exact)

```go
type Op struct {
    Op      string            `json:"op"`
    Auction *AuctionMeta      `json:"auction,omitempty"` // auction
    Timer   *Timer            `json:"timer,omitempty"`   // timer
    Lot     *Lot              `json:"lot,omitempty"`     // lot.add (with bids)
    Header  *LotHeader        `json:"header,omitempty"`  // lot.update
    LotID   string            `json:"lotId,omitempty"`   // lot.remove
    LotIDs  []string          `json:"lotIds,omitempty"`  // lot.order
    Where   string            `json:"where,omitempty"`   // bid.add: lot id or "pending"
    Index   *int              `json:"index,omitempty"`   // lot.add, bid.add
    Bid     *Bid              `json:"bid,omitempty"`     // bid.add
    BidID   string            `json:"bidId,omitempty"`   // bid.remove
    Names   map[string]string `json:"names,omitempty"`   // names
    State   *AuctionState     `json:"state,omitempty"`   // reset
}
```

| `op` | Fields | Client applies |
| --- | --- | --- |
| `auction` | `auction` | replace `meta` |
| `timer` | `timer` | replace `timer` |
| `lot.add` | `lot`, `index` | insert lot (with its bids) into the order at `index` (clamped) |
| `lot.update` | `header` | replace the header fields of an existing lot; keep its bids |
| `lot.remove` | `lotId` | delete the lot and its bids; remove from the order |
| `lot.order` | `lotIds` | replace the order (fallback; a permutation of existing ids) |
| `bid.add` | `where`, `index`, `bid` | insert into that lot's bids or the pending list at `index` (clamped) |
| `bid.remove` | `bidId` | remove the bid wherever it is; unknown id → ignore |
| `names` | `names` | set `nickname` of every bid whose `participantId` is a key (reserved for M5 erasure; not emitted in M1) |
| `reset` | `state` | replace the whole state (fallback) |

Ops of one event are applied in array order; then `seq = event.seq`.

**Server diff (per event, generic, no event-type switch):**

1. Before `ApplyInPlace(e)`, probe: for each touched lot its header and bid id list; for each
   touched bid its location (`lotId` / `pending` / absent), index and record. The actor also caches
   the lot order and `Effective` for all lots. Probe again after.
2. Emit in this order:
   `auction` (if meta changed) → `timer` (if changed) → `lot.remove` (lots gone) → `bid.remove`
   (touched bids that left a list that still exists) → `lot.add` (new lots, ascending index, with
   their bids) → `bid.add` (touched bids that entered a surviving list, per list, ascending
   after-index; bids inside a new lot are already in its `lot.add`) → `lot.update` (surviving lots
   whose header changed, **including untouched locked lots whose `effective` changed**) →
   `lot.order` only if the client order after these ops would differ from the server order.
   A touched bid in the same list with an unchanged record → no op.
3. If more than 500 ops would be emitted → a single `reset{state}` instead.

### 6.5 Golden fixtures (B produces, C consumes)

`backend/internal/engine/testdata/ops/*.json`, written by a Go test (`go test ./internal/engine
-run TestOpsFixtures -update`), one file per scenario: `{ "name", "before": AuctionState,
"events": LiveEvent[], "after": AuctionState }`. Required scenarios: add lot with amount; rename;
delete lot with queue bids; queue add/place/delete; create lot from bid; split; merge; lock with
other lots locked (effective changes); clear all; undo of clear; load (replace) and import
(append); timer start/pause/extend/ended; end auction; a >500-op `reset`. The frontend test reads
them with `fs.readFileSync` and asserts `applyOps(before, events) deep-equals after`.

---

## 7. Frontend contract (engineer C)

### 7.1 Realtime client (`shared/api/ws.ts`) changes

- `AuctionSubscriber` becomes `{ onSnapshot(state: AuctionState, seq), onEvents(events: LiveEvent[]),
  onError?, onForbidden? }`; `onResync`/`onSubscribed` are removed.
- Gap detection per element of `events`: `seq ≤ lastSeq` → skip; `seq ≠ lastSeq + 1` → resync.
- **Resync = `unsubscribe` + `subscribe` without `afterSeq`** (server sends a snapshot). No REST
  call. 4008 → reconnect, resubscribe with `afterSeq` (the server picks snapshot or replay).
- `settings` message → `options.onSettingsChanged(version)`.
- `http.ts`: keep the extra `ErrorBody` fields on `ApiError` (`seq`, `seqs`, `auctionId`, `limit`).

### 7.2 Stores

```ts
// features/auction/store.ts — useAuctionStore
interface LiveAuction {
  seq: number
  meta: AuctionMeta
  timer: Timer
  lotOrder: string[]
  lots: Record<string, Lot>       // immutable updates: a changed lot is a new object
  pending: Bid[]
  limits: Limits
}
state:   current: AuctionSummary | null; phase: 'idle'|'loading'|'none'|'live'|'ended'|'error';
         live: ShallowRef<LiveAuction | null>; connection: ConnectionStatus (from ws client)
getters: orderedLots, visibleLots(search, pinning, lotSort), totalAmount, sumEffective,
         chance(lotId), leaderId, bidCount, contributors(lotId), sortedPending(queueSort)
actions: load() (GET /auctions/current → subscribe), create(req), send(type, payload, opts),
         applySnapshot(state), applyEvents(events), leave()
```

- `features/auction/ops.ts`: pure `applyOps(state: LiveAuction, events: LiveEvent[]): LiveAuction`
  with structural sharing; the store holds it in a `shallowRef` (10,000 bids must not become deep
  reactive proxies).
- `features/auction/commands.ts`: `send()` creates `clientCmdId = crypto.randomUUID()`, POSTs,
  retries on network error / 503 `busy` / 503 `unavailable` with the **same** id (3 tries, backoff
  0.5/1/2 s, honour `Retry-After`), resolves `CommandResult`, rejects `ApiError`.
- `features/settings/store.ts` (server settings, `useSettingsStore`, refetch on `settings` message,
  PUT with `version`, 409 → refetch and tell the user); `features/settings/local.ts` (hotkeys;
  appearance stays in the existing `useTheme`).

**No optimistic UI.** State changes only from WS frames. While a command is in flight the control
shows a spinner/disabled state; the HTTP response is used for errors and for the `seq` of the
clear-all undo toast. The events usually arrive before the HTTP response.

**Timer display:** `useServerClock()` wraps `getRealtimeClient().serverNow()`. Running:
`remaining = max(0, endsAtMs − serverNow())`; paused/stopped: `remainingMs`. Tick every 250 ms,
display `ceil(remaining / 1000)` via `ATimer`. At 0 the UI shows 0:00 ("time's up" styling) and
waits for `TimerEnded`. Total time = `runMs + (running ? serverNow() − runningSinceMs : 0)`.

### 7.3 Screens and components (UI design: `docs/ui/auc — Twitch auction UI.html`)

| Story | Route / component (under `features/`) | Design section |
| --- | --- | --- |
| M1-05 | `/` → `auction/views/AuctionBoardView.vue` (replaces Home; Home moves to `/account`) | 1 · Auction board |
| M1-05 | `BoardTopBar` (name, type chip, total, connection pill, New auction, End auction, Spin wheel disabled "M2") | 1 |
| M1-05 | `LotTable`, `LotRow` (#, inline rename, type chip, total, chance, contributors, pin, lock, add cost, set amount, delete, drop target), `AddLotForm`, search in the table header | 1 |
| M1-05 | `ContributorsPopover` ("by {top} +N", per-person sums) | 1 |
| M1-05 | `TimerPanel` (start/pause/reset, −, +, +×2, click digits → `timer.set`) | 1 |
| M1-05 | `BidQueue`, `BidCard` (drag; New; To {lot} on exact name match; Random lot (client-side pick); Split; Delete), `AddQueueBidForm` (nickname, message, amount), queue sort | 1 |
| M1-05 | `ConnectionBanner` (reconnecting/unauthorized) | States |
| M1-06 | `SplitBidDialog` + pure `split.ts` parser; `MergeLotsDialog` | 2 · Split bid; merge: not designed |
| M1-07 | `LockPercentPopover` (2-decimal %, sends `lockedBp`) | 1 |
| M1-08 | `EndAuctionDialog` (top lot, tie → pick one of the tied, "end without winner"); `history/HistoryListView.vue` (`/history`), `history/AuctionResultView.vue` (`/history/:id`, read-only table) | 1; history: not designed for private view |
| M1-09 | `NewAuctionDialog` (name, type incl. custom; 409 → "one live auction at a time" with a link to it) | States (plan limit) |
| M1-10 | `SavesDialog` (named/autosave/safety; save current, overwrite, load replace/append, delete, export), `ImportLotsDialog` (file, pasted list, CSV with column pick), pure `lotsFile.ts` | not designed |
| M1-11 | `/settings` → `settings/SettingsView.vue`: Timer, Auction display, Auction types, Appearance (theme + accent palette, local), Hotkeys (local), Account (from Home) | 7 · Settings |
| M1-12 | limit messages from `limit` errors and `limits` in state | States |
| M1-13 | every string in `shared/i18n/messages/{en,ru}.ts`; enable `vue/no-bare-strings-in-template` for `src/features/**` | — |

Interaction rules: drag-and-drop is HTML5 DnD with a keyboard alternative ("Place in lot…" menu on
the card). Animations off above 100 lots (SPEC). "Hide amounts" blurs lot and bid values on this
client only. Lots are displayed sorted by `display.lotSort` (`amount` = effective desc, ties by
number; or `number`), pinned first when `display.pinning`.

Split parser (`split.ts`, suggestions only; the server validates sums): rows separated by `,` `;`
or newlines. `30 Game A` → amount; `25% Game A` → percent (converted with largest-remainder
rounding so Σ = bid amount); `Game A / Game B` (no numbers) → even split, remainder to the first
rows; `#15` → lot number 15. Names match lots case-insensitively by exact name. Apply is disabled
until every row has a lot, there are ≥ 2 rows and Σ = bid amount.

Default hotkeys (local, rebindable, ignored while typing in an input): `Alt+S` start/pause,
`Alt+R` reset, `Alt+=` +step, `Alt+-` −step, `Alt+D` +2×step, `Alt+N` focus add lot, `Alt+F`
focus search, `Alt+Q` to the first bid's button, or manual queue entry when none waits. The board's
hover titles name them (`shortcuts.ts`).

---

## 8. Settings, saves, import and export

### 8.1 Settings (M1-03, M1-09, M1-11)

```go
type Settings struct {                       // GET/PUT /api/v1/settings
    Version      int                 `json:"version"`
    Timer        TimerSettings       `json:"timer"`
    Display      DisplaySettings     `json:"display"`
    AuctionTypes []CustomAuctionType `json:"auctionTypes"` // ≤ 20
}
type TimerSettings struct {
    InitialMs            int64      `json:"initialMs"`   // 1 s..24 h, default 600000
    StepMs               int64      `json:"stepMs"`      // 1 s..1 h, default 60000 (client uses it for ±)
    ExtendOnNewLot       ExtendRule `json:"extendOnNewLot"`       // default off, 30 s
    ExtendOnLeaderChange ExtendRule `json:"extendOnLeaderChange"` // default off, 30 s
    ExtendOnBid          ExtendRule `json:"extendOnBid"`          // default off, 30 s
    SkipAboveMs          int64      `json:"skipAboveMs"` // 0..24 h, 0 = never skip, default 120000
    ShowTotalTime        bool       `json:"showTotalTime"`
}
type ExtendRule struct { Enabled bool `json:"enabled"`; Ms int64 `json:"ms"` } // 1 s..10 min
type DisplaySettings struct {
    ShowChances bool   `json:"showChances"` // default true
    HideAmounts bool   `json:"hideAmounts"` // default false
    Pinning     bool   `json:"pinning"`     // default true
    QueueSort   string `json:"queueSort"`   // oldest|newest|lowest|highest, default oldest
    LotSort     string `json:"lotSort"`     // amount|number, default amount
}
type CustomAuctionType struct { ID string `json:"id"`; Name string `json:"name"` } // id [a-z0-9-]{1,40}, unique; name 1..40
```

- Stored server-side (`streamer_settings`) because the actor applies timer rules and the streamer
  uses several browsers. Missing fields are filled with defaults on read, so adding fields is safe.
- `PUT` validates, bumps `version`, then calls `engine.SettingsChanged(streamerID,
  rules)` (mapped: disabled rule → 0 ms) and `hub.PublishUser(userID, settings{version})`.
- Browser-local (`localStorage`): theme and accent palette (existing `auc.theme`, `auc.palette`),
  hotkeys (`auc.hotkeys`). Losing them on a browser reset is acceptable (SPEC notes the same split).
- Auction types: built-ins `games, movies, series, anime, videos, other` (labels from i18n);
  custom → `type = "custom:<id>"`, `typeLabel` copied into the auction at create/change so history
  survives deleting the custom type. Lots inherit the auction type (lot type editing is M6).

### 8.2 Saves (M1-10)

| Slot | Written by | Readable | Writable |
| --- | --- | --- | --- |
| named (≤ 50, unique name per streamer, case-insensitive) | `POST`/`PUT /saves` | yes | yes |
| autosave (one) | engine, in the commit tx: the table **before** `lots.clear`/`lots.replace{replace}`, and the final table at `auction.end` | yes | no |
| safety (one) | saves handler, same tx: the previous content of a named save that is overwritten or deleted | yes | no |

- A save stores the **lot table only**: `SavedLot{name, amount, type?, links?, pinned?, lockedBp?}`
  where `amount` = lot total. No bid records and no nicknames, so saves hold no viewer data.
- `SaveWriteRequest{name, lots?: SavedLot[], fromAuctionId?: string}` — exactly one of `lots` and
  `fromAuctionId`; `fromAuctionId` uses `engine.Table` (the streamer's own auction).
- **Load** = the client fetches `GET /saves/{id}` and sends `lots.replace{mode, reason:"load",
  sourceName, lots}`. In event terms: one `LotsReplaced` event; paid/queue bids of removed lots go
  back to the queue, manual bids are discarded, each loaded lot with an amount gets one manual bid
  by the loader. It is logged and undoable (`undo{seqs:[seq]}`), and the previous table is also
  in the autosave slot. A load is never final.
- Loading into an ended auction is refused (`ended`); the client creates a new auction first.

### 8.3 Export and import (client-side files)

```go
type LotsFile struct {                     // dto; the exported .json file
    Format      string     `json:"format"`  // "auc.lots"
    Version     int        `json:"version"` // 1
    ExportedAt  time.Time  `json:"exportedAt"`
    Name        string     `json:"name"`
    AuctionType string     `json:"auctionType"`
    TypeLabel   string     `json:"typeLabel,omitempty"`
    Lots        []SavedLot `json:"lots"`
}
```

- Export: from the live table (`TableOf` equivalent in the client from the store) or from a save;
  file name `auc-lots-{slug}-{yyyy-mm-dd}.json`. No server endpoint.
- Import: file (`LotsFile`, unknown `format`/`version` → error), pasted list (one lot per line,
  `name` or `name,amount`; amount defaults to 0) or CSV (RFC 4180 quoting, optional header, pick
  the name and cost columns; costs accept spaces and thousands separators). The result goes either
  to `POST /saves {name, lots}` or to `lots.replace{mode, reason:"import"}`. Bounds are those of
  `lots.replace`; the server validates again.
- Full "state transfer" (pending bids, settings, archive) from SPEC is not in M1.

---

## 9. Work split and interfaces

### 9.1 File ownership (nobody edits another engineer's files; ask instead)

| Engineer | Owns |
| --- | --- |
| **A — domain** | `backend/internal/auction/**` |
| **B — backend platform** | `backend/internal/{engine,realtime,httpapi,app,config,migrations}/**`, new `backend/internal/{settings,saves}/**`, `backend/tygo.yaml`, `backend/cmd/**`, `frontend/src/shared/api/generated/**` (generated, committed by B), `Makefile` targets |
| **C — frontend** | `frontend/**` except `generated/` |

### 9.2 Interfaces and order

| Interface | Producer → consumer | First PR (day 1–2) |
| --- | --- | --- |
| `auction` exported API (§2.4), `wire.go` (§2.5), events JSON (§2.6) | A → B | A merges `wire.go` + every exported signature with stub bodies returning `invalid "not implemented"`; existing commands keep working |
| `generated/commands.ts` (tygo of `auction/wire.go`) | A (Go) → B (generate) → C | B adds the tygo package entry and commits the TS |
| DTOs (§5, §6.3, §8), protocol (§6.1) → `generated/dto.ts`, `generated/realtime.ts` | B → C | B merges DTO + protocol types with handlers returning 501 |
| Ops fixtures (§6.5) | B → C | B commits 3 hand-written fixtures first, generated ones replace them |
| `GET /verify` | B → QA | with M1-04 |

Until B's endpoints work, C develops against a fake: `features/auction/__fixtures__/` states and a
mock realtime client feeding the golden fixtures.

### 9.3 Deliverables per story

| Story | A (domain) | B (platform) | C (frontend) |
| --- | --- | --- | --- |
| M1-01 | model changes; `AuctionCreated`/`Create`; `DecodeCommand`, `DecideCommand`, `Decision`; participant refs; `Check` extended (total ≥ 0, lock sum < 10000, FromQueue rule); `SummaryOf`, `TableOf` | migration 00003; engine skeleton (registry, actor, lease, store, load/replay, commit, snapshots, idempotency); `Create`; `POST /auctions`, `GET /auctions/current`, `GET /auctions/{id}`; app wiring + drain step | store skeleton, `NewAuctionDialog`, empty board state |
| M1-02 | lot.add/rename/delete/addCost/setAmount/pin, bid.remove, queue.add/place/createLot/delete; BidQueued, BidMoved, LotPinned + inverses | `POST /commands`, participant upsert, `bid_texts`, error mapping | `LotTable`, `AddLotForm`, `BidQueue`, `BidCard` (drag), `AddQueueBidForm`, `commands.ts` |
| M1-03 | timer commands/events, auto-extend, `ExpireTimerCommand`, `TimerRules` | actor timer, `internal/settings` + `GET/PUT /settings`, `SettingsChanged`, `PublishUser` | `TimerPanel`, `useServerClock`, settings Timer section |
| M1-04 | touches completeness (property test) | protocol, Feed, diff + ops, tail, resume, fixtures, tygo | `ws.ts` changes, `ops.ts`, `ConnectionBanner`, fixture tests |
| M1-05 | `Effective`, `Leader` | `effective` in DTOs | full board: search, pin, chances, contributors |
| M1-06 | split, merge, `SplitReverted`, `MergeReverted` | — (generic) | `SplitBidDialog`, `split.ts`, `MergeLotsDialog` |
| M1-07 | lock, `LotLockChanged`, unlock on manual edit | effective changes in diff | `LockPercentPopover` |
| M1-08 | `auction.end`, `AuctionEnded` (final), winner | end handling in commit (row, final snapshot, release, unload); ended reads; `GET /auctions?status=ended` | `EndAuctionDialog`, `/history`, `/history/:id` |
| M1-09 | auction.rename/setType, type validation | custom type check against settings on create | type picker, custom types in settings |
| M1-10 | `lots.clear`, `lots.replace`, `LotsReplaced`, `Autosave`, `Undo` via `DecideCommand` | `internal/saves` + endpoints, autosave/safety writes | `SavesDialog`, `ImportLotsDialog`, `lotsFile.ts`, clear-all + undo toast |
| M1-11 | — | — | settings Appearance + Hotkeys, `useHotkeys` |
| M1-12 | `MaxLots`, `MaxBidAmount`, cap checks, `Error.Limit` | partial unique index + 409; `MAX_BIDS_PER_AUCTION`, `MAX_LOTS_PER_AUCTION` config (dev can lower them) | limit messages, "one live auction" state |
| M1-13 | — | — | en/ru for everything; lint rule |

---

## 10. Test plan and acceptance

### 10.1 Automated (in CI)

- **A:** for every invertible event type, property test `undo(Apply(s, e)) ≈ s` (existing
  `normalize`); random command sequences with `Check` after every event; **touches completeness**:
  for random commands, every lot/bid whose value or location differs before/after is in touches;
  event JSON round trip and "no personal data" test extended to new events; `DecodeCommand` rejects
  unknown types, internal names (`restoreLot`, `expireTimer`, …) and unknown fields; table tests
  for `Effective` (incl. U = 0, Σbp near 10000, rounding), auto-extend (each trigger, skip limit,
  ties), timer transitions.
- **B:** engine tests on a real Postgres (`dbtest`): restart = new engine on the same DB reproduces
  state; fencing (two engines, second acquires after TTL, first's commit fails and its actor stops);
  idempotent retry after restart returns the same `seq`; 10,000-bid cap; second live auction → 409;
  resume inside/outside tail; slow subscriber → 4008; drain releases leases and writes snapshots;
  ops fixtures; DTO privacy test extended to `LiveEvent`/`Op`.
- **C:** `applyOps` against every fixture; split parser and CSV/list parser tables; store reacts
  to snapshot/events/resync; i18n key parity (existing test).

### 10.2 QA in a real browser (`make dev`; Chrome + Firefox; desktop 1440×900)

Use `GET /api/v1/auctions/{id}/verify` (open it in a tab) wherever "verify" appears; it must return
`"ok": true`. For limit tests start the backend with `MAX_BIDS_PER_AUCTION=20 MAX_LOTS_PER_AUCTION=10`.

| Story | Steps | Pass when |
| --- | --- | --- |
| M1-01 | Log in, create auction "Test" (Games). Add 3 lots. Reload page. | Same lots, numbers #1–#3; verify ok |
| M1-02 | Add lot with amount 100; rename it; add cost 50; set amount to 120; add queue bid (nick "viewer_one", msg "silksong pls", 300); drag it onto a lot; add another queue bid and "New" (lot created from it, name prefilled from message, editable); delete a queue bid; delete a lot that holds a queue bid; remove a manual bid | Totals update in place; deleted lot's queue bid is back in the queue; contributors popover shows "viewer_one 300"; every action visible in a second tab; verify ok |
| M1-03 | Start timer; pause; ±step; +×2; click digits and type 1:30; reset. Enable "extend on new lot 30 s, skip above 2 min"; with 1:00 left add a lot; with 3:00 left add a lot. Let the timer run out. | Timer never jumps between tabs (≤ 0.3 s apart); extension only in the first case; at 0 both tabs show time's up; auction is still live |
| M1-04 | Two tabs open. In tab A add 5 lots quickly; in tab B drag bids. DevTools → Network → offline tab B for 20 s while A keeps editing; back online. Then stop the backend for 10 s and start it. | B shows the reconnecting banner and catches up without a full reload; after the restart both tabs match; verify ok |
| M1-05 | 30 lots; search by name and by `#12`; pin two lots; switch pinning off in settings; toggle show chances; queue sort newest/highest | Search filters; pinned on top only when pinning on; chances sum to ~100 % (2 decimals); queue order follows the setting |
| M1-06 | Queue bid 100 with message "30 Game A, 70 Game B" (both lots exist) → Split → suggestions prefilled → apply. Try a split that sums to 90. Split `50% A, 50% B`, `A / B`, `50 #1, 50 #2`. Merge two lots into a third. | Apply disabled at 90; parts show in both lots with the same nickname; merged lot total = sum of the three; no bid lost (counts in popover); verify ok |
| M1-07 | Lots A=100, B=300. Lock A at 50 %. Add 100 to B. Try to lock B at 60 %. Add cost to A. | After the lock: A effective 300 (U=300 × 50/50), chances 50.00/50.00; after +100 on B: A effective 400, still 50/50; locking B at 60 % rejected (sum ≥ 100 %); add cost on A unlocks it (chances follow totals again); A's total always = sum of its bids |
| M1-08 | End auction: top lot shown; confirm. Try any command in the old tab. Create a new auction. Open `/history`. | Ended auction read-only in both tabs; commands refused; new auction allowed; history lists the old one with its winner; second live auction attempt from another tab → "one live auction at a time" |
| M1-09 | Create a custom type "Board games"; create an auction with it; rename auction; change type | Type chip shows the label; history keeps the label after deleting the custom type |
| M1-10 | Save table as "Friday"; clear all → undo from toast; clear all again; load "Friday" (replace); load in append mode; overwrite "Friday"; delete it; open safety and autosave; export to file; import the file; import a CSV choosing columns; paste a list | Undo restores lots and queue bids exactly; queue bids returned on clear; autosave holds the table before the last clear/load; safety holds the deleted save; exported file re-imports identically; verify ok after each step |
| M1-11 | Change theme and accent; rebind start/pause to `Alt+P`; reload; open in another browser | Local settings persist in this browser only; server settings (timer, display) follow the account |
| M1-12 | With the lowered limits: add bids until 20; add lots until 10 | Clear "limit of 20 bids / 10 lots" message; nothing partially applied |
| M1-13 | Switch to Russian on every M1 screen and dialog; trigger every error above | No English text left; long Russian strings do not break the layout at 1440 px |

**M1 "Done when" (all three must pass on the same build):**

1. **Two tabs live:** tabs A and B on `/`. Every command in §2.5 issued in A appears in B within
   1 s without reload, and vice versa; timers agree within 0.3 s.
2. **Restart loses nothing:** with a running timer, 20 lots and queue bids, (a) `make dev` restart
   of the backend (graceful), (b) `kill -9` of the backend process. After each, both tabs show the
   identical state, every action that showed success before the restart is present, the timer
   neither reset nor paused (if it expired during the outage it shows time's up and `TimerEnded`
   is logged once), verify ok.
3. **Totals:** after a session using every command (incl. split, merge, lock, clear + undo, load,
   import), verify returns ok and, for five random lots, the contributors popover sum equals the
   lot total.

---

## 11. Open points

> **Decided by the product owner (2026-11-21):** OP-1 negative manual adjustment bids, as
> proposed · OP-4 ending without a winner is allowed and stays private · OP-5 saves keep lot
> names and totals only · OP-12 one live auction for every plan. The other points stand as
> proposed (OP-2, OP-6, OP-13, OP-17 accepted by the team lead as defaults).

Decisions I made that go beyond or against the brief, for the team lead / product owner:

| # | Point | Proposal in this doc | Who |
| --- | --- | --- | --- |
| OP-1 | `lot.setAmount` lowering a total needs a **negative manual bid** (keeps R1) | allowed for `source: manual` only; lot total must stay ≥ 0. Alternative: forbid lowering below the sum of paid bids | product |
| OP-2 | No lot cap existed | `MaxLots = 2,000` per auction (abuse bound like the 10,000 bids) | product |
| OP-3 | Manual queue entries were discarded with their lot under the old `DeleteLot` rule | new `Bid.FromQueue`: queue entries return to the queue like paid bids | lead |
| OP-4 | Ending with no winner | `auction.end{winnerLotId: null}` ends it with method `none` (abandon); shown in private history; proposed never shown on public pages (M5) | product |
| OP-5 | Saves hold lot totals, not contributor records | loading creates one manual bid per lot by the loader; contributors are not restored | product |
| OP-6 | Autosave meaning | table before the last clear/load and the final table at end (not a periodic timer) | product |
| OP-7 | Decision 4 refinement | events are sent **batched per commit** (`events` frame); `subscribed` and `event` messages removed | lead |
| OP-8 | Decision 3 refinement | response is `{seq, firstSeq}` (undo toast needs the first seq); optional `expectSeq` kept | lead |
| OP-9 | Decision 2 refinement | no artificial 5 ms wait: a batch is whatever is queued (≤ 64) when the previous commit ends; apply in place, reload on commit failure | lead |
| OP-10 | Fencing check | `SELECT … FOR SHARE` on the lease row at the start of the commit tx instead of `INSERT … WHERE EXISTS` (closes the acquire-during-commit window) | lead (ADR-0003 revised) |
| OP-11 | M1 handoff without forwarding | `Submit` retries the lease for up to 3 s during blue/green, then 503; clients retry with the same id | lead |
| OP-12 | One live auction for Pro | SPEC "Plans" says 1 for both plans; ADR-0012 said unlimited for Pro → revised to the partial unique index | product, confirm |
| OP-13 | "Add to random slot" | random lot picked in the browser (not fairness-critical, unlike the wheel) | product |
| OP-14 | Not in M1 | settings presets, full state transfer, lot type editing, return-a-bid-to-queue from a lot, timer undo in the UI, rules panel, links/trailers, compact view | lead |
| OP-15 | UI design gaps | no designs for saves/import dialogs, new-auction dialog, merge dialog, private history list, hotkeys settings; C builds them from design-system components; a design pass is welcome | design |
| OP-16 | Orphan participants | a command rejected after the participant upsert leaves a `participants` row with no bid; harmless, covered by erasure; a cleanup job can come with M5-10 retention | lead |
| OP-17 | Chance rounding | chances are rounded per lot to 2 decimals and may not sum to exactly 100.00 % (same as the original) | product |
| OP-18 | Auction statuses | ADR-0002 lists `draft/live/ended/archived`; M1 uses `live/ended` only | lead |

## 12. Changes after code review and QA (2026-11-21)

These amend the sections above; where they conflict, this section wins.

| Area | Change |
| --- | --- |
| Ending (§2.5, M1-08) | Product owner: an auction cannot end while bids wait in the queue. `auction.end` (with a winner or `winnerLotId: null`) is refused with `queue_not_empty`, HTTP 409, and the number of waiting bids in the error body's `count`. Nothing carries over to the next auction. `winnerLotId` is a required key (`null` = end without a winner). |
| Text input (§2.5) | Names, nicknames and messages refuse NUL, C0/C1 controls (messages keep line breaks), bidi overrides/isolates and names that are empty without invisible characters. Links must parse as http(s) with a host; `kind` is `[a-z0-9_-]{1,32}`. |
| Lot names from bids | "New lot" pre-fills the name from the bid message; once the streamer confirms it, it is auction content like any typed lot name and stays in the event log. Listed for the M8 GDPR review. |
| Hide amounts (§8.1) | Also hides chance percentages, chance bars and the leader card's amount — they reveal the standings. |
| Rate limits (§4.9) | Per auction: `lots.clear` and `lots.replace` share a bucket (burst 10, then 1 per 3 s); `undo` has its own (burst 20, then 1 per s), and each successful clear/replace earns an undo credit so it can be undone. Over the limit: HTTP 429 `rate_limited`, never retried automatically by the client. |
| Engine memory (§4.4) | The in-memory tail has a byte budget (16 MiB, at least 100 events kept); `reset` events keep no live JSON, so a resume across one gets a snapshot. `/verify` streams the replay. Idempotency entries expire by age (10 min), bounded at 20,000 per auction. |
| WebSocket (§6.1) | New user message `{"type":"auction","auctionId","status":"live"\|"ended"}` sent to all the streamer's sockets on create and end. Subscribes are limited per socket (1/s, burst 8 → `error{rate_limited}`); send queues are bounded by bytes (8 MiB → close 4008) as well as count; at most 10 sockets per account (upgrade 429); sessions are re-checked on every ping, an ended session closes with 4401 (≤ ~55 s). A non-drain actor failure sends `error{unavailable}`; clients resubscribe with backoff. |
| Client liveness (§7.1) | The server's heartbeat is a protocol ping the page cannot see, so after `heartbeatMs` of silence the client re-subscribes one auction with `afterSeq` and reconnects if nothing arrives within 10 s. An app-level `{"type":"ping"}` → `{"type":"pong"}` exists since the M3 review fixes (sockets held without a subscription probe with it). |
| Migrations (§3) | `00004_integrity.sql` (M0 review) may be applied before `00003_auctions.sql` on databases migrated from main first; goose runs with out-of-order allowed. The two are independent. |

### 12.1 Changes from the M1 code review (2026-11-21)

Fixes for [`docs/reviews/m1-code-review.md`](../reviews/m1-code-review.md), verified against the code after M2.

| Area | Change |
| --- | --- |
| Undo (§2.6) | Permission follows the originating command (see §2.6); paid bid arrivals are never invertible; dependents are checked before the client is asked to confirm them. |
| Strict commands (§2.5) | Required keys: `lot.lock` `lockedBp` (`null` unlocks), `lot.setAmount` `amount`, `timer.set` `remainingMs`, `lot.pin` `pinned`, `auction.end` `winnerLotId`; top-level keys must match the wire names exactly (case-sensitive). |
| Rate limits (§4.9) | Besides clear/replace and undo buckets: any event over 64 KiB (e.g. deleting or merging a lot with many bids) takes a heavy token; undo credits are earned only after a heavy command commits and refunded if a batch fails. Over the limit: 429 with `Retry-After`. |
| Saves (§8.2) | Saves use the same validation as `lots.replace` (`auction.ValidateSavedLots`): names and links follow the domain text rules; per-lot amount up to MaxBids × MaxBidAmount; over the lot or bid limit → 409 `limit`. Oversized bodies → 413 everywhere. |
| Engine | Load fetches names and messages for every bid in the tail; idempotency keys a whole command under its submitter (`auction_events.client_user_id`, migration 00007); no reads or activations while leases are unhealthy; a slow load keeps renewing its lease; transient DB errors → 503 + `Retry-After`. |
| Migrations | 00006 adds integrity constraints `NOT VALID`, 00008 validates them without blocking writes (safe for a rolling deploy). |
| Hide amounts (§8.1) | Masks amounts and chances everywhere in the streamer UI, incl. history and the own wheel list (with a local "Show amounts" switch for editing); stays masked until settings load; a notice with Retry explains it when settings fail. |
| Settings (§8.1) | `/settings` listens for remote changes; "Keep my changes" is a three-way merge (only this tab's changed fields win); a 409 on Save keeps the user's edits. |
| Accessibility | Focus moves into popovers when they open and back to the trigger on Escape; focus recovery follows deleted rows and the last queue card. |
| M3 follow-up | `/webhooks/` currently shares the public per-IP limiter; Twitch EventSub sends from a few shared IPs, so M3 needs a dedicated limiter after the signature check. |
