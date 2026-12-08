# ADR-0004: Append-only event log with compensating undo, rollback-to-seq and snapshots

Status: accepted · Date: 2026-11-17 · **Revised 2026-11-17** (personal data out of event payloads;
see note at the end)

## Context

SPEC "Moderators → Action history and rollback" requires: every change recorded with actor,
time, before and after; undo of one action (with dependent events shown and reverted together);
roll back to a point, which is itself logged and undoable; filtering by person and type; real-time
actor badges. The original's actions log list (lot added/renamed/re-priced/deleted, lots replaced,
auction cleared, bid processed/split/edited/deleted, reward status changed) must be covered.

## Decision

**Event sourcing for the live auction only.** The event log is the source of truth while an
auction is live; read models for history/dashboard are projections written when it ends (and
updated for later edits such as hiding an auction).

Event envelope:

```text
seq           int64      gap-free per auction, assigned by the actor
type          string     LotAdded, LotRenamed, BidPlaced, BidSplit, LotsMerged, TimerStarted, ...
at            timestamp  server time
actor         {kind: streamer|moderator|system|integration, id}
payload       json       the change, including the BEFORE values needed to invert it
touches       []EntityRef  lots/bids/timer/settings the event reads or writes
causation     seq?       for UndoApplied / RolledBack / auto-actions caused by another event
```

Rules:

