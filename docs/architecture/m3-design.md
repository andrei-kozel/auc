# M3 "First integration (Twitch channel points)" — binding design

Status: binding for M3 · Date: 2026-11-22 (revised the same day for the product owner's §11
decisions, and for the event order of paid removals, `ErrStillCounted` and `LotNameKey` vectors
agreed during implementation) · Stories: `ROADMAP.md` §M3 (M3-01…M3-07; M3-06 reworded, §1)
Builds on: [`m1-design.md`](m1-design.md) incl. §12/§12.1, [`m2-design.md`](m2-design.md), ADR-0003/0004/
0007/0011/0012/0013, `SPEC.md` "Integrations", "Bid data model", "Ending the auction".
Revised ADRs: 0004, 0007 ("Revised 2026-11-22 (M3)" notes). Also updated: `README.md` §2,
`capacity.md` (EventSub subscriptions).

Four engineers build against this document in parallel. A shape listed here changes only with this
file in the same PR. Product decisions and the remaining open point are in §11.

**Contents:** 1 Scope · 2 Domain · 3 Migration `00009` · 4 Engine · 5 Twitch (connect, EventSub,
Helix, rewards) · 6 Ingest, inbox, redemptions · 7 HTTP, realtime, DTOs · 8 Frontend · 9 Work split ·
10 Tests, local Twitch, QA · 11 Decisions and open points

---

## 1. Scope

| In M3 | Deferred |
| --- | --- |
| "Connect Twitch channel points" (separate OAuth consent), encrypted tokens, refresh, hourly validation, revoke → `needs_reauth` | Tip services, Kick (M7); conduits (Stage 3) |
| EventSub **webhooks**: redemption add/update, our rewards' update/remove, `user.authorization.revoke` | EventSub WebSocket (not used server-side, ADR-0007) |
| Reward set ("prefix + cost", colour per reward), create/update/delete on Twitch, sync with Twitch-side edits, bind to the timer | Cooldowns, per-stream limits, emotes |
| Inbox: idempotent by redemption id, survives restarts and two instances; delivery into the live auction's queue | Leased socket listeners (ADR-0007 §2: only for socket providers) |
| Auto-add (Always / When matches / Never), name from message or username | AI enrichment (M6) |
| Removing paid bids (one bid, a lot, clear, load/import replace): the streamer chooses "Refund points" or "Remove without refund" each time; accept/refund at auction end (4 modes, cap 9,999); redemptions page | Plan gate (M9-04; Free includes channel points); money donations (only "remove" will apply) |
| Redemptions that arrive with no live auction, or beyond the 10,000-bid cap, are refunded at once | Holding payments for a later auction (dropped by the product owner) |
| Integration status in the UI (active / paused / reconnecting / error / needs_reauth) | Moderator access to refunds (M4 grants `Refunds`) |

**ROADMAP M3-06 is replaced by:** "M3-06 Refund redemptions that arrive with no live auction (no
holding)". The timer binding already pauses our rewards whenever no auction is live with a running
timer, so this covers races and rewards that are not bound to the timer.

Rules carried over: R1–R5 (M1), W1–W3 (M2). New rules:

- **I1** A payment is never lost and never counted twice. The inbox row (unique per streamer, source,
  external id) is the only record of arrival; it is consumed by exactly one committed event batch.
- **I2** Every 2xx to Twitch follows a committed transaction. Nothing is acknowledged from memory.
- **I3** Redemption status (accepted / refunded at Twitch) lives in the inbox row, never in the
  auction log: ended auctions are immutable, and refused rows never reach an auction.
- **I4** Provider text is sanitised, never rejected (a bad character must not lose a payment).
- **I5** The auction domain stays pure: it receives a fully resolved `IncomingBid` and never knows
  about Twitch.
- **I6** A paid bid leaves the auction only through `PaidBidsRemoved`: refunded or removed without
  refund (accepted), as the streamer chooses each time, or canceled on Twitch. It is immediate and
  not undoable, and a command that emits it cannot be undone as a whole. Every paid record a
  `LotDeleted`/`LotsReplaced` holds is taken out by the `PaidBidsRemoved` of the same command
  (§2.2 rule 4). Split, merge and moves keep paid bids in the auction, and no inverse command ever
  removes one.

---

## 2. Domain (`internal/auction`, engineer A)

### 2.1 Types (new file `incoming.go`)

```go
type IncomingBid struct {
    InboxID        string    // inbox row id (UUIDv7); becomes the bid id and the bid_texts key
    ParticipantID  string
    Source         Source    // ≠ manual
    ExternalID     string    // Twitch redemption id
    Amount         int64     // 1..MaxBidAmount (reward cost at redemption time)
    OriginalAmount *int64    // tip services (later)
    Currency       string
    ReceivedAt     time.Time // redeemed_at; the bid's CreatedAt
    Nickname       string    // display name, for NameFrom=username; never stored in events
    Message        string    // sanitised message, for matching/naming; never stored in events
}

type AutoAdd  string // "always" | "whenMatches" | "never"
type NameFrom string // "message" | "username"
type IntakeRules struct { AutoAdd AutoAdd; NameFrom NameFrom } // zero value = never/message

type RedemptionStatus string // "fulfilled" | "canceled"
type RedemptionRequest struct { InboxID string; Status RedemptionStatus }

// DecideContext gains:  Intake IntakeRules
// Decision gains:       Redemptions []RedemptionRequest   // written to inbox in the commit tx (§4.3)

func ReceiveBidCommand(in IncomingBid) Command          // internal receiveBid, permission 0
func RefundCommand(inboxIDs []string) Command           // internal refundBids, Delete+Refunds, 1..100 distinct ids
func CanceledOnTwitchCommand(inboxID string) Command    // internal twitchCanceled, permission 0
func LotNameKey(name string) string                     // trim (unicode.IsSpace + U+FEFF), per-rune unicode.ToLower — defines the key
func CleanIncomingMessage(raw string) string            // I4, see below
func CleanIncomingNickname(display, login string) string
type SettleFlags struct { Winner, First bool }
func SettleGroups(s Auction) map[string]SettleFlags     // inbox id → flags over all its parts, §2.4
// + PaidChoice, Refundable (§2.2); CodePaidChoiceRequired Code = "paid_choice_required"
```

- `LotNameKey` defines the key; the frontend's `nameKey` (`derive.ts`) implements the same Go
  semantics (trim Go's `unicode.IsSpace` set plus U+FEFF, per-rune `unicode.ToLower`), so the
  "To {lot}" button and auto-add agree. JavaScript's `trim`/`toLowerCase` differ (U+0085,
  'İ', word-final 'Σ'), and are locale-dependent, so the frontend does not use them. A writes
  `backend/internal/auction/testdata/namekey.json` (`[{input, key}]`, keys from `LotNameKey`,
  regenerated with `go test ./internal/auction -run TestLotNameKeyVectors -update-namekey`), incl.
  Cyrillic, Greek, mixed Cyrillic/Latin, mixed case, space/tab/newline padding and exactly those
  differing cases; C's test reads the same file.
- `CleanIncomingMessage`: invalid UTF-8 → U+FFFD; CRLF/CR → LF, tab → space; every other control
  character and bidi override/isolate removed; trimmed; cut to `MaxMessageLength` runes. Never errors.
- `CleanIncomingNickname`: `NormalizeNickname(display)` if it succeeds, else of `login`, else
  `"Anonymous"`; cut to `MaxNicknameLength`.
- `Check` additions: `InboxID != ""` ⇒ `Source != manual`; a bid with `InboxID` has `ID == InboxID`
  or `SplitGroupID == InboxID` (split parts copy `InboxID`, `ExternalID`, `Source` — already true).
- "Paid" below means `Source != manual`. A **redemption** is all bid records with the same
  `InboxID` (one record, or the parts of a split bid).

### 2.2 Commands

**Removing paid bids: the streamer chooses each time (decisions 3 and 11).** Every wire command that
removes bids from the auction gains an optional field:

```go
type PaidChoice string // wire.go
const (
    PaidRefund PaidChoice = "refund" // points returned: redemptions CANCELED at Twitch
    PaidAccept PaidChoice = "accept" // "remove without refund": points stay spent, redemptions FULFILLED
)
// added as `PaidBids PaidChoice json:"paidBids,omitempty"` to DeletePendingBid, RemoveBid,
// DeleteLot, ClearLots, ReplaceLots
func Refundable(src Source) bool // twitch → true; manual → false; future money donations → false
```

The **affected paid set** of a command is every paid record it would take out of the auction, each
widened to its whole redemption (all parts of a split bid, in any lot):

| Wire `type` | Affected paid set | Without paid bids |
| --- | --- | --- |
| `queue.delete{bidId, paidBids?}` | the bid, if paid | unchanged (`BidRemoved{lotId:""}`, undoable) |
| `bid.remove{lotId, bidId, paidBids?}` | the bid's redemption, if paid | unchanged (`BidRemoved`, undoable) |
| `lot.delete{lotId, paidBids?}` | redemptions with a part in the lot | unchanged (`LotDeleted`, undoable) |
| `lots.clear{paidBids?}` | redemptions with a part in any lot (the queue is not touched) | unchanged (`LotsReplaced{clear}`, undoable) |
| `lots.replace{…, paidBids?}` | mode `replace`: redemptions with a part in any lot; mode `append`: none | unchanged |

Rules, in order:

1. Affected set non-empty and `paidBids` missing → **`paid_choice_required`** (HTTP 409, `count` =
   affected redemptions). A stale client can never drop paid bids silently. `paidBids` given with
   an empty affected set is ignored.
2. Permission: the command's own permission as today, **plus Refunds when `paidBids = refund`**
   (`forbidden`). "Remove without refund" needs nothing extra. **Amended by M4 (PD-5,
   [`m4-design.md`](m4-design.md) §4.6): both choices need Refunds.**
