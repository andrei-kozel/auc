# M4 "Moderators" — binding design

Status: **accepted** (binding for M4; product decisions §11 settled by the product owner) ·
Date: 2026-12-08 · Stories: `ROADMAP.md` §M4 (M4-01…M4-08)
Builds on: [`m1-design.md`](m1-design.md) incl. §12/§12.1, [`m2-design.md`](m2-design.md),
[`m3-design.md`](m3-design.md), ADR-0003/0004/0005/0011/0012/0013, `SPEC.md` "Moderators",
"Who sees what", "Plans".
Revised ADRs: 0004, 0011 ("Revised 2026-12-08 (M4)" notes). Also updated: `SPEC.md` (permission
table, *Product decisions*), `security.md`, `README.md` Q13, `capacity.md` (§12).

Three engineers build against this document in parallel. A shape listed here changes only with
this file in the same PR. The product owner's decisions are recorded in §11.

**Contents:** 1 Scope, rules, what exists · 2 Identity and membership · 3 Permission model ·
4 Domain · 5 Migration `00011` · 6 Engine · 7 HTTP, realtime, DTOs · 8 Frontend · 9 Work split
and PR order · 10 Tests and QA · 11 Product decisions needed · 12 Docs that change

---

## 1. Scope, rules, what exists

### 1.1 Scope

