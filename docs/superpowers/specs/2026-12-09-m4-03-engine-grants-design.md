# M4-03 engine grants (PR 3): design

Date: 2026-12-09 · Story: `ROADMAP.md` M4-03 (identity half) · Binding design:
[`docs/architecture/m4-design.md`](../../architecture/m4-design.md) §6.1, §6.2, §6.5, §6.7, §9 step 3.

This note records only what step 3 builds and the calls made where m4-design leaves something
open. Everything m4-design fixes is taken as written and not repeated here.

## Intent

A moderator can act on their streamer's live auction, limited by the permissions the streamer
granted. A command needing a permission the moderator lacks is refused with `forbidden` (403).
Revoking a moderator takes effect on the next batch, and their open subscriptions end.

## Goals

- `engine.Grants` (the `Active` method of `moderators.Store`) and an `Options.Grants` field. With
  `Grants` nil the engine admits only the streamer, as today, so existing tests are unchanged.
- `access(ctx, streamerID, userID)`: the streamer gets `{streamer, AllPermissions}`; an active
  grant gets `{moderator, perms}`; anyone else gets `ErrForbidden`. Per-streamer cache with a
  generation counter bumped by `GrantsChanged`; entries older than 30 s are reloaded.
- `get()`, `Submit` (with precheck and prepare), `State`, `Verify` and `Subscribe` use `access`.
  `Create`, `Current`, `List` and `Table` (saves) stay the streamer's own.
- The actor holds its streamer's grants: loaded on activation, reloaded through `ctl` on
  `GrantsChanged`, or before the next batch through an atomic `grantsDirty` flag when `ctl` is full.
  In the batch, every envelope that is not system or integration gets `a.actorFor(userID)`; no
  grant → `forbidden` without deciding.
- `Engine.GrantsChanged(streamerID)` never blocks. `app.go` passes the engine as the invites
  `Notifier` instead of `NopNotifier`.
- Per-user rate buckets (§6.5): heavy, undo and spin per (auction, user) with today's sizes, plus
  per-auction ceilings at 3× burst and 3× rate that only moderators' commands draw from.
- A subscription records its user and audience. After a reload, the subscriptions of a user who
  lost read access get `error{auctionId, code:"forbidden"}` and are dropped. The socket stays open.
- Metrics `auc_grants_reloads_total` and `auc_forbidden_total{kind="command"|"read"}`.
- End-to-end test in `internal/app`: a moderator invited as Helper (no Delete) gets 403 on
  `lot.delete` and 200 on `lot.add`; after a revoke, their next command is 403.

## Non-goals

- Masked audience and `dto.MaskAmounts` (step 7).
- `access`, `team` and `auction` user messages, and editing or removing moderators (step 5).
- Rollback rate limits and log read limits (steps 8 and 11).
- Stage 2 fan-out of `GrantsChanged` (several instances).

## Calls made here

- **Reads until step 7 (the user's choice, option a):** a moderator without *View amounts* is
  refused reads: `Subscribe`, `State` and `Verify` answer `forbidden`. Their commands work.
  Without this, Helper and Moderator presets would see bid amounts until masking lands, and
  staging deploys `main`. Step 7 replaces the refusal with the masked audience. A subscription's
  audience is therefore always `full` in this PR; the field exists for step 7.
- **Ended auctions are the streamer's (PD-16).** Moderators see the live auction only in M4:
  on an ended auction a moderator, even one with *View amounts*, gets `forbidden` from
  `State`, `Verify` and `Subscribe`, counted in `auc_forbidden_total{kind="read"}`.
- **The actor's grants expire after 30 s**, like the cache's: the batch, `subscribe` and the
  idle check reload them when `grantsDirty` is set or they are older than `grantsTTL`. This
  bounds the lag of a change committed on another instance (blue/green overlap), which no
  `GrantsChanged` here reports.
- **Undo credits per user.** A moderator's heavy commands earn credits only for their own undos,
  so a moderator cannot spend the credits the streamer earned.
- **Ceiling refunds.** A moderator's command takes the user token and then the ceiling token;
  when the ceiling refuses, the user token is given back (reservation cancelled).
- **Bucket map growth.** Per-user buckets exist only for users the actor admitted (the streamer
  and active grants), and a reload drops the buckets of users without a grant.
- **Engine imports `moderators`** for the `Grant` type. `moderators` does not import the engine, so
  there is no cycle, and the interface stays one method.
- **Hub side of a dropped subscription.** The engine sends the error frame and stops sending; the
  connection's own entry for that auction stays until the client unsubscribes, resubscribes or
  disconnects (bounded by `MaxSubscriptions`). Removing it from the hub is a follow-up for step 5,
  which touches the realtime messages anyway.

## Approaches considered

1. **Grants in the actor, cache for reads (m4-design §6.1, chosen).** The actor decides commands
   with the grants committed before the batch began; reads outside the actor use a short cache.
2. **Look up the grant per command in the database.** Simple but adds a query to every command on
   the hot path and still races with revocation unless done inside the batch.
3. **Grants only in the cache.** Up to 30 s of lag before a revoked moderator is stopped, which
   §6.2 rules out.
