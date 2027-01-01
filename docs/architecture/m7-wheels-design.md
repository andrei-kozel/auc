# M7 design, part 1: wheel games and verifiable random

Status: approved by the owner in conversation, 2026-12-31 (the wheel rules of §2, server-side games,
"our own" verifiable random). Points marked **(call)** are engineering choices made while writing.
Covers M7-01, M7-02, M7-03 and removing a lot from the wheel. Tips (M7-04, 05, 08) and Kick (M7-07)
follow when the owner has the developer accounts. VK (M7-10), Donation Alerts (M7-06) and DonatePay
(M7-09) wait for the lawyer.

## 1. Intent

Streamers want a wheel that lasts and builds suspense; viewers want to believe the result. So: every
format gives each lot exactly its share of the total, every screen shows the same game, a refresh
loses nothing, and with verifiable random anyone can recompute the winner.

Not goals: games drawn in the browser, random.org, spicy final, reverse spin, nesting.
A failure would be: a result known to anyone before the end, or odds that differ from the shares.

## 2. Formats

| Format | Each spin | Why the odds are right |
| --- | --- | --- |
| `normal` | picks the winner, slice = share | direct |
| `dropout` | takes one lot out; the winner was drawn first, hidden | the first draw is a normal one |
| `dropoutClassic` | takes one lot out, slice = real chance to go | lot *i* of *n* goes with (T − wᵢ) / ((n − 1)·T), so P(win) = Σⱼ≠ᵢ (T−wⱼ)/((n−1)T) · wᵢ/(T−wⱼ) = wᵢ/T, by induction |
| `battle` | a group of 2–4 lots; the winner takes the others' points | the expected points of a lot never change, and at the end it has T or 0 |

- **Dropout slices (call):** slice of lot *j* ∝ 1/wⱼ, so small lots tend to go first and the favourites
  meet at the end. The loser is drawn by those slices among all but the winner. The settings say that
  the slices are for show.
- **Battle bracket:** in a bracket round the lots that have not played yet are taken smallest first in
  groups of `group`; one left over goes through. When all have played, a new bracket round starts.
- **Opening:** with more than `show` lots (2–50, default 10), rounds are played at once when the game
  starts until `show` are left (a battle stops earlier when the next duel would end it: at least one
  spin is always played). Same draws, no animation. The page says how many dropped.
- **Round length (call):** `roundMs`, 2–60 s, default 5 s. *Play rounds by itself* (default on) spins the
  next round 2.5 s after the last one, from the tab that started the game.

## 3. Domain (`internal/auction`)

```go
type Game struct {
    ID     string      // NewID
    Seq    int64       // of its WheelGameStarted (Apply)
    Format Format      // dropout | dropoutClassic | battle
    Group  int         // battle: 2..4
    Slots  []WheelSlot // as the game started
    Total  int64
    Winner string      // dropout: key drawn first; never leaves the server
    Out    []string    // keys out of the game, first to last
    Opened int         // how many of Out went in the opening
    Left   []WheelSlot // still in, with their current points (battle adds the losers')
    Played []string    // battle: keys that have played in this bracket round
    Round  int         // spins played
    Rounds int         // spins in the whole game
    Seal   *Seal       // verifiable: what the draws came from
}
```

`StartGame` plays the opening. `DrawRound(game, …) Spin` draws the next spin, an ordinary `Spin` with
`Game` (id) and `Round`. `Game.Play(spin) Game` is the only way a game moves on, used by Apply, the own
list and the checker. The game is over when one lot is left.

| Command | Event | Notes |
| --- | --- | --- |
| `wheel.start {format, group, show}` | `WheelGameStarted{game}` | same conditions as `wheel.spin`; `game_running` while a current game is not over |
| `wheel.spin {game?}` | `WheelSpun{spin, next?}` | plays the next round of a running game; otherwise a normal spin, which ends a finished game. With `game`, only a round of that game (`spin_stale` when it is over), so a late "next round" never replaces a result |
| `wheel.cancel` | `WheelGameCancelled` | gives up the game; logged |
| `wheel.confirm {spinSeq}` | `AuctionEnded` | the last spin of a finished game; method `dropout` or `battle`, points and chance as the game started |
| `wheel.exclude {lotId, out}` | `WheelLotExcluded` | the lot stays in the auction with its points but not on the wheel |
| `wheel.seal` | `WheelSealed{seal}` | §4 |

None can be undone, and none touches a lot. All need *Pick the winner*.

- **Changes during a game:** until its last round, a game is current while the wheel's slots equal
  `Game.Slots`. A change stops it (`spin_stale`): undo the change or start again. Paid bids that arrive
  meanwhile wait in the queue, whatever the auto-add setting or the AI says, and rounds may be spun
  with bids in the queue.
- **The timer** cannot start during a game, also not by undoing a pause (`game_running`), and an earlier spin cannot be confirmed.
- **After the last round (call):** the result stands while the winning lot exists. The bids that waited
  can be placed or refunded, and then the winner is confirmed (confirming needs an empty queue).
- **Hidden winner:** `dto.Game` has no field for it, and with a seal the seed is sent only with the
  last spin.

## 4. Verifiable random