| In M4 | Deferred |
| --- | --- |
| Moderator = a Twitch-logged-in user with a grant from a streamer; invite links (single use, 24 h, hashed token, revocable) | Kick / VK ID logins for moderators (M7); several logins per account |
| Import Twitch channel moderators (one-shot OAuth, `moderation:read`), pending grants that activate on first login | Continuous sync of Twitch moderators (EventSub `channel.moderator.*`) |
| Presets Helper / Moderator / Co-host and per-permission toggles; streamer-only actions | Plan-dependent limits from billing (M9-04): M4 ships the check with a config limit (PD-11) |
| Server-side enforcement of every command and every read of a live auction | Review AI commands (M6; the *Review AI* toggle exists and gates nothing yet) |
| Per-audience DTOs: amounts masked without *View amounts* | Dashboard access by *View amounts* (M5) |
| Event log API + UI: actor, before → after, filter by person and type, keyset paging | Logs of ended auctions in history (PD-16) |
| Undo of one action from the log, with dependents | Undo of events older than the actor's tail (PD-17) |
| Roll back to an event; undo of the rollback; preview | Rolling back an ended auction |
| "Who did what" badges, team list, live permission changes | Moderator presence ("who is online") |
| Moderator view: desktop and a phone layout at 360 px | Streamer board on a phone (SPEC said desktop only until the UX review of 2026-12-31; it shares the moderator's phone parts since) |

Rules R1–R5 (M1), W1–W3 (M2), I1–I6 (M3) carry over. New rules:

- **P1** Permissions are checked by the domain (`auction.DecideCommand`) against an `Actor` the
  engine resolves **inside the actor goroutine, per batch**, from grants the actor holds. HTTP
  handlers and the WebSocket gateway never decide what a moderator may do on an auction.
- **P2** Resources that are not a live auction (settings, saves, integrations, redemptions page,
  moderators, history, own wheel list, billing) are **streamer-only** unless this document grants
  them to a permission explicitly (§3.4).
- **P3** A revoked or narrowed grant applies to the next batch the actor decides; nothing already
  committed is touched.
- **P4** The event log stays append-only. Moderator names, viewer nicknames and messages are joined
  at read time; nothing about people is copied into events (ADR-0004, ADR-0013).
- **P5** Rollback never creates, destroys or settles a payment. Per redemption, the sum of its
  records in the auction is the same before and after a rollback (extends I1/I6).
- **P6** Rollback to `N` is reproducible: the result is a pure function of `state(N)`, the current
  state and the log after `N` (§4.5), recomputable at any time (`/verify`, §6.6).

### 1.2 What exists today (checked in the code, 2026-12-08)

| Area | Today | M4 changes |
| --- | --- | --- |
| Actor on events | `auction.Event.Actor{Kind, ID}` on every event; `auction_events.actor_kind/actor_id`; index `(auction_id, actor_id, seq)`; `client_user_id` (00007) | none to the envelope; add `cmd_seq` column (§5) |
| Permissions | `auction.Permission` bitset, 13 bits (`PermPlaceBids` … `PermEditSettings`), stable order; `Actor.Permissions` never persisted | presets, wire names, new bit `PermRollback` (PD-1) |
| Domain enforcement | `decide()` checks `cmd.permission()` for every wire command; paid removals add `PermRefunds` for `refund` (`paid.go`); `DecideUndo` checks per target (`canUndo`, `undoPermission`) | no change in principle; rollback added |
| Engine identity | `engine.streamerActor(userID)` = `AllPermissions`; `get()` allows only `streamerID == userID` | grants-based `actorFor` (§6.1) |
| Undo | `DecideUndo` over the in-memory tail (1,000 events / 16 MiB): not found / undone / part of an undo → not invertible / final → permission → dependents (`*DependentsError`); UI only for clear/load toasts | finer dependents (§4.3), rolled-back refusal, log UI |
| Paid bids | arrival `BidQueued`/`BidPlaced` with `source ≠ manual` not invertible; `PaidBidsRemoved` not invertible, not final; `LotDeleted`/`LotsReplaced` with `paidRemoved` not invertible | rollback keeps them (§4.5) |
| DTOs | `dto.Bid.Amount *int64` "only with View amounts", but `view.privileged()` always sets `ViewAmounts: true`; `LiveEvent.Actor{kind,id}` | audiences (§6.3) |
| Realtime | `Hub.CloseUser(userID, 4403)` exists; `PublishUser`; `realtime.Principal{UserID,…}` | per-subscription revoke, `team`/`access` messages |
| Tables | no `moderator_*` tables; `streamers(user_id, handle)`; `user_logins(provider, provider_user_id, user_id, display_name)` | migration 00011 |
| Frontend | every route `requiresStreamer`; `useAuctionStore.load()` uses `GET /auctions/current` | moderator routes, stores, log, badges |

---

## 2. Identity and membership (M4-01)

### 2.1 Who a moderator is

A moderator is an ordinary `users` row with a Twitch login (`user_logins`, provider `twitch`) and
an **active grant** from a streamer. A moderator needs no handle (no `streamers` row), so the
handle onboarding guard applies only to streamer routes (§8). One user can be a streamer and a
moderator of other streamers at once; a user can never be a moderator of themself (DB check).

Relation: `moderator_grants` (streamer ↔ user, preset, permission bits, status, version), §5.
Statuses:

| Status | Meaning | Counts toward the plan limit | Can act |
| --- | --- | --- | --- |
| `pending` | imported Twitch moderator who has never logged in; keyed by Twitch user id, `user_id NULL` | no | no |
| `active` | grant in force | yes | yes |

Removal deletes the row (events keep the user id; the log shows the name from `user_logins`, §4.6).
A downgrade state (`suspended`) is M9's (ADR-0011, Q13) and is not added now.

### 2.2 Invite links

| Step | Rule |
| --- | --- |
| Create | `POST /api/v1/moderators/invites {preset, permissions}` (streamer only). Token = 32 bytes from `crypto/rand`, base64url (43 chars). Stored: `SHA-256(token)` only. `expires_at = now() + 24 h`. Response carries the URL once; it is never retrievable again. Limits: ≤ 10 unused unexpired invites per streamer (409 `limit`, `limit: "invites"`), 20 created per day (`security.md`) → 429 |
| URL | `{PUBLIC_BASE_URL}/invite#t=<token>` — **a fragment, not a path or query**: browsers never send fragments to servers, so the token never reaches Cloudflare, Caddy or our access logs, and is not in `Referer` (`security.md` requires the token is never logged). The SPA reads it, keeps it in `sessionStorage` across the login redirect, and removes it from the address bar (`history.replaceState`) before anything else |
| Preview | `POST /api/v1/invites/preview {token}` (session required) → streamer handle and display name, preset, permissions, `expiresAt`. Unknown, used, revoked and expired tokens all answer the same 404 `invite_invalid` (no oracle). 10/min per IP and per user |
| Accept | `POST /api/v1/invites/accept {token}` → one transaction (below). The page shows the streamer and the preset before the button (`security.md`) |
| Revoke | `DELETE /api/v1/moderators/invites/{id}` sets `revoked_at` (unused only; used → 409 `invite_used`) |
| Cleanup | daily River job `moderators.cleanup`: delete invites expired or used/revoked more than 30 days ago; expire pending imports (§2.3) |

Accept transaction (ADR-0011, with the streamer row lock so two acceptances cannot exceed the limit):

```sql
-- 1. outside the tx: SELECT streamer_id FROM moderator_invites WHERE token_hash = $h
--    AND used_at IS NULL AND revoked_at IS NULL AND expires_at > now()  (none → 404; an ended
--    own invite is invalid too, not own_invite)
--    streamer_id = $user → 409 own_invite (invite stays unused)
BEGIN;
SELECT 1 FROM streamers WHERE user_id = $streamer FOR UPDATE;
UPDATE moderator_invites SET used_at = now(), used_by = $user
 WHERE token_hash = $h AND streamer_id = $streamer
   AND used_at IS NULL AND revoked_at IS NULL AND expires_at > now()
RETURNING id, preset, permissions;                                   -- none → ROLLBACK, 404 invite_invalid
SELECT 1 FROM moderator_grants WHERE streamer_id = $streamer AND user_id = $user;  -- found → ROLLBACK, 409 already_moderator (PD-19)
SELECT count(*) FROM moderator_grants WHERE streamer_id = $streamer AND status = 'active';
                                                                      -- ≥ limit → ROLLBACK, 409 limit {limit:"moderators"}
DELETE FROM moderator_grants WHERE streamer_id = $streamer AND status = 'pending'
   AND twitch_user_id = $twitchId;                                    -- a pending import of the same person
INSERT INTO moderator_grants (id, streamer_id, user_id, source, preset, permissions, status, activated_at)
VALUES ($id, $streamer, $user, 'invite', $preset, $perm, 'active', now());
COMMIT;
-- after commit: engine.GrantsChanged(streamer); hub.PublishUser(streamer, team); PublishUser(user, access)
```

The limit is `Entitlements.MaxModerators` (0 = unlimited). Until M9 it comes from config
`MAX_MODERATORS` (PD-11). Failed checks roll back, so a refused acceptance leaves the invite usable.

### 2.3 Importing Twitch channel moderators

Facts (checked 2026-12-08): `GET https://api.twitch.tv/helix/moderation/moderators` needs a **user
access token with `moderation:read` or `channel:manage:moderators`**; `broadcaster_id` must match
the token's user; `first` 1..100 (default 20); cursor paging via `after`; items carry `user_id`,
`user_login`, `user_name`; 401 for a missing scope or mismatched broadcaster
([Get Moderators](https://dev.twitch.tv/docs/api/reference/moderation#get-moderators)). Revoke is
`POST /oauth2/revoke` ([revoke](https://dev.twitch.tv/docs/authentication/revoke-tokens/)).

The channel-points connection (M3) cannot be reused: it exists only for Affiliate/Partner channels
(M3 decision 1 stores nothing otherwise), and every streamer needs moderators. So import is a
**separate, one-shot consent** (ADR-0011 incremental consent), and the token is not kept (PD-10):

1. `GET /api/v1/moderators/twitch/import?returnTo=` (streamer only) — same mechanics as M3 §5.2
   step 1: sealed cookie `__Host-auc_modimport` (dev `auc_modimport`), AAD
   `"auc/modimport-state/v1:" + userID`, 10 min, PKCE when `TWITCH_PKCE`; scope `moderation:read`
   only; `force_verify=true`.
2. `GET /api/v1/moderators/twitch/callback` — state and session checked first (M3 §5.2 step 2);
   exchange the code; `GET {issuer}/validate`; `validate.user_id` must be one of the streamer's
   Twitch logins (as M3 decision 10) else `wrong_account`; scope present else `missing_scopes`.
3. Page through Get Moderators (`first=100`) up to 1,000 entries (more → import the first 1,000,
   report `truncated`). Budget 10 s.
4. **Revoke the token** (best effort; failure logged, not shown). Nothing is stored about the grant.
   Exception, M3's rule (m3-design §5.2 step 3): when the streamer has a channel-points connection
   with tokens for that channel (or validation failed and any connection exists, or the lookup
   failed), the token is not revoked — whether a revoke reaches the connection's grant of the same
   client is undocumented. It expires unused.
5. One transaction per import, streamer row locked: for each Twitch moderator, in Twitch's order:
   - an existing grant for that `user_id` (via `user_logins(provider='twitch', provider_user_id)`)
     → `skipped` (permissions are never overwritten);
   - a pending row with that `twitch_user_id` → activated (as at login, keeping the row's
     permissions) when the person now uses auc and the limit allows; else its `expires_at` restarts
     (PD-9) and it counts as `skipped` (never logged in) or `limited` (blocked by the limit);
   - the Twitch id belongs to an auc user (has logged in before) and the limit allows → **active**
     grant (`source='twitch'`, default preset PD-7);
   - else → **pending** grant: `twitch_user_id`, `pending_name` = `user_name` (≤ 64 runes, cleaned
     like nicknames), `expires_at = now() + 30 days` (PD-9);
   - an existing user over the limit → pending with `limit` reason shown in the list (it activates
     when a slot frees up and they log in again, or the streamer re-imports).
6. 303 to `returnTo?imported=<active>&pending=<pending>&skipped=<n>` (+ `limited=<n>` when the
   limit blocked existing users; `pending` counts only people who never logged in) or `?import_error=<code>`
   (`cancelled`, `wrong_account`, `missing_scopes`, `twitch_unavailable`). Codes never carry
   Twitch's text; never log the code, token or query string.

"Import" therefore means: people who already use auc become moderators at once; people who have
not are remembered by Twitch id and become moderators **the first time they log in with that
Twitch account** — `auth.Handler.Callback` calls `moderators.ActivatePending(ctx, userID,
"twitch", providerUserID)` after `UpsertLogin` (same lock + limit transaction as §2.2; errors are
logged and never block the login). Activation happens for every login, not only the first, so a
pending row that hit the limit activates later when a slot is free. Re-importing never removes
grants of people who are no longer Twitch moderators; the result lists them for the streamer
(PD-10).

The Twitch app needs a third redirect URL registered: `/api/v1/moderators/twitch/callback`.

### 2.4 Leaving and removing

- Streamer: `DELETE /api/v1/moderators/{grantId}` (active or pending). Effects: §6.2.
- Moderator: `DELETE /api/v1/moderating/{streamerId}` leaves (PD-23). Same effects.
- Account deletion of the moderator: the grant row cascades; events keep the uuid; the log shows
  "Deleted user" (§4.6).

---

## 3. Permission model (M4-02, M4-03)

### 3.1 Permissions and every command (enumerated from `command.go`, `incoming.go`, `paid.go`)

Wire names are the existing `permissionNames` (bit order fixed; never reorder).

| Permission (wire) | Commands it allows (wire `type`) |
| --- | --- |
| `placeBids` | `queue.place`, `queue.createLot` |
| `editLots` | `lot.add` (no amount), `lot.rename`, `lot.pin`; with `changeAmounts`: `lot.add{amount>0}`, `lots.replace{append}` |
| `groupLots` | `lot.merge` |
| `split` | `queue.split` |
| `delete` | `lot.delete`, `bid.remove`, `queue.delete`, `lots.clear`; with `editLots`+`changeAmounts`: `lots.replace{replace}` |
| `changeAmounts` | `lot.addCost`, `lot.setAmount`, `lot.lock`, `queue.add` |
| `timer` | `timer.start`, `timer.pause`, `timer.reset`, `timer.add`, `timer.set` |
| `pickWinner` | `auction.end`, `wheel.spin`, `wheel.confirm` |
| `refunds` | extra on **any** `paidBids` choice (`refund` and `accept`, "remove without refund"; PD-5) for `queue.delete`, `bid.remove`, `lot.delete`, `lots.clear`, `lots.replace`; internal `refundBids` (+`delete`); settle endpoints (PD-6) |
| `editSettings` | `auction.rename`, `auction.setType` (PD-14) |
| `viewAmounts` | read-only: per-bid amounts in state, ops and log (§6.3) |
| `undoOthers` | `undo` of events whose actor is someone else (incl. Twitch and the system) |
| `reviewAI` | nothing until M6 |
| `rollback` (NEW, PD-1) | `rollback` (§4.5), together with `undoOthers` |

Not grantable, always 0 for moderators: internal `receiveBid`, `twitchCanceled` (integration
actor), `expireTimer` (system). `undo` needs per target the permission of the producing command
(m1 §2.6) plus `undoOthers` for others' events — unchanged.

### 3.2 Presets

Defined once in the domain (`auction.Presets`, §4.1) and exported to TypeScript.

| Permission | Helper | Moderator | Co-host |
| --- | --- | --- | --- |
| placeBids, editLots, groupLots, viewAmounts (PD-25) | ✓ | ✓ | ✓ |
| split, delete, reviewAI, timer, undoOthers | — | ✓ | ✓ |
| changeAmounts, pickWinner, refunds | — | — | ✓ |
| rollback (PD-1) | — | — | ✓ |
| editSettings | — | — | — |

This is SPEC's table plus the two permissions M1 added (`groupLots` follows "Group lots" in SPEC;
`editSettings` follows "Edit AI rules and settings", off in every preset). A grant stores
`preset` and `permissions`; the stored preset is the one last picked, and the UI shows
"Moderator (changed)" when the bits differ from the preset's. Saving with bits equal to no preset
stores `preset = 'custom'` only when Custom was picked; a named preset with other bits keeps its
name, shown as "Co-host (changed)" (decided 2026-12-09 after QA finding F1). Permissions added in later milestones are off for existing grants until
the streamer turns them on (no silent widening). The one exception is PD-25: migration 00012
added `viewAmounts` to grants and invites on the Helper and Moderator presets, before launch.

### 3.3 Streamer-only, never grantable (PD-13, PD-14, PD-16)

| Action | Why |
| --- | --- |
| Manage moderators, invites, imports | SPEC: "reserved for the streamer and cannot be granted" |
| Connect / disconnect integrations, reward set, listening | tokens and the Twitch channel are the streamer's account |
| Redemptions page (`/redemptions`, `POST /redemptions/actions`) | spans auctions; points of past auctions |
| Create an auction; (later) delete an auction | the auction is the streamer's resource; one live auction per streamer |
| Settings (`PUT /settings`: timer rules, display, wheel, intake) | account settings; `editSettings` covers the auction's name/type only |
| Saves (named/autosave/safety), own wheel list, history list, billing, handle, account | per-account data |

### 3.4 Granted beyond commands

| Resource | Who |
| --- | --- |
| `GET /auctions/{id}`, WS subscribe, `GET /auctions/{id}/events`, `GET /auctions/{id}/verify` | streamer or any active grant of the auction's streamer, live auctions only (PD-16) |
| `GET /auctions/{id}/redemptions`, `POST …/redemptions/settle` (end dialog) | streamer, or a grant with `refunds` (PD-6), also once the auction has ended. As built (`engine.SettleAccess`): without *Refunds* 403, without a grant 404; without *View amounts* the preview leaves out the top contributor |
| `GET /auctions/{id}/state?atSeq=`, rollback preview | streamer, or a grant with `rollback` |

### 3.5 Where enforcement lives

```
REST command ──► httpapi (session, Origin, body limit; no permission logic)
                 └► engine.Submit(userID, auctionID, req)
                      ├ get(): access = streamer or active grant (cached, §6.1)   → 403 forbidden
                      ├ decode, precheck/prepare with the resolved actor
                      └► actor batch: actorFor(userID) from the actor's grants   → forbidden reply
                           └► auction.DecideCommand(state, cmd, ctx{Actor})       → CodeForbidden
WS subscribe ──► realtime.conn ► engine.Subscribe(principal) ► get() access + audience
Other routes ──► httpapi helpers: requireStreamer (P2) or requireAuctionAccess(perm)
```

- The domain is the only place that maps commands to permissions (existing `permission()` and
  `canUndo`). The engine only builds the `Actor`. Commands go over REST only (the WS has no
  command message), so WS cannot bypass it.
- The access check in `get()` is a fast pre-filter (and protects reads); the authoritative check
  is the one in the batch, against the grants the actor holds at that moment (P1, P3).
- `refundBids` via `SubmitCommand` (redemptions page) stays streamer-only at the HTTP layer and is
  checked again by the domain (`delete|refunds`).

---

## 4. Domain (`internal/auction`, engineer A)

### 4.1 Permissions, presets, wire names (`permission.go`)

```go
const PermRollback Permission = 1 << 13 // NEW (PD-1); permEnd moves after it
type Preset string // "helper" | "moderator" | "cohost" | "custom"
var Presets = map[Preset]Permission{ /* §3.2 */ }
func PresetOf(p Permission) Preset                          // exact match or custom
func (p Permission) Names() []string                        // wire names in bit order
func ParsePermissions(names []string) (Permission, error)   // unknown name → CodeInvalid
const ModeratorGrantable = AllPermissions                   // every bit is grantable (managing moderators is not a bit)
```

`wire.go` gains `PermissionName` constants and `Preset` constants for tygo.

### 4.2 Event descriptions for the log (`describe.go`, NEW)

R4 forbids type switches in engine/HTTP, so the log's "before → after" comes from the domain:

```go
type Change struct {
    Entity string          `json:"entity"`           // lot | bid | queue | timer | auction | wheel
    ID     string          `json:"id,omitempty"`     // lot or bid id
    Field  string          `json:"field"`            // name | pinned | lock | amount | place | added | removed | state | type | outcome …
    From   json.RawMessage `json:"from,omitempty"`   // small JSON value; ids, never names
    To     json.RawMessage `json:"to,omitempty"`
}
type Category string // lots | bids | queue | timer | wheel | settings | paid | undo | rollback | system
func Describe(e Event) []Change         // bounded: ≤ 50 changes, then one {field:"more", to:n}
func CategoryOf(t EventType) Category
func Undoable(e Event) bool             // static: Invert succeeds and Causation == 0 (the dialog still decides)
func CommandTargets(events []Event) []int64 // the seqs "undo this action" sends: the command's events minus auto-extend TimerChanged{extend}
```

`Describe` never resolves names; the HTTP layer joins lot names (from the event payload or the
live state), participant nicknames (participants) and actor names (user_logins). Amount fields
are marked so the DTO layer can mask them (`Field == "amount"` on a bid).

As built (PR 8): the entities, fields and value shapes are constants in `describe.go`
(`ChangeEntity*`, `ChangeField*`, `ChangeLot`, `ChangeBid`, `ChangeTimer`, `ChangeWinner`),
exported to TypeScript. People appear only as ids (actor and participant ids); lot and auction
names are values, since renames need both. A bid's place is a lot id or `null` for the queue; a
running timer's value is the time left at the event. `TypesIn(categories)` maps the filter to
event types; `LotsIn(e)` gives the lots an event carries in full, for names of lots no longer in
the state. Categories: `AuctionCreated`/`AuctionEnded` → system, `BidQueued` → queue, other bid
events → bids, merges and replacements → lots; rollback has no event types until PR 10.

### 4.3 Undo (M4-05): dependents defined precisely

**Footprint instead of touches.** Today dependents use `Touches()`, which the diff also uses. That
over-approximates: renaming lot L makes every later bid placed into L a dependent, so undoing a
rename in a busy auction would ask to undo dozens of bids. M4 adds a finer, undo-only footprint;
`Touches()` stays unchanged (the diff and its completeness test depend on it).

```go
// footprint returns the aspects an event writes, for dependent detection only.
func footprint(e Event) []EntityRef
// new kinds, never stored, never in touches: lotname:<id>, lotpin:<id>, lotlock:<id>
```

| Event | Footprint |
| --- | --- |
| `LotRenamed` | `lotname:L` |
| `LotPinned` | `lotpin:L` |
| `LotLockChanged` | `lotlock:L` |
| `BidPlaced`, `BidRemoved`, `BidMoved`, `BidSplit`, `PaidBidsRemoved` | `bid:*` of the bids + `lot:L` of every lot whose bid list changes (`lot:` = existence and membership) |
| `LotAdded`, `LotDeleted`, `LotRestored`, `LotsMerged`, `LotsReplaced`, `RolledBack` | every aspect of every lot it creates, removes or changes (`lot:`, `lotname:`, `lotpin:`, `lotlock:`) + its bids; `auction` if meta changes |
| `TimerChanged` | `timer` |
| `AuctionRenamed`, `AuctionTypeChanged` | `auction` |
| `BidQueued` | `bid:B` |

**Definition.** For targets `T0`, scan the log from `min(T0)` in seq order. Skip events that are
already undone, `UndoApplied`, events with `Causation ≠ 0` (inverse events; their targets are
undone), and facts (`AuctionCreated`, `TimerEnded`, `WheelSpun`). An event `e ∉ T0` is a
**dependent** iff `footprint(e) ∩ W ≠ ∅`, where `W` starts as `∪ footprint(T0)` and grows by
`footprint(e)` of every dependent found (transitive, in seq order). Example from SPEC: a bid moved
into L (`bid:b`, `lot:L`), then L merged into M (`lot:L` … `lot:M`) → the merge is a dependent of
the move. A rename of L followed by bids into L → not dependent.

**Refusals, in order** (extends m1 §2.6): not found (outside the tail) / already undone / part of
an undo → **rolled back** (`rolled_back`, 409, `seq` of the `RolledBack` whose range
`(toSeq, fromSeq]` holds the target and which is not itself undone — undo the rollback instead) →
not invertible or after a final event → permission → dependents. Each dependent is checked the same
way before the client is asked (existing). New: the union of targets and dependents may hold at
most `MaxUndoTargets` (50); more → `too_many_dependents` (409, `seq` = earliest target) — the UI
offers "roll back to before #seq" instead.

**Never undoable** (unchanged, listed for the log UI): `AuctionCreated`, `TimerEnded`, `WheelSpun`,
`AuctionEnded` (final), `UndoApplied`, undo-only events (`LotRestored`, `SplitReverted`,
`MergeReverted`, `LotsReplaced{reason:"undo"}`, `TimerChanged{reason:"undo"}`, `RollbackReverted`),
`BidQueued`/`BidPlaced` of a paid bid, `PaidBidsRemoved`, `LotDeleted`/`LotsReplaced` with
`paidRemoved`. Refunds and accepts at Twitch are inbox state, not events (ADR-0004 M3 revision),
so they are never undone. A `PaidBidsRemoved` among the dependents makes the undo `not_invertible`
(a refunded bid never comes back).

**Concurrency.** Undo is decided in the actor like any command, against the state and tail at that
moment; two people undoing the same event → the second gets `conflict` "already undone". The
client flow: send `undo{seqs}` → `dependents{seqs}` → show them → send the union → a new
`dependents` answer (someone acted meanwhile) re-opens the dialog with the new list; after two
rounds the dialog suggests rollback.

As built (PR 9):
- `footprint` lives in `footprint.go`; the aspect kinds are unexported `EntityKind` constants,
  so tygo does not export them. Events not in the table (bid events, `BidQueued`,
  `TimerChanged`, auction meta, facts) use `Touches()`, which already says exactly that. A
  merge writes every aspect of its target too, as the table says, so a rename of the target
  followed by a merge into it makes the merge a dependent of the rename.
- `MaxUndoTargets` is the existing constant that already capped `undo{seqs}` (`model.go`).
  `too_many_dependents` is checked after the dependents themselves are checked (invertible,
  permission): a refund among them is `not_invertible` and someone else's action without
  *Undo others* is `forbidden` whatever the count, so rollback is offered only for an undo
  that is merely too big. 50 events pass, 51 are refused.
- The `rolled_back` check is left as a comment at its place in `DecideUndo` (after "part of an
  undo", before "not invertible"); PR 10 adds it with `RolledBack`.
- `CommandTargets` also leaves out events that are not `Undoable`. Otherwise "undo this
  action" on an integration's auto-placement (`BidQueued` paid + `BidMoved`, or + `LotAdded`)
  would always be `not_invertible` because of the paid arrival; now it sends the placement
  (and the auto-created lot) back, and the bid returns to the queue (§10.3 M4-05).
- Log UI: *Undo* sits on a command group's header when the auction is live, the group has
  targets (`undoTargets` in `log/undo.ts`: `undoable`, not undone or rolled back, no
  auto-extend), and every target's actor is the viewer or the viewer has *Undo others* (the
  original command's permission is left to the server). The dialog lists every dependent
  found so far (not only the newest answer's), described by the log's helpers; entries not
  in the loaded list are fetched unfiltered from `before = max + 1` back, at most 25 pages.
  The rollback hint appears from the third `dependents` answer on. `too_many_dependents` and
  `rolled_back` show a message in the same dialog (text only until PR 11); other refusals are
  toasts.

### 4.4 Undo of a `RolledBack`

`Invert(RolledBack)` → internal `unrollback{p}` → `RollbackReverted` (undo-only, same payload,
applied in reverse). `decideUnrollback` verifies that every lot in `p.Added` and the queue equal
what the rollback produced (dependents were undone first), else `conflict`. Undo permission of
`RolledBack` = the rollback permission (§3.1); others' rollback also needs `undoOthers`. Undoing a
rollback whose dependents include a `PaidBidsRemoved` is refused (`not_invertible`); the user can
roll back to `K − 1` instead, which applies the paid carve-outs (§4.5).

As built (PR 10): `decideUnrollback` also verifies the name and type the rollback set, applies
the reverted event to a scratch state and runs `Check`, so any misfit is a `conflict`, never a
broken state. Lots added or deleted after the rollback without touching it are not dependents;
the `RollbackReverted` therefore carries its own `orderFrom`/`order` (the order the undo met,
and the reverted order in which such a lot follows the lot before it, after any lots that come
back there); if the lots in neither list would change their relative order, `conflict`. A queue
the rollback changed must still be exactly its result (a Twitch arrival after it blocks the
undo; roll back again instead). The `rolled_back` refusal sits right after "part of an undo"
and is skipped when the `RolledBack` holding the target is itself among the targets, so an
event inside the range can be undone together with its rollback (the dependents flow).
`eventPermission[RolledBack] = PermRollback`.

### 4.5 Rollback (M4-06)

**Semantics: a computed state replacement, not a chain of compensating commands.** Running every
inverse after `N` would fail on conflicts, cost O(events) decisions, and hit I6 for paid bids. ADR-0004
already chose "compute `state(N)`, diff against current, append one `RolledBack` with the full
diff". This section makes it exact.

```go
// wire.go
type Rollback struct {
    ToSeq   int64 `json:"toSeq"`   // 1 ≤ toSeq < state.Seq
    SeenSeq int64 `json:"seenSeq"` // the seq the client's preview was computed at (required)
    in      *RollbackInput        // bound by the engine (BindHistory); nil → invalid
}
func (Rollback) permission() Permission { return PermRollback | PermUndoOthers } // PD-1

// history.go (NEW) — generic hooks, like ParticipantRefs/BindParticipants
func HistoryNeeded(cmd Command) (toSeq int64, ok bool)
func BindHistory(cmd Command, in RollbackInput) Command
type RollbackInput struct {
    ToSeq, UpToSeq int64
    Target         Auction          // state(ToSeq)
    Arrivals       map[string]Bid   // inbox id → the record BidQueued brought in, for paid bids that arrived in (ToSeq, UpToSeq]
}
// PrepareRollback replays from start (a snapshot ≤ toSeq, or the zero state) to toSeq, then
// reads the events after toSeq up to the last one yielded, collecting Arrivals. Pure.
func PrepareRollback(start Auction, toSeq int64, events iter.Seq2[Event, error]) (RollbackInput, error)
func DescribeRollback(cur Auction, in RollbackInput, log []Event) (RollbackSummary, error) // preview
```

`DecideCommand(rollback)`, in order: live (`ended`); `in != nil`, `in.Target.Seq == ToSeq`,
`ToSeq < s.Seq` (equal → no events) (`invalid`); every event in `(in.UpToSeq, s.Seq]` must be in
`ctx.Log` (else `conflict`, client retries; the engine re-prepares) and is observed for arrivals
like `PrepareRollback` does; **`SeenSeq` check**: an event in `(SeenSeq, s.Seq]` whose actor kind is
`streamer` or `moderator` → `conflict` with `seq` (someone acted since the preview; the client
re-previews). Integration and system events are tolerated (PD-4). Then the result `R`:

| Part of state | `R` takes | Why |
| --- | --- | --- |
| Name, type, type label | `Target` | the auction as it was |
| Lots: ids, order, numbers, names, links, pins, locks | `Target` | exact |
| Manual bids (lots and queue) | `Target` | typed by people; manual bids added after `N` disappear, removed ones return with their ids |
| Paid records | per redemption (inbox id), below | P5 |
| `NextLotNumber` | current | lot numbers are never reused |
| `Timer` | current (PD-2) | the timer is the live clock; restoring an old deadline is meaningless |
| `Spin` | current | W2: spins are independent; "current" is derived and may flip |
| `Status`, `CreatedAt`, `BidCount` | current / recomputed | — |

**Paid records**, per redemption key `k` with records `rT` in `Target` and `rC` in the current state:

1. `Σ amount(rC) == Σ amount(rT)` and `rT ≠ ∅` → `rT` at `Target`'s places (exact; covers moves,
   merges and splits after `N` — the records existed at `N` with those ids).
2. `rC = ∅` → nothing (removed since `N` by `PaidBidsRemoved`; it stays removed).
3. `rT = ∅` (arrived after `N`) and `Σ amount(rC) == Arrivals[k].Amount` → the arrival record
   (`Arrivals[k]`, `PlacedBy ""`) appended to the queue.
4. Otherwise (a partial removal: `twitchCanceled` left parts because a lot would have gone
   negative, m3 §6.5) → `rC`'s records: each at its `Target` place if that id exists there, else
   appended to the queue with `PlacedBy ""`.

Queue order for appended records: by `CreatedAt`, then id. Then `Check(R)`; a lot total below 0
(paid bids removed since `N` while a manual negative correction from before `N` comes back) →
`conflict` "rolling back to #N would make lot #x negative". Bid and lot caps: refused only if `R`
is above a cap **and** above the current count (as undo). No `Decision.Redemptions`, no texts, no
auto-extend. `Decision.Autosave = TableOf(current)` (the table before, as `lots.clear`).

**Event** (`v: 1`, not final, invertible; NEW):

```go
type RolledBack struct {
    ToSeq   int64          `json:"toSeq"`
    FromSeq int64          `json:"fromSeq"`            // state.Seq before this event
    Meta    *MetaChange    `json:"meta,omitempty"`     // {from:{name,type,typeLabel}, to:{…}}
    Removed []Lot          `json:"removed"`            // current lots that leave or change, full, as they were
    Added   []Lot          `json:"added"`              // lots that enter or change, full, as they become
    OrderFrom, Order []string `json:"orderFrom"/"order"` // lot ids before / after
    Pending *PendingChange `json:"pending,omitempty"`  // {from: []Bid, to: []Bid}, nil = unchanged
    Requeued []string      `json:"requeued,omitempty"` // inbox ids sent to the queue (arrived after toSeq)
    KeptRemoved []string   `json:"keptRemoved,omitempty"` // inbox ids removed since toSeq that stay removed
}
type RollbackReverted RolledBack // undo-only
```

- Apply: verify each `Removed` lot equals the current one and the queue equals `Pending.from`;
  remove `Removed`; insert `Added`; set order to `Order` (must be a permutation); queue =
  `Pending.to`; meta; `BidCount` adjusted by the bid delta. `RollbackReverted` applies the swap.
- Touches (diff completeness): lot refs of `Removed ∪ Added`; bid refs of every bid whose
  location or record changes (incl. queue bids whose index changes); `auction` when `Meta`.
- Unchanged lots are in neither list, so a rollback over a few events is small.

**Cost at the 10,000-bid cap.** A bid record is ~300 bytes of JSON; the worst case (every bid
changes) is ~3 MB per side, ~6 MB for one `RolledBack`. That is a heavy command (> 64 KiB: heavy
token, m1 §12.1), one `reset` op for clients (> 500 ops), and a large tail entry (16 MiB budget).
Preparation reads the log from the nearest snapshot ≤ `N` (snapshots every 200 events, newest 3
kept) or from seq 1. Assumed worst case: 50,000 events × ~1 KB = ~50 MB read and decoded, ~0.5–2 s,
three states in memory (~15 MB). It runs **outside the actor** (§6.4), so the auction keeps
serving commands. If the benchmark (§10.2) misses its budget, keep sparse checkpoints (a snapshot
every 2,000 events while live, pruned at end) — not needed up front.

**Exactness (Done when).** "Rollback to any event reproduces that exact state" means: after
`rollback{toSeq: N}`, the lots (ids, order, numbers, names, links, pins, locks, bid records), the
queue and the auction's name/type equal `state(N)` **exactly whenever no paid bid arrived or was
removed after N**; otherwise they equal `state(N)` with the P5 carve-outs above, and the event says
which (`requeued`, `keptRemoved`). Timer, spin and the next lot number are never rolled back.
The product owner confirmed this reading (PD-3).

As built (PR 10; domain only, `history.go`, `rollback.go`):

- **Arrivals** are keyed by redemption (`redemptionKey`: the inbox id, or for a paid bid without
  one its own id or split group). A paid `BidQueued` or `BidPlaced` with `causation = 0` is an
  arrival; the first one wins and is stored with `placedBy ""`. `PrepareRollback` requires the
  events to follow `start` without a gap (`invalid` otherwise, also when the log ends before
  `toSeq`); an iterator error is returned as is.
- **Checks, in order:** `in` bound, `1 ≤ toSeq < seq`, `in.Target.Seq = in.ToSeq = toSeq`,
  `toSeq ≤ in.UpToSeq ≤ seq` (`invalid`); `toSeq ≤ seenSeq ≤ seq` (`invalid`); the gap
  `(UpToSeq, seq]` in the tail (`conflict`); `SeenSeq`: the earliest event after it by a
  `streamer` or `moderator` → `conflict` with `Error.Seq` = that event, and a tail that does not
  reach back to `seenSeq + 1` is a `conflict` too; then the negative-lot `conflict`, then caps
  (`limit`). A result equal to the current state is no events and no error (like renaming a lot
  to its name), so a second `rollback{N}` right after is a no-op.
- **Carve-out lists** name redemptions, not records: `requeued` = rule 3, and rule 4 when a
  record goes to the queue; `keptRemoved` = rule 2 when the redemption existed at `N`, and rule 4
  when it existed at `N` or its arrival is known. A redemption that arrived and left after `N` is
  in neither state and in neither list. Rule 4 keeps the target's record (its `placedBy`) for ids
  that exist at `N`.
- **Diff:** `removed`/`added` hold the lots whose values differ; an unchanged lot whose place
  relative to the other unchanged lots differs is listed in both (longest increasing run), so lots
  in neither list keep their relative order and the touches stay complete. `orderFrom`/`order` are
  always present; `pending` is `{from, to}` with the whole queue when it differs. Apply verifies
  `meta.from`, `orderFrom`, each removed lot and `pending.from` exactly, refuses an added lot that
  still exists, an `order` that is not a permutation and duplicate bid ids, and recounts
  `BidCount`. Touches: the lots of both lists, every bid whose place, queue index or record
  differs between the two sides, `auction` when `meta`.
- **Describe** (log): `{event, rolledBack, to: toSeq}` (`from: toSeq` for `RollbackReverted`),
  counts `{bid, requeued}` and `{bid, keptRemoved}`, the name and type, lot headers for lots that
  leave or enter whole, name/pin/lock changes of changed lots, and bids that move, enter or leave
  otherwise. Category `rollback` holds both types.
- **`DescribeRollback(cur, in, log, ent)`** takes the entitlements (for `Blocked: "limit"`) and
  returns `RollbackSummary` with `People` as actors (ids; the HTTP layer joins names) of human
  events after `toSeq` found in `log`; `Requeued`/`KeptRemoved` count redemptions; `LotsChanged`
  includes lots that only move. Not wired to HTTP until PR 11.
- `Decision.Autosave` is the table before the rollback (as `lots.clear`, only when it has lots);
  no texts, redemptions or auto-extend.

### 4.6 Other domain changes

- `undoPermission`: `RolledBack` → `PermRollback`. `eventPermission` gains it.
- **Paid removals need Refunds for either choice (PD-5).** `paidOutcome` (`paid.go`) today adds
  `PermRefunds` only for `paidBids: "refund"`; it now requires it for `"accept"` too. This amends
  m3-design §2.2 rule 2. The streamer holds every permission, so nothing changes for streamers;
  moderators without *Refunds* (Helper, Moderator presets) get `forbidden` for any command whose
  affected paid set is non-empty and can still move paid bids (place, split, merge). The client
  hides both buttons of `PaidBidsDialog` without *Refunds* and explains why.
- `isFact` unchanged; `IsFinal` unchanged (`AuctionEnded` only).
- `Check` unchanged (rollback relies on it).
- `payloadCodecs`: `RolledBack`, `RollbackReverted` v1. Following ADR-0010, the first production
  deploy that can **write** them must come one release after one that can read them (no production
  yet: same as M2's `WHEEL_ENABLED` decision, nothing to stage today).
- `CodeRolledBack = "rolled_back"`, `CodeTooManyDependents = "too_many_dependents"`.
- Actor names are not domain data: the log shows `Actor{Kind, ID}`; `ID` is a user id
  (streamer/moderator), a connection id (integration) or empty (system).

---

## 5. Migration `backend/internal/migrations/sql/00011_moderators.sql` (engineer B)

New tables are created valid; the only change to an existing table is a nullable column without a
default (metadata-only in PostgreSQL ≥ 11).

```sql
-- M4 Moderators (ADR-0011, m4-design). Invite tokens are stored as SHA-256 only. Pending imports
-- hold a Twitch user id and display name of a person who has not used auc yet: kept 30 days.

-- +goose Up
CREATE TABLE moderator_grants (
    id             uuid PRIMARY KEY,                       -- UUIDv7
    streamer_id    uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    user_id        uuid REFERENCES users (id) ON DELETE CASCADE,   -- NULL while pending
    twitch_user_id text CONSTRAINT moderator_grants_twitch_id_format CHECK (twitch_user_id ~ '^[0-9]{1,32}$'),
    pending_name   text CONSTRAINT moderator_grants_pending_name_len CHECK (char_length(pending_name) <= 64),
    source         text NOT NULL CONSTRAINT moderator_grants_source_check CHECK (source IN ('invite','twitch')),
    preset         text NOT NULL CONSTRAINT moderator_grants_preset_check
                   CHECK (preset IN ('helper','moderator','cohost','custom')),
    permissions    integer NOT NULL CONSTRAINT moderator_grants_permissions_check CHECK (permissions >= 0),
    status         text NOT NULL CONSTRAINT moderator_grants_status_check CHECK (status IN ('pending','active')),
    version        integer NOT NULL DEFAULT 1 CONSTRAINT moderator_grants_version_positive CHECK (version > 0),
    expires_at     timestamptz,                            -- pending only
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    activated_at   timestamptz,
    CONSTRAINT moderator_grants_user_key UNIQUE (streamer_id, user_id),
    CONSTRAINT moderator_grants_twitch_key UNIQUE (streamer_id, twitch_user_id),
    CONSTRAINT moderator_grants_pending_shape CHECK (
        (status = 'pending') = (user_id IS NULL)
        AND (status <> 'pending' OR (twitch_user_id IS NOT NULL AND expires_at IS NOT NULL))),
    CONSTRAINT moderator_grants_not_self CHECK (user_id IS DISTINCT FROM streamer_id)
);
CREATE INDEX moderator_grants_user_idx ON moderator_grants (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX moderator_grants_pending_idx ON moderator_grants (twitch_user_id) WHERE status = 'pending';
CREATE INDEX moderator_grants_expires_idx ON moderator_grants (expires_at) WHERE status = 'pending';

CREATE TABLE moderator_invites (
    id          uuid PRIMARY KEY,
    streamer_id uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    token_hash  bytea NOT NULL CONSTRAINT moderator_invites_token_hash_len CHECK (octet_length(token_hash) = 32),
    preset      text NOT NULL CONSTRAINT moderator_invites_preset_check
                CHECK (preset IN ('helper','moderator','cohost','custom')),
    permissions integer NOT NULL CONSTRAINT moderator_invites_permissions_check CHECK (permissions >= 0),
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL,
    used_at     timestamptz,
    used_by     uuid REFERENCES users (id) ON DELETE SET NULL,
    revoked_at  timestamptz,
    CONSTRAINT moderator_invites_token_key UNIQUE (token_hash),
    CONSTRAINT moderator_invites_one_end CHECK (used_at IS NULL OR revoked_at IS NULL)
);
CREATE INDEX moderator_invites_streamer_idx ON moderator_invites (streamer_id, created_at DESC);
CREATE INDEX moderator_invites_expires_idx ON moderator_invites (expires_at);

-- First seq of the command that produced the event (log grouping and "undo this action").
-- NULL for events written before M4; the log falls back to (client_user_id, client_cmd_id).
ALTER TABLE auction_events ADD COLUMN cmd_seq bigint;

-- +goose Down
ALTER TABLE auction_events DROP COLUMN cmd_seq;
DROP TABLE moderator_invites;
DROP TABLE moderator_grants;
```

No index for type filters: one auction's log is ≤ ~50,000 rows and is read by primary-key range
`(auction_id, seq)`; actor filters use the existing `auction_events_actor_idx`. Add one only if
`EXPLAIN` on the 50,000-event fixture says so (§10.2).

---

## 6. Engine (`internal/engine`, engineer A; `internal/moderators` by B)

### 6.1 Identity per batch

```go
// internal/moderators (B): store + service; imported by engine through an interface.
type Grant struct { UserID, Name string; Permissions auction.Permission; Version int }
type Grants interface {
    Active(ctx context.Context, streamerID string) (map[string]Grant, error) // + the streamer's own name
}

// engine (A)
func (e *Engine) GrantsChanged(streamerID string)    // after every committed grant change; never blocks
func (e *Engine) access(ctx context.Context, streamerID, userID string) (auction.Actor, error)
```

- `access` (used by `get()`, `Subscribe`, `State`, `Verify`, log reads): streamer → `{streamer,
  id, AllPermissions}`; active grant → `{moderator, id, perms}`; else `ErrForbidden`. Per-streamer
  cache with a generation counter bumped by `GrantsChanged`; entries older than 30 s are reloaded.
- The **actor holds the authoritative grants** of its streamer: loaded on activation, reloaded on
  `GrantsChanged` (ctl message; if `ctl` is full, an atomic `grantsDirty` flag is set and the batch
  reloads before deciding — a revocation is never lost to a full channel).
- In `batch`, for every non-system, non-integration envelope: `env.actor = a.actorFor(env.userID)`
  — no grant → reply `ErrForbidden` without deciding. The actor's grants reflect every change
  committed before the batch began (P3). `precheck` and `prepare` use `access` instead of
  `streamerActor` (a precheck is advisory; the batch decides).
- Idempotency is already keyed by `(userID, clientCmdId)`; nothing changes.
- The manual participant of a moderator is `user:<moderatorId>` in the streamer's `participants`
  (existing `prepare`), so a moderator's typed bid shows the moderator's name (SPEC "Manual Add Cost").

### 6.2 Grant changes on live connections

| Change | Effect, in this order |
| --- | --- |
| Revoke / leave / account deleted | DB commit → `GrantsChanged` → the actor reloads; the user's subscriptions to the streamer's live auction get `error{auctionId, code:"forbidden"}` and are dropped (the socket stays open — the user may be a streamer or moderate others; ADR-0011's "close with 4403" becomes per subscription, §12); `access{streamerId, role:"none"}` to the user; `team` to the auction's subscribers. A command already in the mailbox is decided with the reloaded grants → `forbidden` |
| Permissions changed | reload; `access{streamerId, role:"moderator", permissions, preset}` to the user; if `viewAmounts` flipped, each of the user's subscriptions gets a fresh `snapshot` in the new audience (§6.3) |
| Accept / activation | reload; `team` to subscribers; `access` + `auction` (if a live auction exists) to the new moderator |

Stage 1 delivers all of this in-process. Stage 2 (several instances) needs `GrantsChanged` and the
user messages over the Valkey fan-out (ADR-0005), like M3's `integrations` messages; until then a
30 s cache TTL bounds the lag on another instance's `access` cache, while commands are still
decided by the owning actor with fresh grants.

### 6.3 Audiences (M4-03 reads, SPEC "Who sees what")

| Audience | Who | Bid `amount`/`originalAmount`/`currency` | Everything else |
| --- | --- | --- | --- |
| `full` | streamer; moderators with `viewAmounts` | yes | yes |
| `masked` | moderators without `viewAmounts` | absent | yes (lot totals, effective, chances, nicknames, messages: SPEC table) |

- `view.state(s, audience)`; `dto.MaskAmounts(*LiveEvent)` strips bid amounts from `bid.add`,
  `lot.add` and `reset` ops (a pure DTO transform, no event-type switch).
- The actor serialises each committed batch once per audience present among its subscribers
  (`full` always; `masked` lazily); a subscription records its user and audience. The tail keeps
  `full` JSON; a masked resume re-masks on demand.
- Log entries (§7.1) mask `Change`s with `field == "amount"` on bids for the masked audience.
- Built (PR 7, 2026-12-09): `dto.MaskAmounts`/`dto.MaskState` (`httpapi/dto/mask.go`); the
  actor sets a subscription's audience in `subscribe`, re-snapshots it when a grants reload
  flips `viewAmounts`, and encodes the masked `events` frame only when a masked subscriber
  exists. `GET /verify` stays with the streamer and *View amounts* (it replays the whole log);
  every other read is open to any grant. Golden `testdata/ops/masked_*.json` fixtures prove
  masked ops keep a masked client copy exact. Known gap: `queue.split` needs amounts, so a
  masked moderator cannot split; since PD-25 that is only a moderator whose streamer switched
  *View amounts* off.

### 6.4 Rollback preparation (outside the actor)

`Submit`: after decode, `if n, ok := auction.HistoryNeeded(cmd)` → `in := e.rollbackInput(ctx,
auctionID, n)` → `cmd = auction.BindHistory(cmd, in)` → mailbox as usual. `rollbackInput`:

1. Cache hit `(auction, n)` younger than 60 s → reuse (the preview just computed it). Events ≤ `n`
   never change, so the target is safe to cache; `UpToSeq` may lag — the domain reads the gap from
   the tail.
2. Semaphore: 1 per auction, 2 per instance (→ `busy` 503). Timeout 10 s (→ `unavailable`).
3. Nearest snapshot ≤ `n` (`SELECT … WHERE seq <= $n ORDER BY seq DESC LIMIT 1`), else the zero
   state; stream events `seq > snapSeq` in order (`eachEvent`, as `/verify`) into
   `auction.PrepareRollback`.

Preview (`GET …/rollback-preview?toSeq=`) runs steps 1–3, then `a.query` → `auction.DescribeRollback`
on the current state, and returns the summary with `seenSeq = state.Seq`.

### 6.5 Rate limits (per auction, now also per user)

Today's per-auction buckets (heavy, undo, spin) are shared by everyone on the auction, so a rogue
moderator could empty the undo bucket the streamer needs. M4: each bucket is kept **per (auction,
user)** with the same sizes, plus the existing per-auction bucket at 3× the size as a ceiling; the
streamer's own buckets never count toward the moderators' ceiling. New: `rollback` burst 2, then 1
per 10 s per user; preview and `state?atSeq` 1 per 2 s per user; log reads 5/s per user. The
`security.md` per-auction ceiling of 50 commands/s stays.

### 6.6 `/verify` and state at a seq

- `Verify` additionally checks every non-undone `RolledBack` in the log: re-run
  `PrepareRollback(toSeq)` with the log up to `FromSeq`, decide against the replayed state at
  `FromSeq`, and compare with the replayed state after the event. A difference is a problem
  ("rollback #K does not reproduce"). Proves P6 in production.
- `GET /auctions/{id}/state?atSeq=N` returns `state(N)` as `AuctionState` in the caller's audience
  (rollback permission; for the log's "view as it was" and for QA).

As built (PR 11, `engine/rollback.go`), choices §6.4–§6.6 leave open:

- **Who:** the preview needs what the command needs (*Roll back* and *Undo others*, PD-1) on a
  live auction (ended → 409 `ended` for the streamer, 403 for moderators, PD-16); `state?atSeq`
  needs *Roll back* only and also serves the streamer an ended auction.
- **Preparation:** one per auction at a time; a second request for the *same* `(auction, N)`
  waits for the running one instead of answering `busy`, another `N` is `busy`. It runs on a
  context detached from the request (bounded by the 10 s timeout), so a cancelled preview still
  fills the cache. The cache holds at most 16 inputs (oldest evicted) and is only used when its
  `UpToSeq` is not older than the actor's tail start, so the gap is always in the tail; the
  preview prepares once more if the tail moved past it in between. `state?atSeq` reads through
  the same preparation and cache (a preview of the same `N` after it reads nothing).
- **Submit:** before preparing, a sender the access cache does not admit to roll back is sent
  on unbound (the batch refuses it), and one whose rollback bucket is empty gets 429 at once, so
  refused rollbacks cost no log read. `toSeq ≥ seq` is not prepared (the domain refuses it).
- **Rate limits:** rollback burst 2, then 1 per 10 s per user, ceiling 3× for moderators; a
  rollback takes no extra heavy token for its size and earns an undo credit (so it can always
  be undone). Preview and `state?atSeq` share one per-user bucket, 1 per 2 s with burst 3, so a
  conflict can preview again at once. Log reads stay unlimited (not part of PR 11).
- **People:** the humans of the events read during preparation plus those of the tail, in order
  of first appearance; names from `user_logins` now (P4); a deleted user is `""` and the client
  shows "Deleted user".
- **`/verify`:** each `RolledBack` not undone (per the `UndoApplied` targets) is decided again
  against the replayed state before it, with an input prepared from the log up to `FromSeq` and
  `seenSeq = FromSeq`, by the streamer, at the event's time; the result must equal the replayed
  state after it.
- **Log:** `rolledBackBy` is the earliest rollback not undone whose range `(toSeq, fromSeq]`
  holds the entry (the one the `rolled_back` refusal names).
- **Metrics:** also `auc_rollback_prepare_cache_total{result="hit"|"miss"}`.
- **Benchmark** (`rollback_bench_test.go`; fixture of 200 lots, 10,000 bids, then renames to
  50,000 events, ~300 B each, snapshot at the end): one rollback to seq 1, prepare + decide +
  commit, p50 0.56 s, p99 0.84 s over 20 runs (each followed by its undo); peak heap 21 MB for
  the first run. Repeated rollback/undo pairs grow the heap (to ~200 MB after 20 pairs) because
  `TailMinKeep` keeps the newest 100 events whatever their size; with the rollback rate limit this
  needs minutes of deliberate alternation and is left as is. The actor answered commands in
  under 15 ms while a preparation ran, also under -race (CI asserts < 100 ms).

### 6.7 Metrics (no per-user or per-auction labels)

`auc_grants_reloads_total`, `auc_forbidden_total{kind="command"|"read"}`,
`auc_rollback_prepare_seconds` (histogram), `auc_rollbacks_total{result}`,
`auc_invites_total{action="create"|"accept"|"revoke", result}`, `auc_moderator_imports_total{result}`.

---

## 7. HTTP API, realtime, DTOs (engineer B; C consumes)

### 7.1 Routes (all `/api/v1`, session + SameOrigin; `S` = streamer only, `G` = streamer or grant)

| Method, path | Who | Request | 2xx | Errors |
| --- | --- | --- | --- | --- |
| `GET /moderators` | S | — | `ModeratorList` | — |
| `PUT /moderators/{id}` | S | `ModeratorUpdate{version, preset, permissions}` | `Moderator` | 400 · 404 · 409 `conflict` (`seq` = version) |
| `DELETE /moderators/{id}` | S | — | 204 | 404 |
| `POST /moderators/invites` | S | `InviteCreate{preset, permissions}` | 201 `InviteCreated{invite, url}` | 400 · 409 `limit` (`invites`) · 429 |
| `DELETE /moderators/invites/{id}` | S | — | 204 | 404 · 409 `invite_used` |
| `GET /moderators/twitch/import?returnTo=` | S | — | 302 to Twitch | 302 `/login` |
| `GET /moderators/twitch/callback` | S | — | 303 `returnTo?imported=&pending=&skipped=[&limited=][&truncated=1][&gone=]` or `?import_error=` | — |
| `POST /invites/preview` | user | `InviteToken{token}` | `InvitePreview` | 404 `invite_invalid` · 429 |
| `POST /invites/accept` | user | `InviteToken{token}` | `Moderating` | 404 `invite_invalid` · 409 `own_invite` · 409 `already_moderator` · 409 `limit` (`moderators`) · 429 |
| `GET /moderating` | user | — | `ModeratingList` | — |
| `DELETE /moderating/{streamerId}` | user | — | 204 | 404 |
| `GET /auctions/{id}`, `POST …/commands`, `GET …/verify` | G | unchanged | unchanged | + 403 `forbidden` |
| `GET /auctions/{id}/events?before=&limit=&actor=&categories=` | G | — | `EventLog` (newest first, ≤ 50, keyset by seq) | 400 · 403 · 404 |
| `GET /auctions/{id}/rollback-preview?toSeq=` | G + rollback | — | `RollbackPreview` | 400 · 403 · 409 `ended` · 429 · 503 `busy` |
| `GET /auctions/{id}/state?atSeq=` | G + rollback | — | `AuctionState` | 400 · 403 · 429 |
| `GET/POST /auctions/{id}/redemptions[/settle]` | S, or G + refunds (PD-6) | unchanged | unchanged | — |

`undo` and `rollback` go through `POST /auctions/{id}/commands` (`rollback {toSeq, seenSeq}`). New
error codes: `invite_invalid`, `invite_used`, `own_invite`, `already_moderator`, `rolled_back`
(409, `seq`), `too_many_dependents` (409, `seq`); `limit` gains `"moderators"` and `"invites"`.
Bodies with tokens are never logged; `/invites/*` responses send `Referrer-Policy: no-referrer`
and `Cache-Control: no-store`.

### 7.2 DTOs (`dto/moderators.go`, `dto/log.go`)

```go
type Moderator struct {
    ID          string    `json:"id"`                    // grant id
    UserID      string    `json:"userId,omitempty"`      // empty while pending
    Name        string    `json:"name"`                  // user_logins display name, or the pending Twitch name
    Status      string    `json:"status"`                // pending | active
    Source      string    `json:"source"`                // invite | twitch
    Preset      string    `json:"preset"`                // helper | moderator | cohost | custom
    Permissions []string  `json:"permissions"`           // wire names
    Version     int       `json:"version"`
    ExpiresAt   *time.Time `json:"expiresAt,omitempty"`  // pending
    Blocked     string    `json:"blocked,omitempty"`     // "limit" while a pending row cannot activate
}
type Invite struct { ID string; Preset string; Permissions []string; CreatedAt, ExpiresAt time.Time; State string /* open|used|revoked|expired */; UsedBy string `json:",omitempty"` }
type ModeratorList struct { Items []Moderator `json:"items"`; Invites []Invite `json:"invites"`; Limit int `json:"limit"` /* 0 = unlimited */ }
type ModeratorUpdate struct { Version int; Preset string; Permissions []string }
type InviteCreate struct { Preset string; Permissions []string }
type InviteCreated struct { Invite Invite `json:"invite"`; URL string `json:"url"` }
type InviteToken struct { Token string `json:"token"` } // 43 chars base64url
type InvitePreview struct { StreamerHandle, StreamerName, Preset string; Permissions []string; ExpiresAt time.Time }
type Moderating struct {
    StreamerID, StreamerHandle, StreamerName string
    Preset string; Permissions []string
    LiveAuction *AuctionSummary `json:"liveAuction" tstype:"AuctionSummary | null,required"`
    Display DisplayView `json:"display"` // PD-15: the streamer's hideAmounts, showChances, pinning
}
type ModeratingList struct { Items []Moderating `json:"items"` }

// AuctionState gains:
Viewer Viewer       `json:"viewer"` // {role: streamer|moderator, permissions: []string} — what this socket may do
Team   []TeamMember `json:"team"`   // streamer + active moderators
type TeamMember struct { UserID, Name, Role string } // role: streamer | moderator

// dto/log.go
type EventLog struct { Items []LogEntry `json:"items"`; NextBefore int64 `json:"nextBefore,omitempty"`; People map[string]string `json:"people"` /* actor id → name */ ; Lots map[string]LogLot `json:"lots"` }
type LogEntry struct {
    Seq, CmdSeq int64; Type, Category string; At time.Time
    Actor EventActor
    Causation int64 `json:"causation,omitempty"`
    Changes []auction.Change `json:"changes"`     // masked per audience
    Undoable bool `json:"undoable"`              // static hint; the server decides on undo
    UndoneBy int64 `json:"undoneBy,omitempty"`   // seq of the UndoApplied
    RolledBackBy int64 `json:"rolledBackBy,omitempty"` // seq of the RolledBack whose range holds it
}
type LogLot struct { Number int; Name string } // current or last known name, for "lot #12 Silksong"
type RollbackPreview struct {
    ToSeq, SeenSeq int64
    LotsRestored, LotsRemoved, LotsChanged, ManualBidsRestored, ManualBidsRemoved int
    Requeued, KeptRemoved int    // paid bids sent to the queue / that stay removed
    MetaChanged bool
    People []string `json:"people"` // names of humans whose actions are reverted
    Blocked string `json:"blocked,omitempty"` // "negative_lot" | "limit" — the confirm would fail
}
```

Log query (`actor` = `streamer:<id>` | `moderator:<id>` | `integration` | `system`; categories from
`auction.CategoryOf`, mapped to event types by the domain):

```sql
SELECT seq, type, at, actor_kind, actor_id, causation, cmd_seq, client_user_id, client_cmd_id, data
  FROM auction_events
 WHERE auction_id = $1 AND seq < $before
   AND ($kind = '' OR actor_kind = $kind) AND ($actor::uuid IS NULL OR actor_id = $actor)
   AND ($types::text[] IS NULL OR type = ANY($types))
 ORDER BY seq DESC LIMIT $limit + 1;
-- undone / rolled-back flags: UndoApplied targets and RolledBack ranges of the auction
-- (SELECT … WHERE auction_id = $1 AND type IN ('UndoApplied','RolledBack','RollbackReverted'))
```

Names are joined at read time (P4): actors from `user_logins` (display name of the twitch login;
missing → "Deleted user"), integration → "Twitch", system → none; nicknames from `participants`
(erased → "Anonymous"); messages are not shown in the log. As built (PR 8): `People` holds both
user ids and participant ids; a missing user is left out and the client shows the translated
"Deleted user". `cmd_seq` is written on every commit (the event's own seq for `AuctionCreated`);
rows without it (written before M4) group by a run of consecutive events with the same submitter
and `clientCmdId` on the page. `undoneBy` comes from the `UndoApplied` events after the page's
oldest seq. A moderator reads the log of a live auction only (PD-16); the streamer also of an
ended one. Erasure never edits `auction_events`
(ADR-0004/0013); the log simply resolves the new nickname. Retention: the log lives as long as the
auction (ADR-0013 §1); nothing new to expire.

### 7.3 Realtime

| Change | Detail |
| --- | --- |
| user message `access` | `{type, streamerId, role: "moderator"\|"none", permissions?, preset?}` — the user's grant changed; the client updates controls or leaves |
| user message `moderators` | `{type, streamerId}` to the streamer when their own moderators list changes; the Settings page refetches it (as built, QA; below) |
| auction message `team` | `{type:"team", auctionId, team: TeamMember[]}` to the auction's subscribers when the team changes |
| `error{auctionId, code:"forbidden"}` | the subscription ended (access revoked); the client leaves the auction without reconnecting |
| user message `auction` | gains `streamerId`; also sent to the streamer's active moderators |
| user message `settings` | also sent to moderators when the streamer's display settings change (PD-15), with `streamerId` |
| snapshot | per audience; `viewer`, `team` |
| `LiveEvent` | unchanged: `actor{kind,id}` is enough for badges (names come from `team`) |
| ops | none new; a `RolledBack` arrives as ordinary ops or one `reset` |

As built (QA, 2026-12-09): browser QA found the streamer's open Settings → Moderators showing
"No moderators yet" after an invite was accepted, until a reload: `access` reaches only the
moderator and `team` only an auction's subscribers, and Settings follows no auction. A user
message `moderators` `{type, streamerId}` now goes to the streamer whenever their own list
(`GET /moderators`: grants and invites) changes, after the commit: an invite accepted, created
or revoked, a grant updated or removed, a moderator leaving (`DELETE /moderating/{streamerId}`),
a Twitch import, and a pending import activated on the moderator's login. It carries no list
and never the invite URL; the page refetches. `ModeratorsSection` refetches on it and after a
reconnect (Settings holds the socket), without a loading state; a failed refetch keeps the list.
An open permission editor keeps its draft (a changed grant still answers Save with `conflict`);
the editor or remove dialog of a moderator who is gone, and the revoke dialog of an invite no
longer open, close. The store queues at most one fetch behind a running one, so answers never
apply out of order.

### 7.4 Config

| Variable | Default | Notes |
| --- | --- | --- |
| `MAX_MODERATORS` | `0` (unlimited) | until M9 sets it per plan (PD-11); QA runs with `1` |
| `INVITE_TTL` | `24h` | not configurable in production (SPEC); dev/test may shorten |

---

## 8. Frontend (engineer C; UI design by the frontend agent)

| Story | Work (under `frontend/src/`) |
| --- | --- |
| M4-01 | route `/invite` (**public**, not `requiresAuth`: the view moves the `#t=` token into `sessionStorage` and strips the hash *before* any redirect, because the guard's `returnTo` is `to.fullPath`, which includes the hash and would put the token into the login URL); if logged out → `/login?returnTo=/invite`; preview card (streamer, preset, permissions) → Accept → `/mod/:handle`. `settings` section `#moderators` (`features/moderators/ModeratorsSection.vue`): list (active, pending with expiry and "waiting for login"/"plan limit"), invite dialog (preset, toggles, copy link once, "expires in 24 h" — as built: the time left until the created invite's `expiresAt`, so a shorter dev `INVITE_TTL` shows), open invites with Revoke, "Import from Twitch" (top-level navigation; toast from `?imported=…`/`?import_error=`) |
| M4-02 | `features/moderators/PermissionEditor.vue` (preset select + toggles; shows "(changed)"; Save with `version`, 409 → refetch); presets and names from generated `commands.ts` |
| M4-03 | `features/auction/capabilities.ts`: `can(perm)` from `state.viewer`; every control hides or disables by it; `forbidden` answers show "You no longer have permission to …" and refetch `/moderating`. No security relies on the UI |
| M4-04 | `features/auction/log/EventLogPanel.vue`: newest first, grouped by `cmdSeq`, filters (person from `team` + "Twitch" + "System"; categories), infinite scroll (`before`), live updates (as built: while open, a new `LiveEvent` refetches the newest page, debounced
500 ms, since only the server describes events; more than a page behind starts the list over), entries render `changes` with names from `people`/`lots`; undone and rolled-back entries greyed with "undone by …" |
| M4-05 | "Undo" on an entry → `undo{seqs: CommandTargets}`; `dependents` → dialog listing them (via the log entries) → confirm sends the union; `too_many_dependents` → offer rollback; `rolled_back` → offer "undo the rollback" |
| M4-06 | "Roll back to here" on an entry → preview dialog (counts, people affected, paid notes "N Twitch bids go back to the queue", "M refunded bids stay removed", "Timer and wheel are not changed") → `rollback{toSeq, seenSeq}`; `conflict` → re-preview; the `RolledBack` entry offers Undo |
| M4-07 | `features/auction/useActorBadges.ts`: for each `LiveEvent` whose actor is not the viewing user, collect lot ids and bid ids from its ops (`lot.add/update/remove`, `bid.add.where`/`bid.id`) → badge `{name, kind}` on that row/card for 5 s (latest wins); integration → "Twitch", system → none (PD-18) |
| M4-08 | route `/mod/:handle` (`requiresAuth`, no handle needed) → `features/moderation/ModeratorView.vue`; `/mod` lists `GET /moderating`. Layout ≥ 900 px reuses the board components with capabilities; below it the phone layout. `/` for a user without a handle who moderates someone → `/mod` instead of the handle picker |
| all | `useAuctionStore.loadFor(auctionId)` next to `load()`; `ws.ts`: `onAccess`, `onTeam`, per-subscription `forbidden` → leave; `commandErrors.ts`: new codes; i18n `moderators.*`, `invite.*`, `log.*`, `rollback.*`, `badges.*` (en + ru) |

As built (PR 12, M4-07): `useActorBadges()` is one small Pinia store per app, so every board
component (and the moderator view of M4-08) reads the same badges; the auction store gained
`onLiveEvents(listener)`, called after a batch applies with the state before it. Choices the
table leaves open: a `lot.update` whose header differs from the previous state only in
`effective` (a locked lot following the others' totals) is not badged; `lot.order`,
`bid.remove`, `reset` (a rollback sent as one op) and `names` badge nothing; a bid added to a
lot badges both the lot row and the bid (queue card, or row in the lot's bids dialog); an actor
without an id is not badged (it cannot be told from oneself); a person no longer on the team
shows as "Someone". The badge is "Changed by {name}" for screen readers, and a polite live
region announces a teammate's change ("Bob changed lot #3 Silksong"); Twitch changes are badged
but not announced. The team list sits in the top bar (avatars, a popover with name, role and
"(you)") and appears once the streamer has at least one moderator.

As built (PR 11, M4-06): "Roll back to here" sits next to Undo on each log action except the
newest and rolls back to the action's last event (`toSeq` = the group's highest seq), shown with
*Roll back* and *Undo others* on a live auction, on the board and in the moderator view (both use
`EventLogPanel`). The preview dialog (`RollbackDialog`) lists only the counts that are not zero,
the people, the two paid notes, "Timer and wheel are not changed" and a `blocked` reason (confirm
disabled); a preview with nothing to change disables confirm too. A `conflict` on confirm loads
a new preview with a "someone changed the auction meanwhile" notice and no toast. The undo
dialog's hints get buttons for the same viewers: `too_many_dependents` and the third-round
suggestion open the preview for `seq − 1` ("before #seq"); `rolled_back` sends `undo{[rollback
seq]}` through the undo flow. `rollback` joined `CommandPayloads`, and the log filter gained the
*Rollback* category.

**Phone layout at 360 px (M4-08, high level).** One column, no drag and drop. Top: auction name,
timer (controls only with `timer`), connection pill. Tabs: **Queue** (cards: Place in lot… picker,
New lot, Split, Delete — each only with its permission; paid-bid removal opens the paid dialog),
**Lots** (search by name or `#number`, total and chance, rename, pin, add cost if allowed; bids of a
lot in a sheet), **Log** (own and others' actions, Undo; Roll back with the full preview — PD-22),
**Team** (who is on the team, own permissions, Leave). Amounts follow the audience and the
streamer's Hide amounts (PD-15). Touch targets ≥ 44 px; works with the on-screen keyboard open.

As built (PR 13, 2026-12-09), where this section left the choice open:

- **Breakpoint.** `ModeratorBoard.vue` has two columns from 900 px, like the streamer's board (1024 px until
  2027-01-01); everything below it gets the phone layout. Since the UX review of 2026-12-31 that layout is the streamer's
  too (`features/auction/components/PhoneBoard.vue`); Team is the moderator's own tab.
- **Frame.** `/mod` and `/mod/:handle` use a slim header (`ModerationFrame.vue`: home, own board
  for streamers, log out) instead of `AppShell`. The rail links to streamer-only pages and does
  not fit 360 px.
- **Display (PD-15).** `GET /moderating` → `display` feeds
  `useSettingsStore().setModeratedDisplay()` while the view is open, so `effectiveHideAmounts` is
  the streamer's everywhere, the shared dialogs included. Until the list answers, amounts are
  hidden. Show chances and pinning come from `display`. Sorting is local to the tab (lots by
  amount, queue by the desktop sort control). The streamer's timer step is not in `DisplayView`,
  so ± and reset use the default step (1 min). The moderator's own settings are neither read nor
  written.
- **Following.** `useAuctionStore.loadFor(id)` checks access with `GET /auctions/{id}` (403 →
  phase `forbidden`) and subscribes. The view follows `liveAuction.id` from the list, which the
  moderated streamer's `auction`/`settings` messages refetch (`features/moderation/store.ts`). The
  user's own `auction` announcements no longer reload a moderated board. After `forbidden`
  nothing is followed again on that visit.
- **Log tab.** It shows the same `EventLogPanel` as the desktop's panel over the lots, in the page
  (`inline`), so undo (PR 9) and rollback (PR 11) are the same on both.
- **Lots tab.** It also offers Add lot (`lot.add` without amount, Edit lots) and Delete
  (second tap confirms; paid bids → the paid dialog). Merge and Set total stay on the desktop.
  Lists render 50 rows at a time, with "Show more".
- **Desktop leaves out** the wheel link (`/wheel` spins the user's own auction) and the user's
  own Twitch pill (`BoardTopBar` and `PhoneHeader`, `moderated` prop), new auction and saves. A Co-host can end the
  auction but cannot spin the wheel from the moderator view yet.
- **Entry points.** The invite page's Continue goes to `/mod/:handle`. `/` for a user without a
  handle redirects to `/mod` when `GET /moderating` lists anyone (route meta `moderatorHome`);
  other streamer routes still ask for a handle.

As built (QA, 2026-12-09), from the browser re-run at 360 px with touch emulation:

- **Touch targets** are a design-system rule: under `(pointer: coarse)` small buttons, icon
  buttons (32 and 40 px), small fields, segmented controls, filter chips and the toast's action
  and Dismiss grow to `--touch-target-min` (44 px). A mouse keeps the compact sizes.
- **Split sheet.** Below 480 px of dialog width (a container query, not the viewport) each row
  wraps: the lot on a full-width line, amount, share and remove on the next; the rows no longer
  scroll inside the sheet.
- **Toasts** stay at the top on phones, except while a side sheet (the log) is the only open
  layer: it fills the screen with its close button top right, so they go to the bottom. A dialog
  over it (a bottom sheet) sends them back to the top, off its confirm button.
- **Team tab** lists the granted permissions without *Review AI*, which gates nothing until M6.

As built (QA, 2026-12-31), from the browser run of §10.3:

- **Log (M4-04, M4-05).** An undo, a rollback or a reconnect refetches every loaded page, since it
  may mark entries of any age; other events still refetch the newest page only. Moderators lose
  the Log button and tab when the auction ends (PD-16).
- **Invites (M4-01).** Open invites count down in Settings and leave the list when they expire;
  the server sends no message for that.

---

## 9. Work split and implementation order

| Engineer | Owns |
| --- | --- |
| A — domain + engine | `backend/internal/auction/**`, `backend/internal/engine/**` (incl. fixtures) |
| B — platform | `backend/internal/{moderators,auth,httpapi,realtime,app,config,migrations,jobs,twitch}/**`, `tygo.yaml`, generated TS, `.env.example` |
| C — frontend | `frontend/**` except `generated/` |

PR-sized steps (each merges green; stubs answer `invalid "not implemented"` / 501 until filled):

| # | Story | Owner | PR |
| --- | --- | --- | --- |
| 1 | M4-02 | A | `Presets`, `Names`/`ParsePermissions`, `PermRollback` (PD-1), Refunds for any paid choice (PD-5), `Rollback` wire type with stub decide, `HistoryNeeded`/`BindHistory`/`PrepareRollback` signatures, new codes; `Describe`/`CategoryOf`/`CommandTargets` signatures |
| 2 | M4-01/02 | B | migration 00011; `internal/moderators` store; DTOs §7.2, protocol constants §7.3; generated TS; routes returning 501 |
| 3 | M4-03 | A | `Grants` interface, `access`, `actorFor` in the batch, `GrantsChanged`, precheck/prepare with resolved actor, per-user rate buckets, subscription records user + audience, revoke drops subscriptions; **e2e "moderator without Delete → 403"** (Done when 1) |
| 4 | M4-01 | B + C | invites: create/list/revoke/preview/accept with the limit transaction, cleanup job; `/invite` page, invite dialog |
| 5 | M4-02 | B + C | `GET/PUT/DELETE /moderators`, `/moderating`, `access`/`team`/`auction` messages; `ModeratorsSection`, `PermissionEditor`, capabilities gating on the board |
| 6 | M4-01 | B + C | Twitch import (OAuth one-shot, Get Moderators paging, revoke), `ActivatePending` in the login callback; fake Twitch gets `/helix/moderation/moderators` |
| 7 | M4-03 | A | audiences: `MaskAmounts`, per-audience snapshot/frames, re-snapshot on `viewAmounts` change; fixture for a masked frame |
| 8 | M4-04 | A + B + C | `Describe` for every event type, `cmd_seq` written on commit, `GET /events` with names and flags; `EventLogPanel` |
| 9 | M4-05 | A + C | `footprint`, rolled-back refusal, `too_many_dependents`, undo of `RolledBack` (after 10); undo from the log with the dependents dialog |
| 10 | M4-06 | A | `PrepareRollback`, rollback decide, `RolledBack`/`RollbackReverted` Apply/Invert/Touches, `DescribeRollback`; property + fuzz tests (§10.1) |
| 11 | M4-06 | A + B + C | engine preparation (semaphore, cache), preview and `state?atSeq` endpoints, `/verify` extension, rollback rate limit, 10k-bid benchmark; rollback dialog |
| 12 | M4-07 | C | badges, team list on the board |
| 13 | M4-08 | C | `/mod`, `/mod/:handle`, phone layout |
| 14 | all | QA | §10.3 |

Interfaces first: PRs 1 and 2 on day 1–2; C works against fixtures until 3–5 land.

---

## 10. Tests and QA

### 10.1 Domain (A, CI)

- **Permissions table test:** for every wire command in `ClientCommandTypes` × every single
  permission bit: decide as a moderator with all bits except that one → `forbidden` exactly when
  §3.1 lists the bit (incl. `paidBids` variants, `lot.add` with/without amount, `lots.replace`
  modes); a test fails when a new command is added without a row here. The M3 test "accept with
  Delete only → ok" becomes "accept without Refunds → `forbidden`" (PD-5).
- Presets equal §3.2; `PresetOf`, `ParsePermissions` round trip; unknown names refused.
- **Dependents:** table tests for the footprint (rename then bids → none; move then merge → merge;
  lot add then bids → bids; paid refund among dependents → `not_invertible`); transitive closure;
  `rolled_back`; `too_many_dependents` at 51; undo of an integration's auto-placement needs
  `undoOthers`.
- **Rollback property test** (`rollback_property_test.go`, existing random command generator
  extended with `receiveBid`, paid removals with both choices, `twitchCanceled`, undo, earlier
  rollbacks; 200 seeds × sequences up to 400 events; for every `N` in a random sample of 20 seqs
  plus seq 1 and seq − 1):
  1. `R = Apply(current, Decide(rollback{N}))` passes `Check`; touches are complete (existing
     helper).
  2. Manual bids, lot ids/order/numbers/headers and meta of `R` equal `state(N)`.
  3. **If no paid arrival or removal happened after `N`: `R`'s lots, queue and meta deep-equal
     `state(N)`** (normalised, as the undo property test) — the generator has a "no integration"
     mode so this branch runs on every seed.
  4. P5: per inbox id, Σ amounts in `R` == Σ in current; no redemption appears that is not in the
     current state; `requeued`/`keptRemoved` match the rule.
  5. Timer, spin, `NextLotNumber` of `R` equal current.
  6. Undo of the rollback right after it gives back the current state exactly.
  7. Replay of the log from seq 1 reaches `R` (determinism); a second `rollback{N}` right after is
     a no-op (no events).
- **Fuzz:** `FuzzRollback(f *testing.F)` decodes the fuzz bytes into a command script (the same
  generator driven by the bytes) and asserts 1, 3, 4, 6. Seed corpus: the property test's failure
  cases. Runs 60 s in CI nightly, 5 s per PR.
- `SeenSeq` conflict only for human actors; gap outside the tail → `conflict`; negative lot →
  `conflict`; caps; JSON round trip of `RolledBack`; `Describe` covers every event type (a test
  fails for a type without a description).

### 10.2 Engine and platform (A, B, CI on Postgres)

- **Done when 1, e2e (`app/moderator_e2e_test.go`):** streamer creates an auction with lots and
  queue bids; invites; user M accepts as Helper; M's `lot.delete`, `bid.remove`, `queue.delete`,
  `lots.clear`, `lots.replace{replace}` each → **HTTP 403 `forbidden`**, state unchanged (`/verify`
  ok, seq unchanged); `lot.rename` → 200. Streamer turns `delete` on → M's `lot.delete` → 200.
  Revoke while M has a command in flight (blocked mailbox in the test) → that command `forbidden`;
  M's subscription gets `error{forbidden}`; M's `GET /auctions/{id}` → 403. Same with M's socket
  owning a second subscription to M's own auction: that one keeps working.
- IDOR (`idor_test.go` extended): a moderator of streamer A gets 403 on every auction route of
  streamer B, on `/moderators`, `/settings` writes on A's behalf (impossible by design: per user),
  `/redemptions`, saves, integrations.
- Invites: single use under 20 concurrent accepts (one grant); expired, revoked, used → same 404;
  own invite → 409 and still usable; limit 1 with two concurrent accepts → one 409 `limit`;
  token never in logs (log capture asserts); preview rate limit.
- Import against the fake: paging over 250 moderators; wrong account / missing scope → nothing
  stored and token revoked; existing user → active; new user → pending → login activates; limit;
  re-import skips; pending expiry job.
- Audiences: masked frames and snapshots carry no `amount` anywhere (JSON walk); toggling
  `viewAmounts` re-snapshots; the DTO privacy test extended.
- Rollback: restart after a rollback reproduces state; `/verify` re-checks every `RolledBack`;
  preview then confirm uses the cache; concurrent preparation limited; **benchmark** on a fixture of
  10,000 bids and 50,000 events: `rollback{toSeq: 1}` prepare + decide + commit — budget p99 < 3 s,
  peak heap < 200 MB, the actor keeps answering other commands in < 100 ms meanwhile (assert the
  last one in CI). As built (2026-12-09, after CI failed on main): CI asserts the 95th percentile
  of those answers under 100 ms and logs the slowest. With `-race` on a loaded machine p95 was
  5–13 ms, but single answers reached 132–615 ms (a slow commit or GC pause), which made the
  max-based assertion flaky.
- Log API: paging, actor and category filters, names after erasure ("Anonymous"), deleted
  moderator ("Deleted user"), masking.

### 10.3 QA in a real browser (two accounts via the fake login, `MAX_MODERATORS=1` and unlimited)

| Story | Steps | Pass when |
| --- | --- | --- |
| M4-01 | Create an invite as Moderator preset; open the link in a private window; log in as user M; accept. Reuse the link. Create and revoke another; open it. Let one expire (dev `INVITE_TTL=1m`). Import from the fake Twitch with M2 (logged in before) and M3 (never) | M sees the streamer in `/mod`; reused/revoked/expired links show the same "invalid" page; the token is in no server log line or network request URL; M2 active at once, M3 pending until M3 logs in, then active; with limit 1 the second acceptance is refused with the plan message |
| M4-02 | Change M from Helper to Co-host, untick Timer; then Moderator preset | M's controls change within a second without reload; list shows "Co-host (changed)" |
| M4-03 | As Helper, use DevTools to POST `lot.delete` to the commands URL. Remove M while M's board is open | **403 `forbidden`**, nothing changes in either tab; after removal M's board says access ended and leaves; M's own auction tab (if any) keeps working |
| M4-04 | Do 20 actions as streamer, M and Twitch (fake redemptions); filter by M, by "Queue", by "Twitch" | Each entry shows who, when, before → after; filters work; amounts hidden for M without View amounts |
| M4-05 | M renames lot A, streamer adds bids to A, M undoes the rename. Move a bid into A then merge A into B; undo the move. Undo the streamer's action as Helper. Undo an auto-placed Twitch bid | Rename undone alone; move asks to undo the merge too; Helper refused; auto-placement goes back to the queue |
| M4-06 | Note the board at event N (`/state?atSeq=N` side by side), act for 30 events incl. a Twitch redemption auto-added and a refunded one, roll back to N; undo the rollback; roll back to seq 1 | **Board equals the `atSeq` view except the documented carve-outs** (new Twitch bid in the queue, refunded bid absent, timer unchanged); with no Twitch activity it is identical; undo restores the pre-rollback board; `/verify` ok after each step |
| M4-07 | Streamer watches while M and Twitch act | Badge with M's name (and "Twitch") on the changed lot or bid for ~5 s; none for the streamer's own actions |
| M4-08 | M on a 360 × 740 phone emulation and a real phone: place, new lot, split, delete, timer, log undo, rollback preview | No horizontal scroll; every action reachable; controls follow permissions |

**M4 "Done when" (same build):**

1. **Server-side rejection:** the M4-03 QA step and the e2e test in §10.2 — a moderator without
   *Delete* gets 403 `forbidden` for every deleting command, sent by hand, not only hidden in the UI.
2. **Rollback reproduces:** the property and fuzz tests in §10.1 (incl. the exact-equality branch),
   `/verify` after every QA rollback, and the M4-06 QA step.

---

## 11. Product decisions

> **Decided by the product owner (2026-12-08):** every point below as recommended in the review
> draft. Recorded in `SPEC.md` *Product decisions* → Moderators.

| # | Question | Alternatives considered | Decision and reason |
| --- | --- | --- | --- |
| PD-1 | Who may roll back? | streamer only; anyone with *Undo others* plus every permission the reverted events needed (unpredictable: "why here but not there?") | **A new permission *Roll back*** (needs *Undo others* too), on only in Co-host. Clear and grantable; Co-host is the trusted preset |
| PD-2 | Does rollback change the timer? | restore the timer value at N, paused | **Never.** The timer is the live clock; rolling back lots must not end or restart the countdown |
| PD-3 | What "rollback reproduces that exact state" means | refuse rollback whenever a paid bid arrived or was removed after N | **As §4.5:** exact for lots, bids, queue, name/type, except paid bids that arrived after N (go to the queue) or were removed after N (stay removed); timer, wheel spin and lot numbering are not rolled back. The alternative would make rollback unusable during a stream; payments are never lost or resurrected |
| PD-4 | Someone acts between preview and confirm | always roll back whatever happened | **Refuse if a person acted** since the preview (Twitch and timer events tolerated) and preview again. Nobody's later work is reverted unseen |
| PD-5 | "Remove without refund" of paid bids by moderators (M3: the command's own permission sufficed) | keep *Delete*; a new permission *Remove paid bids* | **Any paid removal needs *Refunds*** (both choices). Removal without refund spends a viewer's points irreversibly; it sits with the person trusted with refunds. Streamers are unaffected; Helper and Moderator presets cannot remove paid bids, only move them |
| PD-6 | Where does *Refunds* apply beyond the board? | board only; also `/redemptions` | **Board and the end-of-auction settle dialog.** A Co-host who ends the auction can finish it; the redemptions page spans past auctions and stays the streamer's |
| PD-7 | Default preset for imported Twitch moderators | Moderator; ask at import | **Helper** (least privilege), editable afterwards; the import screen says so |
| PD-8 | Do imported moderators confirm before becoming active? | accept like an invite | **Active on first login**, with a one-time notice and a Leave button. The streamer chose them on Twitch |
| PD-9 | How long are pending imports kept? | 7 / 90 days / forever | **30 days**, then deleted; a re-import restarts it (data minimisation) |
| PD-10 | Import: one-shot, or keep a token and sync? | stored token, automatic adds and removals | **One-shot**, token revoked; re-import only adds and lists people who are no longer Twitch moderators. No stored token, no surprise removals during a stream |
| PD-11 | Plan limit (Free: 1 moderator) before billing exists | enforce 1 for everyone now | **Build the check now, unlimited until M9** sets plan values (config `MAX_MODERATORS`); tested with 1 |
| PD-12 | What counts toward the limit? | also pending imports; also open invites | **Active grants only.** Pending rows and invites grant nothing; acceptance and activation re-check |
| PD-13 | Can a moderator create the next auction? | Co-host via a new permission | **Streamer only** in M4; revisit if streamers ask |
| PD-14 | What does *Edit settings* cover? | also the streamer's settings page | **The auction's name and type** (AI rules in M6). Settings are account-wide and affect future auctions |
| PD-15 | Do the streamer's *Hide amounts* and *Show chances* apply on moderators' screens? | moderators choose | **Yes.** A blind auction is a show decision; *View amounts* still governs per-person amounts |
| PD-16 | What can moderators see besides the live auction? | ended auctions and their logs | **The live auction and its log only** in M4; history becomes public in M5 |
| PD-17 | Undo of an action older than the in-memory tail (~1,000 events) | load the log from the database | **Refuse with "use roll back".** Rollback covers it; undo stays fast and simple |
| PD-18 | Who sees badges, and for how long? | streamer only; until the next change | **Everyone on the board, 5 s,** never for one's own actions; Twitch shown as "Twitch", timer expiry not badged |
| PD-19 | Accepting an invite when already a moderator | consume it and replace the permissions | **Refuse; the invite stays unused.** Permissions change only in the streamer's list |
| PD-20 | Who sees the event log? | only with *Undo others* | **Everyone with a grant**, amounts masked without *View amounts* (SPEC: every action is logged with who did it) |
| PD-21 | Removed or deleted moderators in the log | always "Former moderator" | **Their current name; "Deleted user" after account deletion.** The streamer needs to know who did what |
| PD-22 | Rollback on a phone | desktop only | **Allowed, with the same preview.** Moderators may only have a phone during a stream |
| PD-23 | Can moderators remove themselves? | only the streamer removes | **Yes ("Leave")** |
| PD-25 | Do the presets include *View amounts*? | Co-host only | **Every preset (2026-12-09).** The board, amounts included, is on stream anyway, so hiding them from moderators protects nothing. The streamer can still switch it off per moderator, who then reads the masked audience (§6.3). *Hide amounts* stays a display setting and is not enforced on the server for moderators |
| PD-24 | What "undo one action" undoes from the log | single events | **All events of the command** (e.g. a lot with its first bid), never the timer auto-extension; single events stay possible through the API |

Not re-asked: login with Twitch; single-use 24 h invites; managing moderators is streamer-only;
paid bid arrivals and paid removals are never undone; one live auction per streamer.

---

## 12. Docs updated with this design (2026-12-08)

- **ADR-0004** ("Revised 2026-12-08 (M4)"): dependents use the undo footprint (§4.3), not
  `touches`; `RolledBack` payload, `RollbackReverted`, paid carve-outs (P5), timer/spin/lot
  numbers not rolled back, preparation outside the actor, `rolled_back` and `too_many_dependents`.
- **ADR-0011** ("Revised 2026-12-08 (M4)"): invite URL uses a fragment and preview/accept take the
  token in a POST body; import is a one-shot consent with `moderation:read`, token revoked;
  revocation ends the affected subscriptions (`error{forbidden}`) instead of closing every socket
  of the user with 4403 (`Hub.CloseUser` stays for "log out everywhere"); grant statuses
  `pending`/`active`; limit from config until M9.
- **SPEC.md:** permission table (*Group lots* as before, *Edit settings* as implemented, new *Roll
  back*), paid-removal wording (PD-5), *Product decisions* → Moderators.
- **security.md:** per-user undo/heavy/rollback buckets (§6.5); invite limits (≤ 10 open);
  revocation per subscription; paid removals need *Refunds*.
- **README.md** Q13: downgrade keeps M4's statuses; M9 adds `suspended`.
- **capacity.md:** privileged sockets per auction include moderators (≤ 20 per auction); rollback
  preparation cost (§4.5).
- **m3-design.md §2.2 rule 2** is amended by PD-5 (§4.6 here); m3-design gets a one-line pointer.