- **Events are facts, never edited or deleted.** Undo appends new events.
- **No personal data inline.** Payloads (and snapshots) carry `participant_id` and `bid_id`, never
  the nickname or the bid message; those live in `participants` and `bid_texts` (ADR-0002) and are
  joined in when building DTOs. This keeps the log immutable while a GDPR erasure replaces the
  nickname with "Anonymous" and deletes the message in one place (ADR-0013). Free-text the
  streamer or moderators type (lot names, a manual bid's name typed by a moderator) is not viewer
  data and stays inline — except a manual bid's nickname, which also goes through `participants`.
  The single sanctioned exception to immutability is the erasure job's **redaction pass** over
  denormalised copies (old snapshots, River job args, read models), which it logs.
- **Invertibility.** Every user-visible event type has `Invert(e) []Command` in the domain package,
  using the `before` values stored in the payload (e.g. `LotRenamed{lot, from, to}` →
  rename back). Events that are not invertible (e.g. `WinnerConfirmed`, `RefundsIssued` to Twitch)
  are marked `final` and block undo/rollback across them.
- **Undo one action (event E).** Dependents = later, not-yet-undone events whose `touches`
  intersect E's `touches` (transitively). If empty: append `UndoApplied{target:E}` with the
  inverse changes. If not: the client gets the dependent list and must confirm undoing them
  together; the actor then applies the inverses in reverse `seq` order as one batch with one
  `UndoApplied{targets:[...]}`. Validation runs against current state, so an undo that is no longer
  valid (e.g. lot already deleted by a later independent action) fails with an explanation.
- **Permission.** Undoing your own events needs the permission of the original action; undoing
  others' needs *Undo others* (checked by the actor).
- **Roll back to seq N.** The actor computes `state(N)` (nearest snapshot ≤ N, replay to N),
  diffs it against the current state and appends one `RolledBack{toSeq:N, fromSeq:current,
  diff}` event whose payload is the full diff (so it is invertible: undoing it re-applies the
  reverse diff). Rollback across a `final` event is refused. Incoming bids that arrived after N
  are **not discarded**: rollback moves them back to the pending queue (money was paid; bids are
  never lost).
- **Snapshots** every 200 events, at unload and at end; loading = snapshot + tail replay. Old
  snapshots of ended auctions are pruned to the last one.
- **Deterministic replay.** `Apply` is pure; anything random (wheel spin, random lot) is decided
  by the actor and recorded in the event payload (`WheelSpun{seed or random.org ticket, winner}`),
  never recomputed during replay.
- **Log UI** reads events from the actor's in-memory tail (last 1,000) or from
  `auction_events` with `WHERE auction_id=$1 AND actor_id=$2 AND type = ANY($3)` — indexes on
  `(auction_id, actor_id, seq)`.

## Alternatives considered

- **State table + audit log** (mutate rows, write an audit trail): simpler reads, but rollback to
  a point requires reconstructing state from audit rows anyway, and concurrent edits need row locks.
- **Command log with re-execution** (undo = drop command and replay the rest): elegant, but replay
  results change when earlier commands disappear (lot numbers, auto-placement), which confuses
  moderators and breaks the "bids are never lost" rule.
- **Full-state versioning per change** (store a snapshot after every event): trivial rollback,
  but 500-lot auctions with bid arrays make each version large; storage and write amplification
  grow with lot count × events.

## Consequences

- Every domain change requires an event type, an `Apply`, an `Invert` and a property test
  (`Apply(Apply(s, e), Invert(e)) == s` for invertible events). This is the main cost and is
  worth it: it also gives replay-based debugging of production incidents.
- Event schemas need versioning (`type` + `v`); old events are upcast on load.
- The log grows ~1–5 k events per busy auction; at 10 k auctions/month that is tens of millions of
  small rows a year — fine with monthly partitions and pruning snapshots.
- The abuse cap of 10,000 bids per auction (ADR-0012) bounds the worst-case log and snapshot size.
- Building the log UI and DTOs needs a join to `participants`; the actor keeps the participant
  names of its auction in memory and refreshes them on a `ParticipantErased` notification.

## Revised 2026-11-17

Added "no personal data inline" because the owner settled GDPR erasure as pseudonymisation
(nickname → "Anonymous", messages deleted, amounts kept). Rewriting event payloads on every erasure
would contradict "events are never edited"; referencing participants by id avoids it.

## Revised 2026-11-21

Was: every user-visible event is either invertible or `final`. Changed for M1
([`m1-design.md`](../m1-design.md) §2.6) because some events are neither:

- **Not undoable, not final:** system facts (`AuctionCreated`, `TimerEnded`) cannot be undone
  themselves but do not block undo or rollback of other events. Only `final` events
  (`AuctionEnded` now; `WinnerConfirmed`/refunds later) block across them.
- **Undo-only events** (`SplitReverted`, `MergeReverted`, `LotsReplaced{reason:"undo"}`,
  `TimerChanged{reason:"undo"}`) are produced only by undo, carry `causation`, and need no
  `Invert` because undoing an undo is refused (as the domain already does).
- Viewer messages are written to `bid_texts` in the same transaction as the event that creates the
  bid; parts of a split bid share the original's message through `splitGroupId`.

## Revised 2026-11-21 (M2)

Refined for the wheel ([`m2-design.md`](../m2-design.md) §2):

- **`WheelSpun` is a user fact that is not undoable and not final.** It touches only the wheel
  (`wheel:`), so it is never a dependent of lot events and never blocks their undo or rollback. A
  re-spin replaces the latest spin; nothing reverses a spin.
- **Randomness is injected, not read:** `DecideContext.Random` (crypto in production, seeded in
  tests) draws the ticket and the duration; both are stored in the payload, so replay never
  re-draws (as this ADR already requires).
- **Derived validity instead of invalidation events:** a spin may confirm the winner only while the
  current wheel slots equal the spin's slots. No event marks a spin stale; an undo that restores the
  exact weights makes it confirmable again.
- `AuctionEnded.winner` gains optional fields (`poolTotal`, `atOrBelow`, `spinSeq`) without a
  version bump: they are `omitempty`, so M1 events decode unchanged.

## Revised 2026-11-22 (M3)

Refined for paid bids ([`m3-design.md`](../m3-design.md) §2):

- **A paid bid arrives as `BidQueued`** with `source ≠ manual` and the `integration` actor; its
  arrival is not invertible. Auto-add follows as ordinary `BidMoved` (+ `LotAdded`) events, which
  are invertible and send the bid back to the queue, never away.
- **A paid bid leaves the auction only through `PaidBidsRemoved`** (product owner, 2026-11-22):
  every command that takes paid bids out (`queue.delete`, `bid.remove` — the whole redemption incl.
  split parts — `lot.delete`, `lots.clear`, `lots.replace`) requires the streamer's choice
  `paidBids: refund | accept` ("Refund points" / "Remove without refund") and emits
  `PaidBidsRemoved{outcome}`; Twitch is updated at once (CANCELED / FULFILLED). `BidRemoved` is for
  manual bids only. Split, merge and moves keep paid bids, and no inverse command removes one.
- **Such a command is not undoable as a whole.** Its follow-up `LotDeleted`/`LotsReplaced` carry
  `paidRemoved: true` and invert to `not_invertible`, so the manual bids removed with the paid ones
  stay removed too. Commands that touch no paid bid stay undoable exactly as before.
- **`PaidBidsRemoved` is not undoable and not final** (was: refunds "final"). Making it final would
  block undo of every earlier event; instead it touches the removed bids and their lots, so only
  undo that depends on those bids is refused. Rollback (M4) keeps it applied.
- **Accepting or refunding at Twitch is not an event.** The status lives on the inbox row, because
  it also happens after `AuctionEnded` (the end dialog) and for redemptions refused with no live
  auction, which never reach an auction log.

## Revised 2026-12-08 (M4)

Refined for moderators, undo from the log and rollback ([`m4-design.md`](../m4-design.md) §4):

- **Dependents use an undo footprint, not `touches`.** `touches` stay as they are (the live diff
  relies on them). For dependents each event has a finer footprint: `lotname:`, `lotpin:` and
  `lotlock:` aspects for header edits, `lot:` for a lot's existence and bid membership, `bid:`,
  `timer`, `auction`. Renaming a lot no longer makes every later bid into it a dependent; a move
  followed by a merge of its lot still does. The definition (transitive, in seq order, skipping
  undone events, undo markers, inverse events and facts) is in m4-design §4.3.
- **New refusals:** an event inside the range of a rollback that is not undone → `rolled_back`
  (undo the rollback instead); more than 50 targets and dependents together →
  `too_many_dependents` (roll back instead). Undo targets older than the in-memory tail stay
  `not_found` (product decision: use rollback).
- **Roll back to seq N** is one `RolledBack{toSeq, fromSeq, meta, removed, added, orderFrom,
  order, pending, requeued, keptRemoved}` event holding the full before and after of every lot
  that changes and of the queue when it changes. The result is computed from `state(N)` and the
  current state, not by running inverses. Rules (product decisions 2026-12-08):
  - lots, manual bids, queue entries and the auction's name/type become exactly those of `state(N)`;
  - **payments are never created, destroyed or settled:** per redemption the sum of its records in
    the auction is unchanged; paid bids that arrived after N go to the queue, paid bids removed
    after N (`PaidBidsRemoved`) stay removed — replacing the original "moves them back to the
    pending queue" with this exact rule;
  - **the timer, the latest wheel spin and the next lot number are never rolled back;**
  - refused when a person (not Twitch or the timer) acted after the client's preview, or when a lot
    would go negative.
  `state(N)` is prepared outside the actor from the nearest snapshot ≤ N (or seq 1), so the
  auction keeps serving commands; rollback needs the new *Roll back* permission plus *Undo others*.
- **Undoing a rollback** is an ordinary undo of the `RolledBack`; it emits the undo-only
  `RollbackReverted` and is refused (`not_invertible`) when a dependent removed paid bids — rolling
  back to the seq before the rollback is the way out then.
- **Reproducibility:** `/verify` recomputes every `RolledBack` from the log and compares.
- **Log UI** reads `auction_events` by keyset on `(auction_id, seq)` with actor and type filters;
  `auction_events.cmd_seq` (00011) groups the events of one command. Names are joined at read time.