3. Lot totals must stay ≥ 0 after removing parts that sit in surviving lots (`conflict`, "lower
   the lot's manual correction first"); parts in lots the command deletes do not count.
4. Events (revised during implementation, agreed by the lead): `lot.delete`, `lots.clear` and
   `lots.replace` first emit their usual event (`LotDeleted`, `LotsReplaced`) with
   **`paidRemoved: true`**, holding the full lots as before: manual queue entries return to the
   queue, other manual bids are discarded, as in M1, and the paid records of the deleted lots are
   listed in `returnedBidIds`, so they pass through the queue. Then one **`PaidBidsRemoved`**
   (§2.3) with `outcome = paidBids` takes every affected record out: those from the queue
   (`lotId:""`) and the parts in surviving lots. In this order every state between the two
   events is valid: a deleted lot `[paid 100, manual −50]` is never left at −50, which `Apply`
   and `Check` refuse. `paidRemoved` makes the first event **not invertible**: the whole command
   can't be undone, manual bids included. `Decision.Redemptions` = every affected redemption with
   `canceled` (refund) or `fulfilled` (accept). `queue.delete`/`bid.remove` of a paid bid emit only
   `PaidBidsRemoved`. A command may pass through a state above the bid cap between its events
   (paid records in the queue while a load adds its lots); caps hold per command, as for undo.
5. A paid record whose source is not `Refundable` is always settled as `accept` even under
   `refund` (none exist in M3; it keeps the design open for money donations, where the UI offers
   only "Remove").

**Unchanged:** `queue.split` (parts keep the `InboxID`, Σ unchanged), `lot.merge`, `queue.place`,
`queue.createLot` move records and drop none, so they never settle anything and stay undoable.
`lots.clear`, `lots.replace` and `lot.delete` without paid bids stay undoable exactly as in M1
(incl. the clear-all undo toast). Internal inverses (`restoreLot`, `replaceLots`) keep the M1
"paid bids return to the queue" rule as a defensive fallback; it is unreachable because every paid
bid that entered a lot after the event did so by a later move, which is a dependent undone first.

**Internal commands (not decodable):**

| Command | Actor | Validation (code) | Events |
| --- | --- | --- | --- |
| `receiveBid{in}` | integration | live (`ended`); fields as §2.1 (`invalid`); no bid with id `InboxID` exists (`conflict`, defensive); bid cap (`limit`) | `BidQueued` [+ `LotAdded`] [+ `BidMoved`] +ext(bid, newLot, leader) · Texts |
| `refundBids{inboxIds}` | streamer (later: moderator with Delete+Refunds) | 1..100 distinct ids (`invalid`); lot totals ≥ 0 (`conflict`) | one `PaidBidsRemoved{outcome:"refund"}` covering the ids that still have bids; `Decision.Redemptions` = every id, `canceled` (also ids without bids) |
| `twitchCanceled{inboxId}` | integration | — | `PaidBidsRemoved{outcome:"twitch"}` for the parts that can be removed without a negative lot total (others stay, §6.5); none if no bid exists; no `Redemptions` (already canceled) |

`receiveBid` decide, in order:

1. `bid = Bid{ID: InboxID, InboxID, ParticipantID, Amount, OriginalAmount, Currency, Source,
   ExternalID, CreatedAt: ReceivedAt, FromQueue: true, PlacedBy: ""}` →
   `BidQueued{bid, index: len(Pending)}`. The arrival is **not invertible** (existing `Invert` rule
   for `Source ≠ manual`, `undo.go`), and the actor kind is `integration`.
2. `name` = `Message` (newlines → spaces) or `Nickname` per `Intake.NameFrom`; if
   `CleanText("name", name, MaxLotNameLength)` fails or is empty → stop (bid stays queued).
3. `Intake.AutoAdd`: `never` → stop. Otherwise the **first lot in table order** with
   `LotNameKey(lot.Name) == LotNameKey(name)` → `BidMoved{from pending, to end of that lot,
   placedByTo:"auto"}` (overflow → stays queued). No match and `always` and lot cap not reached →
   `LotAdded{Lot{NewID, NextLotNumber, name, s.Type}}` + `BidMoved` into it. Otherwise stop.
4. `Texts = [{BidID: InboxID, ParticipantID, Message, ReceivedAt}]` when `Message != ""` (the row
   already exists from ingest; the commit links it to the auction, §4.3).
5. Auto-extend (m1 §2.7): trigger `bid` fires for every `receiveBid`; `newLot` and `leaderChange` as
   usual. Commands that emit `PaidBidsRemoved` never extend.

Undo stays as in ADR-0004/m1 §2.6: the auto `BidMoved` is invertible (back to the queue,
PlaceBids); an auto `LotAdded` is recognised as `queue.createLot` by `createdFromBid` (PlaceBids)
and its undo returns the paid bid to the queue. Undoing the integration's events is "someone
else's" and needs Undo others (the streamer has it).

### 2.3 Events

| Event | Status | Payload | Touches | Apply | Invert |
| --- | --- | --- | --- | --- | --- |
| `PaidBidsRemoved` | NEW, **not undoable, not final** | `{outcome:"refund"\|"accept"\|"twitch", redemptions:[{inboxId, removed:[{lotId, bid, index}]}]}` (`lotId:""` = pending; `index` = position at removal, in removal order) | every removed bid + its lot | remove each in order (verify id at index), `BidCount -= Σ len(removed)` | — (`CodeNotInvertible`; no `eventPermission` entry) |
| `LotDeleted`, `LotsReplaced` | **extended** | + `paidRemoved: true` (omitempty) when the same command emits `PaidBidsRemoved` next; the paid records of their removed lots are in `returnedBidIds` | unchanged | unchanged (returned paid records go to the end of the queue, where `PaidBidsRemoved` takes them) | `CodeNotInvertible` when `paidRemoved`; else unchanged |

`PaidBidsRemoved` touches its bids and lots, so undoing an earlier event of those bids (e.g. the
auto `BidMoved`) finds it as a dependent and is refused with `not_invertible` — a removed paid bid
never comes back. It is not final and blocks nothing else. M4 rollback must keep it applied.
`BidRemoved` is produced for manual bids only. `Check`/property test (I6): no `BidRemoved` of a
paid bid is ever decided; a `LotDeleted`/`LotsReplaced` that holds a paid record has `paidRemoved`
and the `PaidBidsRemoved` of the same command takes that record out (none ever discards one); no
`Invert` result removes a paid bid (an inverse never carries `paidBids`, so it is refused, and
`DecideUndo` reports that as `conflict`); and per redemption, Σ of its records in the auction +
Σ of its records in `PaidBidsRemoved` events = what was paid, after every step.

### 2.4 Settle groups (pure, for the end dialog)

`SettleGroups(s)`: for every bid record with `InboxID != ""` in a lot (the queue is empty at end),
`Winner` if it is in `s.Winner.LotID`, `First` if its lot has the maximum `Effective` > 0 (all tied
lots are first; the winner lot may be first too). Flags of a redemption are OR-ed over its parts (a
split bid with one part in the winner lot counts as the winner's). Preview groups: `winner`
(Winner), `first` (First, not Winner), `other` (neither; also any delivered row not in the map).

---

## 3. Migration `backend/internal/migrations/sql/00009_twitch_inbox.sql` (engineer B)

All constraints are on new tables, so they are created valid; no existing table changes (the M1
`NOT VALID` → `VALIDATE` practice applies to constraints on tables with data). Needs PostgreSQL ≥ 15
for `ON DELETE SET NULL (column)` (compose runs 17).

```sql
-- M3 Twitch channel points (ADR-0007, m3-design). Tokens are sealed by the application
-- (platform/crypto, AES-256-GCM, AAD = connection id + kind); the database never sees plaintext.

-- +goose Up
CREATE TABLE integration_connections (
    id                uuid PRIMARY KEY,                 -- UUIDv7; the integration actor id on events
    streamer_id       uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    provider          text NOT NULL CONSTRAINT integration_connections_provider_check CHECK (provider IN ('twitch')),
    provider_user_id  text NOT NULL,                    -- Twitch broadcaster id
    provider_login    text NOT NULL,                    -- channel login (streamer account data)
    scopes            text[] NOT NULL DEFAULT '{}',
    access_token      bytea,                            -- sealed; NULL after revoke / needs_reauth
    refresh_token     bytea,
    access_expires_at timestamptz,
    validated_at      timestamptz,
    status            text NOT NULL CONSTRAINT integration_connections_status_check
                      CHECK (status IN ('active','paused','reconnecting','error','needs_reauth')),
    error_code        text,
    listening         boolean NOT NULL DEFAULT true,
    open              boolean NOT NULL DEFAULT false,   -- live auction with a running timer (reward binding)
    config            jsonb NOT NULL,                   -- reward set config (§5.4) without the rewards
    config_version    integer NOT NULL DEFAULT 1 CONSTRAINT integration_connections_config_version_positive CHECK (config_version > 0),
    version           integer NOT NULL DEFAULT 1 CONSTRAINT integration_connections_version_positive CHECK (version > 0),
    status_since      timestamptz NOT NULL DEFAULT now(),
    created_at        timestamptz NOT NULL DEFAULT now(),
    updated_at        timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT integration_connections_streamer_provider_key UNIQUE (streamer_id, provider),
    CONSTRAINT integration_connections_provider_user_key UNIQUE (provider, provider_user_id),
    CONSTRAINT integration_connections_streamer_id_id_key UNIQUE (streamer_id, id),
    CONSTRAINT integration_connections_tokens_together CHECK ((access_token IS NULL) = (refresh_token IS NULL))
);

CREATE TABLE twitch_subscriptions (
    id            text PRIMARY KEY,                     -- Twitch subscription id
    connection_id uuid NOT NULL REFERENCES integration_connections (id) ON DELETE CASCADE,
    type          text NOT NULL,
    status        text NOT NULL,                        -- Twitch's status string
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX twitch_subscriptions_connection_idx ON twitch_subscriptions (connection_id);

CREATE TABLE twitch_rewards (
    id               uuid PRIMARY KEY,
    connection_id    uuid NOT NULL REFERENCES integration_connections (id) ON DELETE CASCADE,
    cost             bigint NOT NULL CONSTRAINT twitch_rewards_cost_check CHECK (cost BETWEEN 1 AND 1000000000),
    color            text NOT NULL CONSTRAINT twitch_rewards_color_check CHECK (color ~ '^#[0-9A-F]{6}$'),
    title            text NOT NULL CONSTRAINT twitch_rewards_title_len CHECK (char_length(title) BETWEEN 1 AND 45),
    position         integer NOT NULL,
    twitch_reward_id text,                              -- NULL until created, and after a delete on Twitch
    state            text NOT NULL CONSTRAINT twitch_rewards_state_check
                     CHECK (state IN ('pending','ok','error','missing','retiring')),
    error_code       text,
    is_enabled       boolean,                           -- as last seen on Twitch
    is_paused        boolean,
    synced_at        timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT twitch_rewards_connection_cost_key UNIQUE (connection_id, cost)
);
CREATE UNIQUE INDEX twitch_rewards_twitch_id_key ON twitch_rewards (twitch_reward_id) WHERE twitch_reward_id IS NOT NULL;

-- Every incoming payment (ADR-0007). The message is in bid_texts (bid_id = inbox.id); raw is the
-- provider event for debugging, nulled after 14 days. 'dropped' rows never reached an auction and
-- were refunded (no live auction, over the bid cap, canceled on Twitch before delivery, or
-- rejected by the auction for good).
CREATE TABLE inbox (
    id                  uuid PRIMARY KEY,               -- UUIDv7; the delivered bid's id
    streamer_id         uuid NOT NULL REFERENCES streamers (user_id) ON DELETE CASCADE,
    connection_id       uuid REFERENCES integration_connections (id) ON DELETE SET NULL,
    source              text NOT NULL,                  -- auction.Source
    external_id         text NOT NULL CONSTRAINT inbox_external_id_len CHECK (char_length(external_id) BETWEEN 1 AND 128),
    participant_id      uuid NOT NULL,
    amount              bigint NOT NULL CONSTRAINT inbox_amount_check CHECK (amount BETWEEN 1 AND 1000000000),
    original_amount     bigint,
    currency            text,
    reward_id           text,                           -- Twitch reward id (refunds are per reward)
    received_at         timestamptz NOT NULL,
    created_at          timestamptz NOT NULL DEFAULT now(),
    raw                 jsonb,
    state               text NOT NULL DEFAULT 'pending' CONSTRAINT inbox_state_check
                        CHECK (state IN ('pending','delivered','dropped')),
    reason              text CONSTRAINT inbox_reason_check CHECK (reason IN ('no_auction','cap','canceled','rejected')),
    auction_id          uuid,
    consumed_seq        bigint,
    delivered_at        timestamptz,
    redemption_status   text NOT NULL DEFAULT 'unfulfilled' CONSTRAINT inbox_redemption_status_check
                        CHECK (redemption_status IN ('unfulfilled','fulfilled','canceled','unknown')),
    status_wanted       text CONSTRAINT inbox_status_wanted_check CHECK (status_wanted IN ('fulfilled','canceled')),
    status_requested_by uuid,                           -- user id; NULL = automatic
    status_requested_at timestamptz,
    status_error        text,
    status_updated_at   timestamptz,
    CONSTRAINT inbox_external_key UNIQUE (streamer_id, source, external_id),
    CONSTRAINT inbox_participant_fkey FOREIGN KEY (streamer_id, participant_id)
        REFERENCES participants (streamer_id, id) ON DELETE CASCADE,
    CONSTRAINT inbox_auction_fkey FOREIGN KEY (streamer_id, auction_id)
        REFERENCES auctions (streamer_id, id) ON DELETE SET NULL (auction_id),
    CONSTRAINT inbox_connection_same_streamer_fkey FOREIGN KEY (streamer_id, connection_id)
        REFERENCES integration_connections (streamer_id, id) ON DELETE SET NULL (connection_id),
    CONSTRAINT inbox_delivered_has_seq CHECK (state <> 'delivered' OR consumed_seq IS NOT NULL),
    CONSTRAINT inbox_reason_when_dropped CHECK ((state = 'dropped') = (reason IS NOT NULL))
);
CREATE INDEX inbox_pending_idx ON inbox (created_at) WHERE state = 'pending';
CREATE INDEX inbox_auction_idx ON inbox (auction_id) WHERE auction_id IS NOT NULL;
CREATE INDEX inbox_wanted_idx ON inbox (connection_id) WHERE status_wanted IS NOT NULL;
CREATE INDEX inbox_reward_open_idx ON inbox (connection_id, reward_id) WHERE redemption_status = 'unfulfilled';
CREATE INDEX inbox_recent_idx ON inbox (streamer_id, received_at DESC, id DESC);
CREATE INDEX inbox_raw_idx ON inbox (created_at) WHERE raw IS NOT NULL;
-- connection_id ON DELETE SET NULL: a disconnect must not scan the whole table.
CREATE INDEX inbox_connection_idx ON inbox (connection_id) WHERE connection_id IS NOT NULL;
-- The unsettled count of the redemptions page and the top bar (m3-design §6.6).
CREATE INDEX inbox_unsettled_idx ON inbox (streamer_id, auction_id)
    WHERE state = 'delivered' AND redemption_status = 'unfulfilled' AND status_wanted IS NULL;

-- +goose Down
DROP TABLE inbox;
DROP TABLE twitch_rewards;
DROP TABLE twitch_subscriptions;
DROP TABLE integration_connections;
```

`bid_texts` needs no schema change: a message stored at ingest has `auction_id NULL` until delivery
(00006 allows it); a dropped row's message keeps NULL and expires with the 12-month retention.

---

## 4. Engine (`internal/engine`, engineer A)

### 4.1 API additions

```go
type DeliverOutcome string // "delivered" | "duplicate" | "limit" | "noAuction"
type DeliverResult struct { Outcome DeliverOutcome; AuctionID string; Seq int64 }

// Deliver hands one inbox row to the streamer's live auction (I1). noAuction only when the
// streamer has no live auction. Every transient or internal failure (incl. attempts running out
// while an auction is live) returns ErrUnavailable / ErrBusy, never noAuction; the caller retries.
func (e *Engine) Deliver(ctx context.Context, streamerID, connectionID string, in auction.IncomingBid) (DeliverResult, error)
// SubmitCommand runs an internal command as the user (permissions as Submit), idempotent by clientCmdID.
// Ids of a RefundCommand the commit did not refund come back as *RedemptionsSkippedError{Skipped
// []dto.RedemptionSkip} with the committed result (success with a warning, never retried):
// not_found (not delivered to this auction), in_progress (another status already wanted, e.g. a
// pending "remove without refund"), settled (already settled at Twitch).
func (e *Engine) SubmitCommand(ctx context.Context, userID, auctionID, clientCmdID string, cmd auction.Command) (dto.CommandResult, error)
// SubmitIntegration runs an internal command (twitchCanceled) as the integration actor of
// connectionID in the streamer's live auction; no live auction → domain error ended. When records
// of the redemption stay (a lot would go negative), it returns the committed result together
// with ErrStillCounted: success with a warning, the result is valid, the caller must not retry.
// No records of the id at all → success with no events.
func (e *Engine) SubmitIntegration(ctx context.Context, streamerID, connectionID string, cmd auction.Command) (dto.CommandResult, error)
var ErrStillCounted error // "engine: some bids of the redemption stay in the auction"
// RedemptionGroups returns SettleGroups of the auction's state (live or final) and its winner.
func (e *Engine) RedemptionGroups(ctx context.Context, userID, auctionID string) (map[string]auction.SettleFlags, *auction.Winner, error)
func (e *Engine) SettingsChanged(streamerID string, version int, timer auction.TimerRules, wheel auction.WheelRules, intake auction.IntakeRules) // CHANGED

// Options gains (called outside the actor goroutine's critical path; must not block):
OnAuctionOpen  func(streamerID, auctionID string, open bool) // open = live && timer running; after a commit that changed it and after activation
OnRedemptions  func(streamerID string)                      // a commit wrote Decision.Redemptions
```

### 4.2 Deliver

1. `liveSummary(streamerID)`; none → `noAuction`. `getRetry(ctx, id, "")` (internal, no access
   check); `errEnded` → look up again (≤ 3 times) → `noAuction`.
2. Envelope: `actor = {Kind: integration, ID: connectionID, Permissions: 0}` (`ID ""` when the
   connection is gone → `actor_id NULL`), `cmd = ReceiveBidCommand(in)`, `inboxID = in.InboxID`,
   `names = {in.ParticipantID: in.Nickname}`, reply channel, no `clientCmdId`, not `system` (it
   keeps the actor from idling). Mailbox full → `ErrBusy`.
3. In the batch, before deciding: `a.inbox[inboxID]` known → reply `duplicate{seq}`, no events.
   `CodeLimit` → reply `limit`; `CodeEnded` → `Deliver` looks up again.
4. `a.inbox map[string]int64` (inbox id → first seq) is seeded on activation:
   `SELECT id, consumed_seq FROM inbox WHERE auction_id = $1` (≤ ~10,000 rows) and updated after
   each commit.
5. Rate limits (heavy/undo/spin) do not apply to deliveries.

### 4.3 Commit transaction additions (one transaction, after the fencing check)

```sql
-- inbox rows consumed by this batch (I1); a short count rolls the batch back
UPDATE inbox SET state = 'delivered', auction_id = $1, consumed_seq = c.seq, delivered_at = now()
  FROM unnest($2::uuid[], $3::bigint[]) AS c(id, seq)
 WHERE inbox.id = c.id AND inbox.streamer_id = $4 AND inbox.state = 'pending'
RETURNING inbox.id;
-- bid_texts: the existing INSERT becomes
--   ON CONFLICT (bid_id) DO UPDATE SET auction_id = EXCLUDED.auction_id WHERE bid_texts.auction_id IS NULL
-- Decision.Redemptions (refund → canceled, remove without refund → fulfilled): never rolls back
UPDATE inbox SET
       status_wanted       = CASE WHEN redemption_status IN ('unfulfilled','unknown') THEN r.status ELSE status_wanted END,
       status_error        = CASE WHEN redemption_status IN ('unfulfilled','unknown') OR redemption_status = r.status
                                  THEN status_error ELSE 'settled_on_twitch' END,
       status_requested_by = r.requested_by, status_requested_at = now()
  FROM unnest($5::uuid[], $6::text[], $7::uuid[]) AS r(id, status, requested_by)
 WHERE inbox.id = r.id AND inbox.streamer_id = $4 AND inbox.auction_id = $1 AND inbox.state = 'delivered'
   AND (inbox.status_wanted IS NULL OR inbox.status_wanted = r.status)
RETURNING inbox.id, inbox.redemption_status;
```

- A short count on the **consume** update → `errInboxConflict`: the batch is rolled back and handled
  exactly like a failed commit (reply `unavailable` to all, reload). It happens only when a stale or
  repeated job races a consumed row; the retry finds the new state.
- The **settle** update is not count-guarded: the bid leaves the auction even if the redemption was
  already settled on Twitch out of band (a different status → `status_error settled_on_twitch`,
  shown on the redemptions page). A removal never gets stuck, so it can never block ending. It
  writes only rows delivered to this auction whose wanted status is unset or the same (engine
  review M1): a refund never overrides a pending "remove without refund" (two tabs) and never
  touches another auction's rows. `unknown` is settled like `unfulfilled` (L2). Requests not
  applied as asked are reported to `SubmitCommand` callers (`RedemptionsSkippedError`) and
  logged for board commands.
- A batch with no events but `Decision.Redemptions` (`refundBids` of bids already gone) still
  commits (fencing check + the inbox update).
- After commit: `a.inbox` updated; `OnRedemptions` if any; `OnAuctionOpen` if `open` changed.
  Also after every reload (a commit reported as failed may have landed, incl. an end), and
  `open=false` when an actor that was open stops ended or broken (a drained or fenced one leaves
  it to the next owner, which tells it on activation).

### 4.4 Rules and metrics

The actor holds `IntakeRules` next to timer/wheel rules with the same version guard
(`settings.IntakeRules(s)` from B). A `PaidBidsRemoved` over 64 KiB (clear with many paid bids)
takes a heavy token like any large event (m1 §12.1). Metrics:
`auc_deliveries_total{outcome}`, `auc_inbox_conflicts_total`. The integration actor is not metered
as a client command.

---

## 5. Twitch (`internal/twitch`, `internal/integrations`, engineer D)

Facts used here (checked 2026-11-22): webhook signature = HMAC-SHA256 over message id + timestamp +
raw body, `sha256=` hex, compare in constant time, 4xx on mismatch; challenge answered `200` with
the raw challenge as `text/plain`; notifications/revocations want any 2xx "within a few seconds";
delivery is at least once and a resend keeps the message id; reject timestamps older than 10 minutes;
callback must be HTTPS on port 443; secret 10–100 ASCII; revocation reasons `user_removed`,
`authorization_revoked`, `notification_failures_exceeded`, `version_removed`
([webhooks](https://dev.twitch.tv/docs/eventsub/handling-webhook-events/),
[EventSub](https://dev.twitch.tv/docs/eventsub/)). Webhook subscriptions need an **app access
token** after the user granted the scopes; "no cost for subscriptions that require a user to
authorize"; at most 3 with the same type and condition
([manage](https://dev.twitch.tv/docs/eventsub/manage-subscriptions/)); create returns `409` with the
existing id in `message`, `GET` filters by one of `type`/`status`/`user_id`
([EventSub API](https://dev.twitch.tv/docs/api/reference/eventsub/)). Channel-points types are v1,
condition `broadcaster_user_id` (+ optional `reward_id`), scope `channel:read:redemptions` or
`channel:manage:redemptions`; `user.authorization.revoke` is v1, app token, condition `client_id`,
webhooks only ([channel points](https://dev.twitch.tv/docs/eventsub/reference/channel-points/),
[user](https://dev.twitch.tv/docs/eventsub/reference/user/)). Helix: ≤ 50 custom rewards per channel,
title ≤ 45 chars and unique (case-insensitive), cost 1..10⁹, `403` when not Affiliate/Partner or when
another client created the reward (only the creating client may update/delete it or its redemptions),
`is_paused` = "can't redeem", `is_enabled=false` = hidden, `should_redemptions_skip_request_queue`
true makes redemptions FULFILLED at once, **deleting a reward marks its UNFULFILLED redemptions
FULFILLED**, Update Redemption Status takes `broadcaster_id`, `reward_id` (required) and ≤ 50 `id`s,
only UNFULFILLED can change, unchanged ids are omitted from the response
([channel points API](https://dev.twitch.tv/docs/api/reference/channel-points/)). Tokens: auth-code
grant returns access + refresh token, client-credentials returns an app token without refresh
([OAuth](https://dev.twitch.tv/docs/authentication/getting-tokens-oauth/)); refresh tokens of
confidential clients do not expire but may rotate and die on password change/disconnect
([refresh](https://dev.twitch.tv/docs/authentication/refresh-tokens/)); tokens **must be validated at
start and hourly** ([validate](https://dev.twitch.tv/docs/authentication/validate-tokens/)); revoke =
`POST /oauth2/revoke` ([revoke](https://dev.twitch.tv/docs/authentication/revoke-tokens/)). Rate
limits: separate app and per-user buckets, `Ratelimit-Remaining/Reset`, `429` when empty
([guide](https://dev.twitch.tv/docs/api/guide/)).
**Not documented (do not rely on):** Twitch's webhook retry schedule; the exact 400 message strings;
whether revoking an access token kills the refresh token; prompt max length; whether paused rewards
stay visible.

### 5.1 Packages

```
internal/twitch/            Helix + OAuth client (rate-limit aware), app token, error mapping
internal/twitch/eventsub/   Verify, message and event types (pure)
internal/twitch/twitchtest/ fake Twitch (OIDC, OAuth, Helix, EventSub sender, control page)
internal/integrations/      connections store, connect/disconnect, status, reward sync, binding, River workers, HTTP handlers
cmd/devtwitch/              runs twitchtest on :5556 (replaces cmd/devoidc; `make dev-login` keeps working)
```

### 5.2 Connect flow (M3-01; separate consent, ADR-0011 "incremental consent")

Login scopes stay `openid` only. Connect asks for `channel:read:redemptions channel:manage:redemptions`.

1. `GET /api/v1/integrations/twitch/connect?returnTo=` (session required; none → 302 `/login`).
   Sets `__Host-auc_connect` (dev: `auc_connect`), sealed with AAD
   `"auc/connect-state/v1:twitch:" + userID`, 10 min, `{state, verifier, returnTo, exp}`; 302 to
   `{TWITCH_ISSUER}/authorize?response_type=code&client_id&redirect_uri={PUBLIC_BASE_URL}/api/v1/integrations/twitch/callback&scope=…&state&force_verify=true`
   (+ PKCE when `TWITCH_PKCE`).
2. `GET /api/v1/integrations/twitch/callback`: the cookie must open with **this session's** user
   id and `state` must match — checked first, also for `?error=` (a forged link neither shows
   "cancelled" nor clears the cookie); then clear the cookie; `error=access_denied` →
   `twitch_error=cancelled`; exchange the code
   (`{issuer}/token`, `client_secret_post`); `GET {issuer}/validate`.
3. Checks (decided, §11): `validate.user_id` is one of the user's Twitch logins (`user_logins`), else
   `wrong_account`; both scopes granted, else `missing_scopes`; Affiliate/Partner:
   `GET /helix/channel_points/custom_rewards?broadcaster_id=…` → 403 means not Affiliate →
   `not_affiliate`. On any failed check **nothing is stored** and the new grant is revoked —
   except while the streamer already has a connection to that channel: whether revoking one
   grant can reach the user's other grant of our client is undocumented, so a working
   connection is never risked (the refused grant expires unused). For the same reason a
   reconnect does not revoke the grant it replaces. Connecting a different channel (a user
   with several Twitch logins) first cleans the old channel up on Twitch as §5.7 does.
4. One transaction: upsert `integration_connections` (status `reconnecting`, tokens sealed with AAD
   `"auc/integration-token/v1:" + id + ":access"|":refresh"`, default `config` §5.4 on first
   connect; `INSERT … ON CONFLICT DO NOTHING`, then update, so two tabs end with one row) + River
   `twitch.setup{connectionId, backfill}` (always with backfill: rewards left on Twitch by an
   earlier connection are adopted by title, and their open redemptions must come in). Plan gate: none in M3 (Free includes channel
   points); M9-04 adds the check inside this transaction.
5. 303 to `returnTo` with `?twitch=connected` or `?twitch_error=<code>`. Codes are never Twitch's
   raw text. Never log codes, tokens or the query string.

`twitch.setup`: ensure the four subscriptions (§5.3), sync rewards (§5.4), apply binding (§5.5),
then status `active` (or `paused` if `listening=false`). Idempotent; rerun by "Check again".
Failed subscriptions created before the job are recreated; one that fails during the job, or
verification still pending 2 min after the job was created, ends it with `error`
`callback_unreachable` (River snoozes do not count attempts, so a snooze loop must end by
itself). Reconcile retries `callback_unreachable` hourly, other errors every pass, and never
moves `error` back to `reconnecting` by itself; "Check again" does, and retries at once.
Twitch unreachable (network, 5xx) in a setup or a reward sync → an `active`/`paused` connection
becomes `reconnecting` (and a setup is queued); 10 min later `error/twitch_unavailable`.
Reconcile's per-connection pass runs before its Twitch calls, so this happens during an outage
too. "Check again", a (re)connect and reconcile make a setup job waiting in retry backoff run
now (`JobRetry`) instead of being dropped as a duplicate, so a retry is never more than one
reconcile pass away.

### 5.3 Tokens, subscriptions, status

- **User token:** `tokens.Get(ctx, connID)`: valid for > 5 min → use; else take the session
  advisory lock `auc/twitch-token:<id>` (no transaction or row lock across the Twitch call),
  re-read, refresh at `{issuer}/token`, store the new pair with `WHERE refresh_token = <the one
  refreshed>` (a reconnect's newer grant is never overwritten). The call and the write run on a
  context detached from the caller's: a rotated pair is stored even if the caller gives up. One
  refresh per connection at a time across instances; a waiter holds a pooled connection idle
  (≤ 15 s).
  Proactive refresh: the hourly `twitch.validate` refreshes a token with < 75 min left (the issue
  time is not stored, so not "80 % of `expires_in`"); together with the 5-min rule on use a
  token never runs out. On Helix 401 refresh once and retry. Only a refresh answered 400
  "Invalid refresh token" (or `invalid_grant`) → tokens NULL (guarded the same way), status
  `needs_reauth`, `error_code token_revoked`; any other 4xx is our misconfiguration and is
  retried, never a reason to drop every streamer's grant.
- **App token:** in memory per process (single-flight), refreshed before expiry or on 401.
- **Hourly validation:** periodic `twitch.validate` (1 h) validates the app token and every
  connection with tokens (≤ 100 ms apart, within the 5-min job timeout); 401 → refresh →
  `needs_reauth` on failure.
- **Subscriptions per connection** (v1, condition `{broadcaster_user_id}`, webhook transport with
  `TWITCH_EVENTSUB_CALLBACK_URL` and the first secret): `…custom_reward_redemption.add`,
  `…custom_reward_redemption.update`, `…custom_reward.update`, `…custom_reward.remove`. App-wide,
  once: `user.authorization.revoke {client_id}` (periodic `twitch.app_setup`, run on start). 202 →
  row `webhook_callback_verification_pending`; the challenge marks it `enabled`. 409 → adopt the
  existing subscription: its id from `message` if it holds one (not documented, not relied on),
  else found by listing `type` and matching condition and callback (not found → retry shortly).
  4 per connected streamer, all free (`capacity.md` updated).
- **Secret rotation** (`TWITCH_EVENTSUB_SECRET`: prepend the new secret, wait, drop the old one).
  Twitch never returns a subscription's secret, so the callback we register is
  `TWITCH_EVENTSUB_CALLBACK_URL/<key id>` (e.g. `https://host/webhooks/twitch/1a2b3c4d`), the key
  id being 8 hex digits of SHA-256("auc/eventsub-key-id/v1:" + signing secret); the router mounts
  `POST /webhooks/twitch/{key}` on the same chain as `POST /webhooks/twitch` and ignores the
  value. Ours = the bare base, `base/<one segment>`, or an earlier `base?k=…`; every one of ours
  but the current callback counts as "another key id". Setup and `twitch.app_setup` keep only
  our subscriptions on the current callback, create missing ones first, wait until they are
  **enabled** (verified), and only then delete ours on another key id (duplicate deliveries
  meanwhile dedupe in the inbox). A new subscription that does not verify in time leaves the old
  ones in place for the next reconcile (I1: never drop the only working subscription). `twitch.reconcile` lists
  our enabled subscriptions on another key id, schedules `twitch.setup` (with backfill) per
  connection and `twitch.app_setup`, and sets `auc_twitch_stale_subscriptions`. **Drop the old
  secret only when that gauge is 0** (about one reconcile period after the deploy).
  Subscriptions on another deployment's callback (same client id) are never touched: two
  deployments may share a client id, but one per client id is the supported setup.
- **Revocation** (message or reconcile): only subscriptions of ours known in
  `twitch_subscriptions` count. `authorization_revoked`/`user_removed` and
  `user.authorization.revoke` → `reconnecting` and an immediate `twitch.setup`, which validates
  the current grant first: a dead grant becomes `needs_reauth` (`token_revoked`) within seconds,
  while a stale message never wipes a grant from a newer reconnect (review M3R H2/H3); `notification_failures_exceeded`/
  `version_removed`/`webhook_callback_verification_failed` → `reconnecting`, resubscribe, then
  **backfill**: `GET …/custom_rewards/redemptions?status=UNFULFILLED&reward_id=…&first=50` (all
  pages) for each of our rewards → B's `ingest.Insert` (idempotent; a backfilled redemption is
  routed like any other, so with no live auction it is refunded).
- **Reconcile** (periodic `twitch.reconcile`, 10 min): list app subscriptions with
  `status=` each non-enabled status and act only on ours known in `twitch_subscriptions` (a
  stale entry listed after a reconnect must not touch the new grant): verification failed →
  `error/callback_unreachable`; `authorization_revoked`/`user_removed` → validate the current
  token (not Twitch's list) — a dead grant then becomes `needs_reauth`; the rest as above. Ours
  are deleted at Twitch, others' never. Reset a stale `open` (no live auction) only on rows
  unchanged since found; retry `reconnecting` connections; compare
  `GET custom_rewards?only_manageable_rewards=true` with our rows (§5.4). A connection
  `reconnecting` for more than 10 min → `error` with `twitch_unavailable` (still retried).
- **Status** (stored; `version` +1 and WS `integrations` on every change):

| Status | Meaning | UI says |
| --- | --- | --- |
| `active` | tokens valid, subscriptions enabled, listening | "Listening" |
| `paused` | listening switched off; rewards hidden | "Paused" |
| `reconnecting` | setting up, resubscribing, or Twitch failing transiently | "Reconnecting…" |
| `error` | persistent failure, `error_code` ∈ `subscription_failed`, `callback_unreachable`, `twitch_unavailable` | plain text per code + "Check again" |
| `needs_reauth` | token revoked/invalid or scopes missing (`token_revoked`, `missing_scopes`) | "Reconnect Twitch" |

### 5.4 Reward set (M3-02)

Config (`integration_connections.config`, optimistic `config_version`):
`{prefix, inputRequired, prompt, bindToTimer}`; rewards are `twitch_rewards` rows (cost, colour,
position). Defaults (decided): prefix `Auction`, rewards 100 / 500 / 1,000 / 5,000 in `#9147FF`,
`inputRequired true`, prompt "Write the lot name", `bindToTimer true`.

| Rule | Value |
| --- | --- |
| Title | `prefix + " " + cost` (plain digits), 1..45 runes; prefix 1..30 runes, `CleanText` rules. With prefix ≤ 30 and cost ≤ 10⁹ a title is ≤ 41, so a save never hits `title_too_long`; a longer prefix is 400 `invalid` |
| Rewards in our set | 1..20, distinct costs 1..10⁹; colour `#RRGGBB` (stored upper-case) |
| Prompt | ≤ 200 runes (our cap; Twitch documents none), required when `inputRequired` |
| Fixed Twitch fields | `should_redemptions_skip_request_queue=false` (refunds need UNFULFILLED), no cooldown/limits |

`PUT /rewards` is **synchronous** so errors appear next to the row: validate → store config
(version +1) → `GET custom_rewards` (all, not only ours) to pre-check the 50 limit and title
collisions with other rewards → per row create (`POST`), update (`PATCH`, both flag/value pairs) or
remove → respond with every row's state. Budget 15 s; rows not reached stay `pending` and the
`twitch.rewards.apply` job finishes them.

**Removing a reward** with open (UNFULFILLED, unsettled) redemptions would let Twitch auto-accept
them, so it is disabled (`is_enabled=false`), marked `retiring`, and deleted by a full
`twitch.rewards.apply` (a save, reconcile) only when **both** `ingest.OpenCount(conn, rewardID)
== 0` **and** Twitch lists no UNFULFILLED redemption of it (`GET …/redemptions?status=UNFULFILLED`):
our inbox alone misses redemptions whose webhook never arrived. Ones Twitch lists are ingested
(`Ingest.Insert`, then delivered or refunded like any other) and the reward stays retiring.

**Budget:** the synchronous part of `PUT /rewards` is 9 s including the lock wait (the server's
write timeout is 15 s); rows not reached are answered `pending` and a full `twitch.rewards.apply`
finishes them. **Binding first:** every reward on Twitch follows §5.5 whatever its state — a
reward whose last full update was refused (e.g. AutoMod on the prompt, a title collision) gets a
flags-only PATCH.

**Twitch-side changes:** `reward.update` adopts title/cost/colour/flags into the row (Twitch wins;
the next save re-titles it); `reward.remove` → `missing` ("deleted on Twitch — Save to recreate").
Redemptions keep the cost from their own event, so amounts are always what the viewer paid.

Error codes (`twitch_rewards.error_code`, shown in plain language): `title_too_long`,
`title_taken` (pre-check), `rewards_limit` (pre-check), `cost_invalid`, `not_manageable` (403:
created by another app), `deleted_on_twitch`, `rejected_by_twitch` (any other 400, e.g. AutoMod;
Twitch's message is logged, not shown), `twitch_unavailable` (5xx/429/network, retried).

### 5.5 Binding to the timer

Desired flags per reward: `listening=false` → `is_enabled=false` (hidden, decided); else
`is_enabled=true` and `is_paused = bindToTimer && !open`. `open` is written by `OnAuctionOpen`
(§4.1) through `integrations.SetOpen(streamerID, open)` (UPDATE + enqueue).
`twitch.rewards.apply{connectionId, seq}` PATCHes only rewards whose stored flags differ, then
re-reads `open`/`listening` and repeats until stable (≤ 5 rounds). River's unique options must
include `running`, so "unique while not yet running" is not possible: each change enqueues a job
with its own `seq` (unix ns of the change; identical args dedupe), and setup, reward sync and
disconnect of one connection are serialised across instances by a session advisory lock on the
connection id. Expected lag from timer start to
redeemable: ≈ 1 s. With binding on, a redemption with no live auction can only come from this lag
or a pause racing a viewer; with binding off it is any redemption between auctions — both are
refunded (§6.3).

### 5.6 Helix client and rate limits

One `twitch.Client` with app and per-user token sources. Reads `Ratelimit-Remaining`/`Reset`; on
429 waits until reset when ≤ 10 s, else returns `*RateLimited{Reset}` (jobs snooze). Typed errors:
`ErrNeedsReauth`, `ErrNotAffiliate`, `ErrNotManageable` (403), `ErrNotFound` (404),
`ErrUnavailable` (5xx/network), `*RateLimited`, `*Rejected{Message}` (other 400). Timeouts 10 s.
Metrics: `auc_twitch_requests_total{endpoint, class}`, `auc_twitch_token_refresh_total{result}`,
`auc_integrations{provider, status}` (gauge).

### 5.7 Disconnect

`DELETE /api/v1/integrations/twitch`: unsettled redemptions (open in ended auctions, or in the live
auction) > 0 and no `?force=true` → 409 `unsettled_redemptions` with `count`. Otherwise, under the
connection lock (busy for 5 s → 503 `busy`, nothing changed), in this order: hide every reward
(`is_enabled=false`), so none can be redeemed unseen; delete our EventSub subscriptions; delete
the rewards that neither our inbox nor Twitch shows with an UNFULFILLED redemption (the rest stay
hidden — deleting them would fulfil those redemptions); revoke both tokens (best effort); delete
the row (inbox rows keep `connection_id NULL`), still under the lock so no queued job runs
against a half-removed connection. Subscriptions that
could not be deleted are left to a `twitch.cleanup{subscriptionIds}` job (ids only, app token).
Rewards cannot be cleaned up later (the user token is revoked): any left on Twitch (disabled with
open redemptions, or Twitch down) are ours and manageable, so the next connect adopts them by
title instead of creating duplicates. With `force`, open
redemptions stay unfulfilled; paid bids in a live auction stay and can no longer be refunded
(refunds then end with `status_error needs_reauth`). The next connect of the same channel takes the
open redemptions of our rewards over (setup, before the backfill), so they can be settled again; a
timer that already runs opens the new connection's rewards.

---

## 6. Ingest, inbox and redemptions (`internal/ingest`, engineer B)

### 6.1 Webhook receiver `POST /webhooks/twitch`

Own chain, **not** the public per-IP limiter: `MaxBytes(64 KiB)` → handler:

1. Read the raw body (413 over the limit). Headers `Twitch-Eventsub-Message-Id` (1..128),
   `-Timestamp`, `-Signature`, `-Type` required (case-insensitive) → else 400.
2. **Failure limiter (before verifying):** an IP with ≥ 20 failed verifications in the last minute
   gets 429 for 1 min. Successful requests are never limited per IP (Twitch sends from shared IPs).
3. `eventsub.Verify(h, body, secrets, now)` (D): each secret of `TWITCH_EVENTSUB_SECRET` tried;
   timestamp older than 10 min or more than 1 min in the future → 403 `stale`; bad signature → 403.
   Both count as failures.
4. **After verification:** half the database pool is processed at a time, up to 256 requests wait
   their turn within the 8 s limit (more → 503; QA 2026-12-31: bursts were refused at 10), and a per-broadcaster bucket
   200/s, burst 2,000 (→ 429). They only bound a leaked secret; Twitch retries 5xx/429.
5. In-memory LRU of message ids (10,000 per instance, 15 min): seen → 204. Correctness does not
   depend on it (natural keys below).
6. Dispatch on message type and `subscription.type` (version `1`):

| Message | Action | Response |
| --- | --- | --- |
| `webhook_callback_verification` | `integrations.Events.Verified(subID)` | `200`, `text/plain`, body = challenge exactly |
| `revocation` | `Events.Revoked(subscription)` | 204 |
| `…redemption.add` | ingest (§6.2) | 204 after commit |
| `…redemption.update` | status update (§6.5) | 204 after commit |
| `…custom_reward.update` / `.remove` | `Events.RewardUpdated/Removed` | 204 |
| `user.authorization.revoke` | `Events.AuthorizationRevoked` | 204 |
| anything else | ignore (metric) | 204 |

Any database error → 500 (Twitch resends; I2). Metric `auc_webhook_requests_total{provider, result}`
with `result` ∈ ok, bad_signature, stale, failure_limited, rate_limited, duplicate, ignored, error.

### 6.2 Ingest of a redemption (`ingest.Insert`, also used by backfill)

1. `Directory.ByBroadcaster(broadcaster_user_id)` (D, cached 30 s); none → 204 ignored.
   `Directory.OwnsReward(conn, reward.id)` false (another reward on the channel) → ignored.
2. `nickname = CleanIncomingNickname(user_name, user_login)`, `message = CleanIncomingMessage(user_input)`,
   `amount = reward.cost` (outside 1..10⁹ → ignored + error log).
3. One transaction: participant upsert (`source twitch`, key = Twitch `user_id`, m1 §4.3 SQL) →
   `INSERT INTO inbox … ON CONFLICT (streamer_id, source, external_id) DO NOTHING RETURNING id`
   (`raw` = the event JSON; `redemption_status` = `fulfilled` if the event says so) → if inserted:
   `bid_texts` row (`bid_id = inbox.id`, `auction_id NULL`, 12-month expiry) when the message is
   not empty, and `river.InsertTx(inbox.deliver{inboxId})` → commit. Duplicates insert nothing.

Job args carry ids only, never names or messages (ADR-0013 redaction).

### 6.3 Delivery (River, queue `inbox`)

River picks up a job "~immediately after insert via LISTEN/NOTIFY", fetches at most every
`FetchCooldown` (100 ms) and polls every `FetchPollInterval` (1 s) as a fallback
([River v0.51.2](https://pkg.go.dev/github.com/riverqueue/river@v0.51.2)); jobs inserted with
`InsertTx` exist only if the transaction commits. That is well inside 2 s, so there is **no
separate in-process wake-up path** (one path to test).

| Job | Args | Does |
| --- | --- | --- |
| `inbox.deliver` | `{inboxId}` | row not `pending` → done. Read nickname/message (participants, bid_texts), `engine.Deliver`. `delivered`/`duplicate` → done. `noAuction` → `dropped/no_auction` + `status_wanted canceled` (decided: no holding). `limit` → `dropped/cap` + `canceled` (decided). A final engine rejection (`invalid`/`conflict`, e.g. a bid with that id already exists) → `dropped/rejected` + `canceled`, so a row never stays pending forever. All guarded by `WHERE state='pending'`, then `redemptions.apply` and a `redemptions` message. `ErrUnavailable`/`ErrBusy`/context → `river.JobSnooze(1s)` |
| `inbox.recover` | periodic 1 min | `pending` rows older than 30 s without a live job → `inbox.deliver` (crash between webhook commit and job start cannot happen with `InsertTx`, but a discarded job can) |
| `inbox.cancel` | `{inboxId}` | §6.5 |
| `inbox.cleanup` | periodic 24 h | `raw = NULL` after 14 days |
| `redemptions.apply` | `{connectionId}` | §6.6 |

Queues: `inbox` (MaxWorkers 20) only in a process that runs both `api` and `worker` (it needs the
engine; Stage 1 runs all roles in one process), `twitch` (MaxWorkers 4), `default` as today.
Per-connection jobs are unique by args while not yet running and loop until no work is left. A
process without the worker role builds an **insert-only** River client (no `Queues`, not started)
so the webhook can insert in its transaction. Metrics: `auc_inbox_ingested_total{source}`,
`auc_inbox_delivery_seconds` (histogram, `inbox.created_at` → delivery commit),
`auc_inbox_lag_seconds` (gauge, oldest `pending` row; README alert at 30 s),
`auc_inbox_dropped_total{reason}`, `auc_redemption_updates_total{status, result}`.

**No live auction:** the refund decision is taken when the job runs. A redemption that arrives in
the milliseconds before an auction is created, or after `AuctionEnded`, is refunded — the viewer
gets the points back; nothing waits, so nothing can block the next auction. A redemption arriving
just before an end is in the queue and makes `auction.end` answer `queue_not_empty` (M1 rule).

**Order (decided 2026-11-22, QA-10): arrival order is not guaranteed.** The queue holds paid
bids in the order their deliveries commit, and an auto-placed bid joins its lot in that order.
Redemptions that arrive within tens of milliseconds of each other can commit in a different
order than `redeemed_at`, because Twitch does not order webhook deliveries (at least once, no
sequence across messages or subscriptions) and `inbox.deliver` jobs run in parallel. Each paid
bid's `createdAt` is Twitch's `redeemed_at`, so the true time is always shown. Serialising
deliveries per streamer would not restore Twitch's order and would cost throughput, so it is
not done. "Oldest first" in the queue is the commit order (m1 §6.3: the queue is in arrival
order at the server).

### 6.4 Exactly once

| Duplicate source | Stopped by |
| --- | --- |
| Twitch resend (same message id) | LRU (fast path), then inbox unique key |
| Same redemption, new message id; backfill; two instances | inbox `UNIQUE (streamer_id, source, external_id)` |
| `inbox.deliver` twice (recover, retry, crash after commit) | `a.inbox` set in the actor; then the guarded consume update in the commit (§4.3) |
| Row delivered to auction A, A ended, B created, stale job delivers to B | guarded update (`state = 'pending'`) → batch rolled back |
| Refund requested twice (board + redemptions page, retries) | `status_wanted` already set / status no longer `unfulfilled` → no second PATCH |

### 6.5 Redemption updates from Twitch

`redemption.update` (status `fulfilled`/`canceled`): set `redemption_status`, clear a matching
`status_wanted`. `canceled` on a row that is `delivered` to a **live** auction → `inbox.cancel` →
`engine.SubmitIntegration(twitchCanceled{id})` → the bid leaves the auction (a refunded payment must
not count). Parts that would make a lot negative (a manual negative correction) stay:
`SubmitIntegration` then returns `engine.ErrStillCounted` with the committed result, and B sets
`status_error still_counted` (listed on the redemptions page) and finishes the job — it is not a
failure and is never retried. A `pending` row →
`dropped/canceled`. Ended auctions are not changed.

### 6.6 Refunds and accepts (M3-05)

**On the board** every removal of paid bids (`queue.delete`, `bid.remove`, `lot.delete`,
`lots.clear`, `lots.replace{replace}` with `paidBids`) goes through the normal commands endpoint
(§2.2); the commit sets `status_wanted` (`canceled` or `fulfilled`) and `OnRedemptions` enqueues
`redemptions.apply`. When one commit batch holds two requests for the same row (a board removal and
a redemptions-page refund racing), the first in batch order wins and the later one is reported
`in_progress` (review M3R H1). A settle that reaches the wanted status clears a `still_counted`
mark on the row (L2). The periodic sweep skips connections without tokens and marks their rows
`needs_reauth` instead of retrying them every minute (M7).

**Redemptions page:** `POST /api/v1/redemptions/actions {action, ids}` (1..500 inbox ids of the
user's streamer):

| Row | accept | refund |
| --- | --- | --- |
| delivered to the live auction | skipped `live_auction` (accepted at the end) | `engine.SubmitCommand(RefundCommand(≤ 100 ids per call))` — same effect as removing the bid with "Refund points" |
| delivered to an ended auction, `unfulfilled`, no `status_wanted` | `fulfilled` | `canceled` |
| `pending` | skipped `in_progress` | skipped `in_progress` |
| `dropped`, or `redemption_status ≠ unfulfilled` | skipped `settled` | skipped `settled` |
| `status_wanted` set | skipped `in_progress` | skipped `in_progress` |

Accepting is not offered while the bid **stays** in the live auction: an accepted redemption could
no longer be refunded when it is removed later. On the board, "Remove without refund" accepts and
removes in one step. Every change records `status_requested_by`.

**End of auction** (ended auctions only, else 409 `not_ended`):
`GET /api/v1/auctions/{id}/redemptions` → preview; `POST …/redemptions/settle {mode}`. Rows =
delivered to the auction, `unfulfilled`, no `status_wanted`, oldest first, at most **9,999** per
request (SPEC; the response says how many remain). Flags from `engine.RedemptionGroups`.

| Mode | Accepted | Refunded |
| --- | --- | --- |
| `acceptAll` | all | — |
| `refundAll` | — | all |
| `refundAllExceptWinner` | flag `Winner` | the rest (400 when the auction ended without a winner) |
| `refundAllExceptFirst` | flag `First` | the rest |

**`redemptions.apply{connectionId}`:** rows with `status_wanted` grouped by `reward_id`, ≤ 50 ids
per `PATCH …/redemptions?broadcaster_id&reward_id&id…` with `{status: FULFILLED|CANCELED}`. Ids in
the response → `redemption_status` = wanted, wanted cleared. Ids omitted → `GET …/redemptions?id=`
to learn the real status (already fulfilled/canceled elsewhere → set it, `status_error settled_on_twitch`).
404 (reward deleted) → `fulfilled` (Twitch auto-fulfils them), `status_error reward_deleted`.
403 → `status_error not_manageable`. `ErrNeedsReauth` → stop, rows keep `status_wanted`,
`status_error needs_reauth`. 5xx/429 → snooze. Publishes `redemptions` after each round. 9,999
refunds ≈ 200 calls, within a minute or two under the per-user bucket.

---

## 7. HTTP API, realtime and DTOs (engineer B; D implements the integration handlers)

### 7.1 Routes (all `/api/v1` session + SameOrigin unless noted)

| Method, path | Owner | Request | 2xx | Errors |
| --- | --- | --- | --- | --- |
| `GET /integrations` | D | — | `IntegrationList` | — |
| `GET /integrations/twitch/connect?returnTo=` | D | — | 302 to Twitch | 302 `/login` |
| `GET /integrations/twitch/callback` | D | — | 303 `returnTo?twitch=connected\|twitch_error=<code>` | — |
| `PUT /integrations/twitch/listening` | D | `{listening}` | `Integration` | 409 `not_connected` |
| `POST /integrations/twitch/check` | D | — | 202 | 409 `not_connected` |
| `DELETE /integrations/twitch[?force=true]` | D | — | 204 | 409 `unsettled_redemptions` (`count`) |
| `GET /integrations/twitch/rewards` | D | — | `TwitchRewards` | 409 `not_connected` |
| `PUT /integrations/twitch/rewards` | D | `TwitchRewardsWrite` | `TwitchRewards` | 400 · 409 `conflict` (`seq` = version) · 409 `not_connected` · 429 |
| `GET /redemptions?view=unsettled\|recent&cursor=&limit=` | B | — | `RedemptionList` (≤ 50, keyset) | 400 |
| `POST /redemptions/actions` | B | `RedemptionAction` | `RedemptionActionResult` | 400 · 429 |
| `GET /auctions/{id}/redemptions` | B | — | `SettlePreview` | 403 · 404 · 409 `not_ended` |
| `POST /auctions/{id}/redemptions/settle` | B | `SettleRequest` | `SettleResult` | 400 · 409 `not_ended` · 429 |
| `POST /webhooks/twitch` | B | raw | §6.1 | §6.1 |

The changed `queue.delete`/`bid.remove`/`lot.delete`/`lots.clear`/`lots.replace` use the existing
`POST /auctions/{id}/commands`. Rate limits (per user, in memory): connect 5/min; rewards PUT burst
3 then 1 per 2 s; actions 2/s burst 10; settle 1 per 5 s per auction. The remaining `/webhooks/`
catch-all keeps the public limiter.

### 7.2 DTOs

```go
// dto/live.go — Bid gains (privileged only; public DTOs unchanged):
RedemptionID string `json:"redemptionId,omitempty"` // inbox id of a paid bid (also on split parts)

// dto/settings.go — Settings gains Bids; a PUT without "bids" keeps the stored section (as wheel)
type BidsSettings struct {
    AutoAdd  string `json:"autoAdd"`  // always | whenMatches | never, default whenMatches (decided)
    NameFrom string `json:"nameFrom"` // message | username, default message
}

// dto/integrations.go
type Integration struct {
    Provider    string     `json:"provider"`            // twitch
    Connected   bool       `json:"connected"`
    Status      string     `json:"status,omitempty"`    // active|paused|reconnecting|error|needs_reauth
    ErrorCode   string     `json:"errorCode,omitempty"`
    Login       string     `json:"login,omitempty"`
    Listening   bool       `json:"listening"`
    Version     int        `json:"version"`
    Unsettled   int        `json:"unsettled"`           // open redemptions of ended auctions
    ConnectedAt *time.Time `json:"connectedAt,omitempty"`
}
type IntegrationList struct { Items []Integration `json:"items"` } // always one twitch item
type ListeningRequest struct { Listening bool `json:"listening"` }
type TwitchRewards struct {
    Version       int            `json:"version"`
    Prefix        string         `json:"prefix"`
    InputRequired bool           `json:"inputRequired"`
    Prompt        string         `json:"prompt"`
    BindToTimer   bool           `json:"bindToTimer"`
    Rewards       []TwitchReward `json:"rewards"`
}
type TwitchReward struct {
    Cost      int64  `json:"cost"`
    Color     string `json:"color"`
    Title     string `json:"title"`
    State     string `json:"state"`               // pending|ok|error|missing|retiring
    ErrorCode string `json:"errorCode,omitempty"`
    Enabled   bool   `json:"enabled"`             // as last seen on Twitch
    Paused    bool   `json:"paused"`
}
type TwitchRewardsWrite struct {
    Version       int                `json:"version"`
    Prefix        string             `json:"prefix"`
    InputRequired bool               `json:"inputRequired"`
    Prompt        string             `json:"prompt"`
    BindToTimer   bool               `json:"bindToTimer"`
    Rewards       []TwitchRewardSpec `json:"rewards"` // 1..20, order = position
}
type TwitchRewardSpec struct { Cost int64 `json:"cost"`; Color string `json:"color"` }

// dto/redemptions.go
type Redemption struct {
    ID          string    `json:"id"`
    Source      string    `json:"source"`
    Nickname    string    `json:"nickname"`
    Message     string    `json:"message,omitempty"`
    Amount      int64     `json:"amount"`
    ReceivedAt  time.Time `json:"receivedAt"`
    State       string    `json:"state"`            // pending|delivered|dropped
    Reason      string    `json:"reason,omitempty"` // dropped: no_auction|cap|canceled|rejected
    AuctionID   string    `json:"auctionId,omitempty"`
    AuctionName string    `json:"auctionName,omitempty"`
    Status      string    `json:"status"`           // unfulfilled|fulfilled|canceled|unknown
    Wanted      string    `json:"wanted,omitempty"` // in progress
    StatusError string    `json:"statusError,omitempty"`
}
type RedemptionList struct { Items []Redemption `json:"items"`; NextCursor string `json:"nextCursor,omitempty"`; Unsettled int `json:"unsettled"` }
type RedemptionAction struct { Action string `json:"action"`; IDs []string `json:"ids"` } // accept|refund; 1..500
// Error: set when a refund of live bids failed part way (200 with what was committed; the ids
// of the failed and later chunks are skipped with reason failed); the code is an ErrorBody code
type RedemptionActionResult struct { Accepted int `json:"accepted"`; Refunded int `json:"refunded"`; Skipped []RedemptionSkip `json:"skipped"`; Error string `json:"error,omitempty"` }
type RedemptionSkip struct { ID string `json:"id"`; Reason string `json:"reason"` } // not_found|settled|in_progress|live_auction|failed
type SettlePreview struct { AuctionID string `json:"auctionId"`; Count int `json:"count"`; Limit int `json:"limit"`; HasWinner bool `json:"hasWinner"`; Groups []SettleGroupSummary `json:"groups"`; Modes []SettleModeSummary `json:"modes"` }
type SettleGroupSummary struct { Group string `json:"group"`; Count int `json:"count"`; Amount int64 `json:"amount"`; TopNickname string `json:"topNickname,omitempty"`; TopAmount int64 `json:"topAmount,omitempty"` } // winner|first|other
// one per settle mode (in SettleRequest order), from the same per-redemption flags the settle
// request uses, over all Count rows; refundAllExceptWinner is refused (400) when !HasWinner
type SettleModeSummary struct { Mode string `json:"mode"`; Accepted int `json:"accepted"`; AcceptedAmount int64 `json:"acceptedAmount"`; Refunded int `json:"refunded"`; RefundedAmount int64 `json:"refundedAmount"` }
type SettleRequest struct { Mode string `json:"mode"` } // acceptAll|refundAll|refundAllExceptWinner|refundAllExceptFirst
type SettleResult struct { Accepted int `json:"accepted"`; Refunded int `json:"refunded"`; Remaining int `json:"remaining"` }
```

`unsettled` view = delivered to an ended auction, `unfulfilled`, no `status_wanted`; `recent` =
every row, newest first (dropped and errored rows show their reason). New error codes:
`not_connected`, `unsettled_redemptions`, `not_ended`, and `paid_choice_required` (409, from the
domain, with `count`); `count` reuses `ErrorBody.Count`. The domain `forbidden` (Refunds missing)
and `conflict` (negative lot) map as today. `generated/commands.ts` gains `PaidChoice` and the
`paidBids` field on the five commands.

### 7.3 Realtime

| Change | Detail |
| --- | --- |
| user message `integrations` | `{type, version}`: an integration's status, listening or counts changed → `GET /integrations` (and `/rewards` on `/settings`) |
| user message `redemptions` | `{type}`: unsettled rows or statuses changed → refetch open lists/previews |
| ops | none new: `PaidBidsRemoved` arrives as `bid.remove` (+ `lot.update`) ops; fixtures `engine/testdata/ops`: receive (queue), receive + auto-place, receive + auto-create lot, `queue.delete` of a paid bid (refund), `bid.remove` of one part of a split bid (accept; all parts go), `lot.delete` and `lots.clear` of lots with paid and manual bids |
| event actor | `{kind:"integration", id: connectionId}`; the UI shows "Twitch" |

Publishing from River workers uses the in-process hub (Stage 1, one process). Stage 2 needs the
Valkey fan-out (ADR-0005) for these messages too.

### 7.4 Config (B adds on day 1; documented in `.env.example`)

| Variable | Default | Rules |
| --- | --- | --- |
| `TWITCH_EVENTSUB_SECRET` | dev: `auc-dev-eventsub-secret` | comma list, each 10..100 printable ASCII; first signs new subscriptions, all verify (rotation = prepend, resubscribe, drop); required with the api role in prod, dev default refused |
| `TWITCH_EVENTSUB_CALLBACK_URL` | `PUBLIC_BASE_URL + /webhooks/twitch` | prod: `https`, port 443, path `/webhooks/twitch`; dev with the fake: `http://localhost:8080/webhooks/twitch` |
| `TWITCH_API_URL` | `https://api.twitch.tv/helix` | override refused in prod (like `TWITCH_ISSUER`) |
| OAuth endpoints | from `TWITCH_ISSUER` | `{issuer}/authorize`, `/token`, `/validate`, `/revoke` (= Twitch's real URLs for the default issuer) |

The Twitch app needs both redirect URLs registered: `/api/v1/auth/twitch/callback` and
`/api/v1/integrations/twitch/callback`.

---

## 8. Frontend (engineer C)

| Story | Component (under `features/`) |
| --- | --- |
| M3-01, M3-07 | `integrations/store.ts` (`useIntegrationsStore`: `items`, `rewards`, `load()`, refetch on `integrations`); `integrations/components/TwitchConnectCard.vue` on `/settings#twitch`: Connect (top-level navigation to `/api/v1/integrations/twitch/connect?returnTo=/settings%23twitch`), status pill + plain-language reason per `errorCode`, "Check again", listening switch, Disconnect (confirm; 409 → dialog with the count and "Disconnect anyway"); toast from `?twitch=…`/`?twitch_error=…` (incl. `not_affiliate`: "Channel points need Twitch Affiliate or Partner"); app-wide banner for `needs_reauth`; board top bar pill (status + unsettled count → `/redemptions`) |
| M3-02 | `integrations/components/RewardsEditor.vue`: prefix, rows (cost, colour, "apply colour to all"), input required + prompt, bind to timer; live title preview with a 45-character counter; Save → PUT; per-row state/error text; 409 → refetch + toast |
| M3-04 | `settings/components/BidsSection.vue` (`#bids`): auto-add, name from; a fixed note "Redemptions that arrive with no live auction are refunded"; part of the settings document (defaults and three-way merge cover the new section) |
| M3-05 | **`PaidBidsDialog.vue`** (shared, `auction/components/`), shown by every removal whose affected set has channel-point bids — delete a queued bid, remove a bid from a lot (`BidCard.vue`, `LotBidsDialog.vue`), delete a lot (`LotActionsMenu`), clear all, load/import in replace mode (`SavesDialog`, `ImportLotsDialog`). The client computes the affected set (whole redemptions via `redemptionId`) from its state. Copy: "{count} Twitch channel-point bids ({points} points) leave the auction." For one bid: "{nickname}'s bid of {points} points" and, if split, "all {n} parts". When manual bids are affected too: "The whole action can't be undone." Always: "This can't be undone — Twitch is updated now." Buttons: **Refund points** (hidden without Refunds, M4) · **Remove without refund** · Cancel. Sends the command with `paidBids`; a `paid_choice_required` answer (state changed meanwhile) reopens the dialog with the server's `count`. No undo toast for a clear/load that removed paid bids. Manual-only removals keep today's undoable flow. Twitch badge on paid bids. `redemptions/SettleRedemptionsDialog.vue` opens after a successful end when the preview count > 0 (four modes with counts, totals, top contributor; **"Accept all" preselected**, dismissible; amounts masked by Hide amounts; progress via `redemptions`); also from `history/AuctionResultView.vue` ("N unsettled → Settle") |
| M3-05, M3-06 | route `/redemptions` → `redemptions/RedemptionsView.vue`: tabs Unsettled / Recent, table (time, viewer, amount, message, auction, state + reason, Twitch status, error), multi-select → Accept / Refund, result summary with skipped reasons (`live_auction` → "refund it on the board; accepting happens at the end") |
| all | `shared/api/ws.ts`: `onIntegrations(version)`, `onRedemptions()`; `commandErrors.ts`: `not_connected`, `unsettled_redemptions`, `not_ended`, `paid_choice_required`, `forbidden` for refunds, the negative-lot conflict text |

i18n key prefixes (en + ru): `integrations.*`, `twitchRewards.*`, `twitchErrors.*` (every
connection and reward `errorCode`), `bidsSettings.*`, `redemptions.*`, `settleRedemptions.*`,
`paidBids.*` (removal dialog). `nameKey` parity test reads `backend/internal/auction/testdata/namekey.json`.

---

## 9. Work split

| Engineer | Owns |
| --- | --- |
| A — domain + engine | `backend/internal/auction/**`, `backend/internal/engine/**` (incl. ops fixtures) |
| B — platform + ingest | `backend/internal/{ingest,settings,realtime,httpapi,app,config,migrations,jobs,platform}/**`, `backend/tygo.yaml`, generated TS, `Makefile`, `.env.example` |
| C — frontend | `frontend/**` except `generated/` |
| D — Twitch | `backend/internal/{twitch,integrations}/**`, `backend/cmd/devtwitch/**` (and removing `cmd/devoidc`, with B switching `make dev-login`) |

**Day 1–2 interface PRs:** A merges §2.1 types, `PaidChoice` and the `paidBids` wire fields,
command constructors (stubs return `invalid "not implemented"`) and the §4.1 engine signatures; B merges
migration 00009, DTOs (§7.2), protocol constants, config keys, `settings.IntakeRules`, router mounts
calling D's handler type, and generated TS; D merges `eventsub` types + `Verify`, the
`Events`/`Directory`/`Redemptions` interfaces below and handlers returning 501.

```go
// D → B (internal/integrations, internal/twitch)
type Events interface {
    Verified(ctx context.Context, subscriptionID string) error
    Revoked(ctx context.Context, sub eventsub.Subscription) error
    RewardUpdated(ctx context.Context, ev eventsub.RewardEvent) error
    RewardRemoved(ctx context.Context, ev eventsub.RewardEvent) error
    AuthorizationRevoked(ctx context.Context, ev eventsub.RevokeEvent) error
}
type Directory interface {
    ByBroadcaster(ctx context.Context, broadcasterID string) (Connection, bool, error) // cached 30 s
    OwnsReward(ctx context.Context, connectionID, rewardID string) (bool, error)
}
type Connection struct { ID, StreamerID, BroadcasterID, Status string; Listening bool }
type Redemptions interface { // twitch.Client
    UpdateRedemptionStatus(ctx context.Context, connectionID, rewardID string, ids []string, status string) (map[string]string, error) // ≤ 50
    GetRedemptions(ctx context.Context, connectionID, rewardID string, ids []string) (map[string]string, error)
}
// integrations.Service: SetOpen(ctx context.Context, streamerID string, open bool) — wired to OnAuctionOpen
// B → D (internal/ingest), methods of ingest.Service:
//   Insert(ctx context.Context, conn integrations.Connection, ev eventsub.RedemptionEvent, raw []byte) (inserted bool, err error)
//   OpenCount(ctx context.Context, connectionID, rewardID string) (int, error) // rewardID "" = all rewards
// A → B: §4.1 (Deliver, SubmitCommand, SubmitIntegration, RedemptionGroups, hooks)
```

| Story | A | B | C | D |
| --- | --- | --- | --- | --- |
| M3-01 | — | migration, config, router chain, insert-only River client | connect card, banner | OAuth connect, tokens, refresh, validate, subscriptions, `twitch.setup`, fake |
| M3-02 | — | — | rewards editor | reward sync, error mapping, binding, Twitch-side changes |
| M3-03 | `receiveBid`, `Deliver`, `a.inbox`, guarded commit | webhook receiver, `Insert`, `inbox.*` jobs, queues | — | `eventsub.Verify`, `Directory` |
| M3-04 | auto-add, `LotNameKey`, intake rules in actors | settings `bids` section | bids section, `nameKey` parity | — |
| M3-05 | `paidBids` on the five removal commands, `PaidBidsRemoved`, `paidRemoved` on `LotDeleted`/`LotsReplaced`, `refundBids`, `twitchCanceled`, `SettleGroups`, `Decision.Redemptions` | actions, settle, `redemptions.apply`, redemption update handling | `PaidBidsDialog`, settle dialog, redemptions page | `UpdateRedemptionStatus`, `GetRedemptions` |
| M3-06 | `noAuction` / `limit` outcomes | refund routing in `inbox.deliver` | settings note, dropped rows on `/redemptions` | — |
| M3-07 | `OnAuctionOpen` | `integrations`/`redemptions` messages | status UI | status model, reconcile |

---

## 10. Tests, local Twitch and QA

### 10.1 Local Twitch without an Affiliate channel

`make dev-twitch` (B adds; runs `cmd/devtwitch` on `127.0.0.1:5556`; `make dev-login` = same
binary) prints the env to start the backend with (`TWITCH_ISSUER`, `TWITCH_API_URL`,
`TWITCH_CLIENT_ID/SECRET`, `TWITCH_EVENTSUB_CALLBACK_URL=http://localhost:8080/webhooks/twitch`,
`TWITCH_EVENTSUB_SECRET`). The fake (`twitchtest`, also used by Go tests via `httptest`) serves:
OIDC login (existing `authtest`), OAuth authorize/token/validate/revoke (auto-consent; flags
`-affiliate=false`, `-scopes=` to simulate refusals), Helix custom rewards and redemptions (stateful,
enforcing the documented rules: 50 limit, 45-char unique titles, client ownership, UNFULFILLED-only
updates, ≤ 50 ids, auto-fulfil on delete), EventSub subscriptions (create sends a signed challenge to
the callback; 409 on duplicates), and a control page at `/` with: rewards list, **Redeem** (viewer
name, text, reward) → signed `redemption.add`, **Send again** (same message id), **Resend** (same
redemption, new message id), **Burst** (N redemptions), **Cancel on Twitch**, **Accept on Twitch**,
**Edit/Delete reward on Twitch**, **Revoke authorization**, **Fail webhooks** (revocation
`notification_failures_exceeded`), and a log of every Helix call with its body (to see refunds).
Redeeming a **paused or disabled** reward is allowed by a "force" checkbox to simulate the binding
race. JSON control API under `/_control/` for tests. The Twitch CLI works too: `twitch event trigger
add-redemption -F http://localhost:8080/webhooks/twitch -s $TWITCH_EVENTSUB_SECRET -t <broadcasterId>
-i <rewardId>` and `twitch event verify-subscription add-redemption -F … -s …`
([CLI](https://dev.twitch.tv/docs/cli/event-command/)); its mock API excludes EventSub and does not
document channel-points support ([mock-api](https://dev.twitch.tv/docs/cli/mock-api-command/)),
hence our own fake. A real Twitch run needs a public HTTPS callback (e.g. a Cloudflare tunnel) and
an Affiliate test channel.

### 10.2 Automated (CI)

- **A:** `receiveBid` per strategy × name source (match by `LotNameKey`, first of several equal
  names, lot cap → queue, empty/invalid name → queue, overflow → queue), auto-extend `bid`;
  `BidQueued` of a paid bid not invertible, auto `BidMoved`/`LotAdded` undo back to the queue;
  each of the five removal commands × {manual only, paid only, mixed} × {no choice → 
  `paid_choice_required` with `count`, refund, accept}: manual-only unchanged and undoable; with
  paid bids → `PaidBidsRemoved` (whole redemptions, split parts in other lots included) + follow-up
  event with `paidRemoved`, `undo` → `not_invertible`, `Redemptions` statuses per outcome, refund
  without Refunds → `forbidden`, accept with Delete only → ok, negative-total `conflict`;
  `lots.replace{append}` needs no choice; `refundBids` ids without bids → only `Redemptions`;
  `twitchCanceled` partial removal; `PaidBidsRemoved` round trip, touches completeness, dependents
  refuse undo of an earlier move; **I6 property test**: random command sequences incl. undo,
  `lot.delete`, `lots.clear`, `lots.replace`, split, merge — every paid bid ever queued is, at every
  step, in a lot, in the queue, or in a `PaidBidsRemoved`, and no `Invert` result removes one;
  `SettleGroups` (ties, splits, no winner); `CleanIncoming*` tables; `namekey.json`.
  Engine: `Deliver` duplicate (same id ×10 concurrently → one `BidQueued`), after restart, to a new
  auction of a row consumed by the old one (guard rolls back, metric), `noAuction`, `limit`;
  refund commit sets `status_wanted` and, for a row already fulfilled, `settled_on_twitch` without
  rolling back; hooks fire on timer start/pause/expire/end; ops fixtures.
- **B:** webhook: 413, missing headers 400, bad signature 403, second secret accepted, stale
  (11 min) and future (2 min) 403, failure limiter 429 after 20, challenge body byte-exact, LRU
  duplicate, unknown broadcaster and foreign reward ignored, DB down → 500; 50 concurrent identical
  redemptions (mixed message ids) → one inbox row, one bid; **two app instances** on one DB
  receiving the same redemptions → exactly one bid each; restart between webhook commit and
  delivery → delivered once; **e2e latency**: signed webhook → WS `events` frame, 50 redemptions,
  every one < 2 s (assert), report p50/p99; no live auction → dropped + one CANCELED PATCH; over
  cap → dropped + CANCELED; actions table (§6.6, incl. `live_auction`); settle modes and the 9,999
  cap; `redemptions.apply` batching by reward, omitted ids, 403/404/429/401; raw cleanup at 14
  days; settings `bids` validation and "missing keeps stored"; DTO privacy (`redemptionId` only in
  privileged `Bid`, public lot keys unchanged).
- **D:** `eventsub.Verify` table; connect against the fake (cancel, state mismatch, wrong account,
  missing scopes, not Affiliate → nothing stored and token revoked); refresh serialised across two
  goroutines and two stores (one refresh call), 401 → refresh → retry, refresh failure →
  `needs_reauth`; setup creates four subscriptions and adopts on 409; rewards sync
  (create/update/remove, retiring with open redemptions, 50-limit and title pre-checks, 400 →
  `rejected_by_twitch`, 403 not manageable); binding flips `is_paused`, listening off sets
  `is_enabled=false`; reconcile adopts Twitch-side edits and resubscribes + backfills.
- **C:** stores react to `integrations`/`redemptions`; rewards editor validation and title
  preview; `PaidBidsDialog` affected-set computation (split parts across lots, mixed lots) and copy
  for each of the five entry points, Refund hidden without the permission, `paid_choice_required`
  reopens it; manual-only removals keep the undo flow; settle dialog modes with "Accept all" preselected;
  `nameKey` parity; i18n parity.

### 10.3 QA in a real browser (`make dev-twitch` + backend + frontend on spare ports, own `auc_qa` DB)

| Story | Steps | Pass when |
| --- | --- | --- |
| M3-01 | Connect; then log in as user A and authorise channel B (fake `-user`); then fake `-affiliate=false`; deny consent; `-scopes=channel:read:redemptions`; "Revoke authorization"; Reconnect | Connected shows the channel login; wrong account / not Affiliate → plain message, no row in `integration_connections`, fake log shows the revoke; cancel → toast; missing scope → refused; revoke → banner "Reconnect Twitch" within seconds; reconnect restores `active`; tokens in the DB are bytea, no plaintext |
| M3-02 | Save defaults (check: "Auction 100/500/1000/5000", purple, text required, bound); add 25,000 in red, "apply colour to all"; prefix of 41 chars; create a same-titled reward in the fake first; remove a reward that has an open redemption; edit cost on Twitch (fake); delete a reward on Twitch | Fake shows the rewards; too-long title refused before saving; collision shown on the row; removed reward disabled ("retiring") until settled, then deleted; Twitch edit adopted; deleted → "Save to recreate" |
| M3-02 binding | Start / pause / let the timer expire; end the auction; switch listening off | Fake shows rewards unpaused only while the timer runs (≈ 1 s), **hidden** (disabled) when listening is off |
| M3-03 | Redeem; Send again ×5; Resend ×5; Burst 200 while `kill -9` of the backend mid-burst, restart | Each redemption appears once; after restart every burst redemption is present exactly once; `/verify` ok; inbox rows = distinct redemptions |
| M3-04 | Default is "When matches". For each auto-add × name source: redeem a text matching a lot ("silksong" vs lot "Silksong "), a new text, an empty text | Always: joins or creates a lot; When matches: joins, else queue; Never: queue; username source uses the viewer name; undo of an auto placement returns the bid to the queue, never deletes it |
| M3-05 | Delete a queued paid bid → Refund points; remove a placed paid bid → Remove without refund; remove one part of a split bid; try undo of the earlier auto placement; delete a lot with paid + manual bids (try Cancel first); clear all with paid bids; load a save (replace) over lots with paid bids; delete/clear a table with manual bids only and undo it; refund from `/redemptions` a bid of the live auction; try Accept on it; end by wheel → dialog; settle "Refund all except winner"; next auction: "Accept all" (preselected); Cancel on Twitch a placed bid; Accept on Twitch then refund that bid | Every removal touching paid bids shows the dialog with count and points (split: all parts) and the "can't be undone" line; Cancel changes nothing; the fake log shows `CANCELED` for refunds and `FULFILLED` for removals without refund, in batches ≤ 50 per reward; undo is refused for every command that removed paid bids and still works for manual-only ones; no paid bid lands back in the queue; Accept in the live auction is skipped with the explanation; settle counts match the preview; Twitch-side cancel removes the bid; the accepted-on-Twitch bid is removed and its row shows "already accepted on Twitch"; nothing settled twice |
| M3-06 | No live auction: redeem 3 with "force" (unbound reward or binding race); create an auction; redeem with the timer stopped and binding off | The 3 are refunded at once (fake: `CANCELED`), appear on `/redemptions` Recent as "refunded: no live auction", and are **not** in the new auction; a redemption during a live auction lands in its queue |
| M3-07 | Fake "Fail webhooks"; stop the fake for 15 min; restart | Pill shows reconnecting → error with plain text → active after recovery; missed redemptions are backfilled |

**M3 "Done when" (same build):**

1. **Within 2 s:** 20 single redemptions from the fake's Redeem button with the board open; DevTools
   → WS frame time minus the fake's logged send time ≤ 2 s for every one (expect < 300 ms), plus the
   CI e2e test and `auc_inbox_delivery_seconds` p99 < 1 s.
2. **Never double-counted:** Send again / Resend / Twitch CLI `retrigger` / Burst with a SIGKILL
   restart / two backend instances on one DB (Go test) — the board's total equals the sum of
   distinct redemption costs, `/verify` ok, and `SELECT count(*) FROM inbox` equals the distinct
   redemptions sent.

---

## 11. Decisions and open points

> **Decided by the product owner (2026-11-22).** (1) A channel that is not Affiliate/Partner is
> refused with a plain explanation and nothing is stored · (2) default auto-add is **When matches**
> · (3) **removing a paid bid always refunds it at once and cannot be undone** — this overrides the
> recommendation (a separate undoable delete settled at the end); applied to every operation in
> §2.2: `queue.delete` and `bid.remove` of a paid bid refund the whole redemption; `lot.delete`,
> `lots.clear`, `lots.replace` (load, import), split and merge never drop a paid record, so they
> keep paid bids in the auction (back in the queue) and refund nothing; no inverse removes a paid
> bid; the UI confirms every refund with the points and the viewer's name — **revised by (11)
> below** · (4) the end dialog
> opens after every end with open redemptions, "Accept all" preselected, dismissible · (5) listening
> paused hides the rewards (`is_enabled=false`) · (6) default reward set as proposed (prefix
> "Auction", 100 / 500 / 1,000 / 5,000, purple, text required, bound to the timer) · (7 + 8) **no
> holding at all** — this overrides the earlier settled "hold for the next auction, default on"
> (SPEC *Product decisions*, ADR-0007 decision 7): a redemption that arrives with no live auction
> is refunded at once; there is no setting, no held state, no sweep and no expiry; ROADMAP M3-06
> becomes "Refund redemptions that arrive with no live auction" (§1) · (9) redemptions beyond the
> 10,000-bid cap are refunded automatically · (10) only the Twitch account the streamer logs in
> with can be connected. As a consequence of (3), accepting a redemption is not offered while its
> bid is in the live auction (§6.6).

> **Decided by the product owner (2026-11-22), item 11 — replaces the proposed bulk queue refund
> and revises (3): the streamer chooses each time.** Whenever channel-point bids leave the auction
> — deleting a queued bid, removing a bid from a lot, deleting a lot, clearing the table, replacing
> lots (load save / import) — the dialog offers **Refund points** (redemptions CANCELED) or
> **Remove without refund** (points stay spent, redemptions FULFILLED), plus Cancel. Both are
> immediate and not undoable (Twitch is updated); a command that removes paid bids cannot be undone
> as a whole, manual bids included, and the dialog says so. The commands carry `paidBids` (required
> when paid bids are affected, else `paid_choice_required`). Refund needs Refunds; remove without
> refund needs only the command's own permission. Paid bids no longer return to the queue when
> their lot is deleted, cleared or replaced; split and merge are unchanged. Manual-only removals
> keep today's undoable behaviour. Money donations (later) are not refundable, so only "remove"
> will apply to them (`Refundable`, §2.2). `queue.refundPaid` is dropped (§2.2, §2.3, §8).

No open points remain. Consequence to know: the queue has no bulk action, so ending an auction with
many queued paid bids (auto-add "Never") means placing or removing them one by one, as for manual
queue entries since M1.

Record of the original questions (answers above): 1 not Affiliate · 2 default auto-add · 3 deleting
a paid bid · 4 end dialog · 5 listening paused · 6 default reward set · 7 "no live auction" when
holding is off · 8 how long held redemptions wait · 9 beyond the bid cap · 10 which channel ·
11 bulk refund of the queue.

Settled and not re-asked: Free includes Twitch channel points; one live auction per streamer;
ending requires an empty queue; webhooks, not EventSub WebSocket.

**Docs outside this file that now disagree** (for the lead): `SPEC.md` *Product decisions* →
Integrations ("held for the next one by default") and *Ending the auction*; ADR-0012 §5 table
("paid inbox rows over the cap are held with reason cap"); `security.md` Layer 3 "Abuse cap"
("excess paid bids are held"); README open questions Q14 (now decided: refund) and Q16 (moot for
channel points). `README.md` §2 and `capacity.md` were updated with this revision.