1. **Before:** the server draws a 32-byte seed and shows a ticket address on the wheel page ("Fair
   spin · Ticket 12"). `SHA-256(seed)` is one press away there (copy), and on the ticket's page. The next seal is made in the same event as the spin that uses the last one, so a
   fingerprint is always out before the bids of the spin are final.
2. **Draws:** `random(n)` number *k* of a step is the first 8 bytes of
   `HMAC-SHA256(seed, "auc-wheel-1\n" + step + "\n" + digest + "\n" + k)`, big-endian; values from
   ⌊2⁶⁴/n⌋·n up are skipped; else mod n. `step` is `spin`, `start` or `round/<n>`; `digest` is the hex
   SHA-256 of the lines `key:weight\n` of the starting slots. The duration is not part of it.
3. **After:** the seed is shown. `/tickets/{id}` recomputes the hash and every draw in the visitor's
   browser and says whether they match. The ticket also lists the numbers drawn (`drawn`: the start,
   then the rounds) and the page compares each: with the lots alone, changed weights would pass
   whenever they hit the same lot.
   A Dropout New round is drawn from slices of `max(1, ⌊smallest weight left × 1,000,000 / weight⌋)`;
   the winner, drawn first, is left out of the range.

What it proves: the streamer and moderators could not know or choose the result. It does not protect
against the operator of the service, who holds the seed; the page says so. A public random beacon could
be mixed in later without changing the page.

- The ticket page shows lot numbers, amounts and, once the auction has ended and the streamer's page is
  public, lot names (profanity filter and hidden names apply). **Lot totals are public there even when
  the streamer hides them**; the setting says so. A re-spin has its own ticket; each names its number in
  the auction, so re-spins are visible.
- Setting `verifiable`, off by default. Auction wheel only **(call)**. Pro from M9-04.
- `wheel_tickets(id, auction_id, streamer_id, n, hash, created_at, revealed_at, result)`, written in the
  commit transaction, deleted with the auction. No names are stored in it.

## 5. Own list

`POST /api/v1/wheel/spin` gains `start: {format, group, show}`, which starts a game and plays its first
round, and answers `{spin, game}`. Without `start` it plays the next round of a running game, else spins
normally. `DELETE /api/v1/wheel/game` gives the game up; saving the list ends it too. Every tab gets
`wheel {version, spin?, game?}`; no `game` means there is none. Item keys are their 1-based numbers.

## 6. Settings, DTOs, database

- `settings.wheel`: `format`, `group` 2–4 (2), `show` 2–50 (10), `roundMs`, `autoNext`, `hideOut`
  (dropped lots leave the list), `verifiable`.
- `AuctionState.game`, `.seal`, `.wheelOut`; ops `game`,
  `game.round`, `game.current`, `seal`, `wheel.out`. `Spin.game`, `.round`, `.seal`.
- Migration `00018_wheel_games.sql`: end methods `dropout` and `battle`, `wheel_tickets`.

## 7. Screens

The format is chosen in the spin settings, in every size of the page, and in Settings → Wheel; their
button says "Dropout · 3 s". While a spin or a game is on, the choice is locked. A running game shows
"Round 3 of 9 · 7 left", the button text "Start", "Next round", and "Give up". The list strikes out dropped lots, or shows
points won in a battle. After a round a short line says who dropped out or who took whose points; the
winner dialog opens only at the end. Each lot has "Take off the wheel". With verifiable random on, the
line "Fair spin · Ticket 12" is under the wheel. Phones: moderators do not see the wheel (as today).

**The same in every size.** A line above the wheel names the lot under the pointer while the wheel
turns. It is read from the angle that is drawn, never from the result, and written only when the lot
changes. When the wheel cannot spin, the main button does what helps ("Go to the queue", "Pause the
timer") and the reason stands beside it.

**From 900 px** the page is one screen: the lists scroll inside, as high as the wheel's card, and the
wheel takes all of its card. What belongs to it stands in the free corners beside it, so it never
moves: upper left the format, the round and what the last round changed (or the lot under the
pointer); upper right Play by itself, Give up, Show all lots, Result; lower left the lots that left at
the start and the bids that wait; lower right the ticket. Where the card is about as wide as high,
the corners are rows over and under the wheel. A reason or a stopped game is said under the title,
where two lines are kept free. In a very low window the page scrolls.

**Below 900 px** (`useWheelLayout`: `stack`, or `side` for a phone on its side) nothing above the
wheel, and nothing in the resting height of the bar, depends on the state, so the wheel never moves:

| Place | What |
| --- | --- |
| Top row | Back, Auction / Own list, "⋯": spin settings, last result, lots on the wheel, copy the fingerprint, Give up or Show all lots |
| Line | The auction and its lots; the round of a game; the lot under the pointer; "Result"; the last winner |
| Wheel | All of it, between the line and the bar; `side`: at full height on the left |
| Bar, ready | Fair spin and ticket · Spin, full width ("Start · Battle" for a game) |
| Bar, blocked | The reason · the button that helps, full width |
| Bar, turning | Fair spin and ticket, or the round · "Spinning · result in 5 s" |
| Bar, game | What the last round changed · Auto, Next round |
| Bar, result | Winner, chance, points, check and details · Spin again, Confirm winner. It may cover the wheel's lowest edge |

"Details" opens the winner dialog. The result takes the focus only from the bar, the hub or from
nowhere. A page that loads with a winner that is not confirmed yet shows it again.

## 8. Tests

- Exact odds of all formats for small wheels by walking every draw; a seeded 200,000-game run for larger
  ones. Go and TypeScript agree on shared vectors (`testdata/wheelgame`).
- Random command generator with games, seals and exclusions; replay is exact.
- No DTO, op, log line or public answer holds the hidden winner or an unrevealed seed.
- Browser: both dropouts and battle to the end, a refresh mid-game, a second tab, a bid arriving
  mid-game, the ticket page, a tampered ticket.
