# auc — Functional Specification

> **auc** is a working name; the product name is chosen before launch (see `docs/naming.md`). "PointAuc" below always means the original site this spec was derived from.

Last updated: 2026-11-17 · Source doc: https://claude.ai/artifact/9eg62RjvDcZFTLs8UBmtBm

## Overview

PointAuc is a browser app where a streamer runs an auction that viewers fund with Twitch channel points or donations, then picks a winner with a wheel or by highest bid. This document describes what a copy needs to do; it is a functional spec, not a working site. It is based on the public [pointauc\_frontend](https://github.com/Pointauc/pointauc_frontend) repository and its [user guide](https://pointauc.com/docs/).

**Our version differs from the original:** it is a global SaaS run from Sweden (see *Product decisions*); no OBS overlays; video requests, the marble auction, the lucky-bid wheel and the desktop app are not in v1; a Go backend with a Vue frontend; bids stored as a list of bidder records; and five new features — a public auction history, a streamer dashboard, AI link enrichment with rule scoring, and moderators with permissions (see the sections after *Other pages and features*).

**Typical session**

1. The streamer connects Twitch and/or a donation service.
2. Viewers redeem a channel-point reward or donate, writing a lot name (a game, a movie, any option) in the message.
3. Each payment arrives as a *bid*. It is added to a matching lot, creates a new lot, or waits in a queue for the streamer to place.
4. A countdown timer runs; late bids can extend it.
5. When the timer ends, the streamer takes the top lot or spins the wheel, where each lot's slice is proportional to its total.

**Users and roles**

| Role | What they do |
| --- | --- |
| Streamer | Owns the auction, connects integrations, manages lots, runs the timer and wheel |
| Viewer | Places bids through Twitch or a donation service; watches the result on stream and on the public history page |
| Moderator | Helps run a streamer's live auction with the permissions the streamer grants (see *Moderators*) |
| Admin (us) | Operates the service through an internal admin area (see *Product decisions*) |

The app also works offline from streaming: any group decision (lottery, poll, contest) can be run with lots added by hand.

## Product decisions

Settled on 2026-11-17. A change to any of these needs an update here and, where it affects the architecture, an ADR in `docs/architecture/adr/`.

**Business**

| Topic | Decision |
| --- | --- |
| Model | Global SaaS with a free tier, operated from Sweden as an enskild firma |
| Payments | Paddle as merchant of record (handles VAT and sales tax); no crypto. Russian cards won't work, accepted |
| Price | Pro €4/month or €40/year, 14-day Pro trial for new streamers |
| Market | English and Russian UI; Russian speakers welcome, but nothing targets Russia (no ruble prices, .ru domain or Russian hosting) |
| Name | **Bidspin** (decided 2026-12-31), subject to a trademark search and registering bidspin.gg and bidspin.app; bidspin.com is taken. The code keeps the working name `auc` until the rename (M8-09). No pointauc code or assets are reused (its licence is PolyForm Noncommercial) |
| Team | Small team, no deadline; first target is M0–M3 |

**Plans**

| | Free | Pro |
| --- | --- | --- |
| Live auctions at a time | 1 | 1 |
| Wheel formats | all | all |
| Public history and live board | yes | yes |
| Integrations | Twitch channel points + one tip service | all |
| Moderators | 1 | unlimited |
| AI-checked bids | — | monthly count, set after the eval |
| Streamer dashboard | — | yes |
| Verifiable random | — | yes |

Every auction is capped at 10,000 bids. Viewers never pay.

**Accounts and access**

- Login with Twitch at launch; Kick and VK ID later. One account can link several logins later.
- A login is required to create an auction; public pages need no login.
- Every streamer picks a unique handle: `/@handle` and `/@handle/live`. It can be changed once every 90 days; the old address redirects and stays reserved for 90 days (decided 2026-12-31, M8-10).
- Moderators join via a single-use invite link valid for 24 hours, or are imported from the Twitch channel.
- After a downgrade to Free the streamer picks which moderator stays active; without a choice the longest-serving one stays. The others are paused, not removed, and a live auction is never affected (decided 2026-12-31, M9-07).
- Every page works on a phone, the streamer board included (decided 2026-12-31, UX review; before, the board was desktop-only).

**Integrations**

- First integration (M3): Twitch channel points.
- Then, in order: StreamElements, Streamlabs, Donation Alerts, Kick, Ko-fi, DonatePay, VK Video Live, the rest.
- A channel-point redemption that arrives with no live auction, or beyond the 10,000-bid cap, is refunded at once; nothing is held for a later auction (decided 2026-11-22, M3). What happens to money donations in that case is decided with the first tip service.
- Removing channel-point bids from the auction (one bid, a lot, clearing or loading) asks each time: refund the points, or remove without refund. Either way it cannot be undone. A moderator needs the *Refunds* permission for either choice (decided 2026-12-08, M4).

**Moderators** (decided 2026-12-08, M4; details in `docs/architecture/m4-design.md` §11)

- Rollback needs a new *Roll back* permission (plus *Undo others*), on only in Co-host. A rollback restores lots, bids, the queue and the auction's name and type exactly as at the chosen event, except that channel-point bids that arrived since go to the queue and bids refunded or removed since stay removed; the timer, the wheel's latest spin and lot numbering are never rolled back. It is refused if someone acted since the preview. It works on a phone too.
- Undo of one action undoes all events of that command except a timer auto-extension; actions older than the last ~1,000 events are rolled back instead of undone.
- *Refunds* covers removing channel-point bids (refund or not) and the end-of-auction settle dialog; the redemptions page stays the streamer's.
- Imported Twitch moderators get the Helper preset and become active on their first login, with a notice and a Leave button; people who never log in are forgotten after 30 days. Import uses a one-time Twitch consent, keeps no token, and only adds moderators.
- The moderator limit counts active moderators only; until billing exists (M9) there is no limit. Accepting an invite when already a moderator is refused.
- Only the streamer creates auctions, manages moderators, integrations, settings, saves, history and the redemptions page. *Edit settings* covers the auction's name and type (and AI rules later).
- Moderators see the live auction and its log, not history. The streamer's *Hide amounts* and *Show chances* apply on their screens; *View amounts* governs per-person amounts; every preset includes it (the board is on stream anyway), and the streamer can switch it off per moderator. Everyone with access sees the log; a removed moderator keeps their name in it, a deleted account shows "Deleted user".
- Everyone on the board sees a 5-second badge naming who changed a lot or bid (not for their own actions). Moderators can leave a streamer's team themselves.

**Public pages, dashboard and admin** (decided 2026-12-31, M5; details in `docs/architecture/m5-design.md` §13)

- Nicknames on public pages (contributors, most active participants, nickname filter) sit behind one *Show nicknames* switch, off by default. The nickname filter is an exact match.
- Lot totals have two switches: live on by default, history (with chances) off by default. The board's *Hide amounts* always hides live totals. Per-person amounts are never public.
- The public live board shows the top 100 lots and the timer; no bid queue and no wheel spin.
- A private page says "This page is private". A hidden auction is left out of every public figure and counts in the private dashboard.
- Public pages look the same to everyone, the owner included, and follow the device's light or dark theme; the app stays dark by default.
- The profanity filter shows the first letter and asterisks, on by default. The report form has a bot check (Turnstile) and 5 reports per hour per IP; personal-data reports go to the privacy request form.
- Two lots are the same when their link is the same, else when their name is.
- The dashboard and viewer profiles are Pro. Until billing exists (M9) everyone has Pro and only an admin grants trials. Moderators with *View amounts* see the dashboard figures, never viewer profiles. One view covers at most 366 days.
- Bids typed by the streamer or a moderator for themselves count in totals but not as a viewer. A split bid is one bid. Duration runs from creation to end. Viewers have a longest and a current streak.
- The admin area has its own hostname behind Cloudflare Access, the admin role and an 8-hour session; erasure, export and blocking need a login from the last 10 minutes.
- Blocking freezes an account and keeps its data. Unblocking restores it; the streamer turns listening back on.
- Erasure: a Twitch login proves the identity and erases it at every streamer; without one an admin judges the request, for the named streamers only. The Twitch id is kept so later bids stay Anonymous. Personal fields of the request go 30 days after it is closed.

**Personal data (GDPR)**

| Data | Rule |
| --- | --- |
| Emails | Never stored; logins give only user id, nickname and avatar |
| Integration tokens | Encrypted at rest |
| IP addresses | Only in memory for rate limiting, or in logs kept 14 days and anonymised |
| Bid messages | Kept 12 months, then deleted |
| Donor nicknames | Stored with bids; shown on public pages only if the streamer switches it on |
| Erasure request | Nickname becomes "Anonymous" everywhere, messages deleted, amounts kept; logged |
| AI | Only message text is sent to the provider, never a nickname |
| Processors | UpCloud, Cloudflare, Anthropic, Paddle, Grafana Labs, Microsoft Azure (encrypted backups), each with a data processing agreement |

A lawyer reviews the setup before launch (M8).

**Operations**

- Hosting: UpCloud Helsinki, one app server plus Managed PostgreSQL; Cloudflare in front. Page load from Russia is tested before M5 ships, because Russian ISPs reportedly throttle Cloudflare; accepted if pages are usable within 10 s on two Russian networks, otherwise decided on the measurements.
- Cloudflare Pro from the public launch; Free is enough for a closed beta (decided 2026-12-31).
- Encrypted backups are copied off UpCloud to Azure storage in the EU (decided 2026-12-31).
- AI: Claude and OpenAI, one as the main provider and the other as an automatic backup; the models are chosen by an eval. Details in `docs/architecture/m6-design.md` §12.
- Monitoring: Grafana Cloud (EU) for metrics and alerts; self-hosted GlitchTip for errors, with personal data scrubbed. Alerts from both go to Telegram (decided 2026-12-31).
- Code: private GitHub repository, GitHub Actions CI.
- Admin area (internal, own role): user lookup, plan and trial changes, blocking, reports, erasure requests, audit log.
- Abuse: profanity filter on lot names and nicknames (streamer can switch it off), a *Report* link on public pages, terms of service that make streamers responsible for their pages.

**Not in v1:** OBS overlays, video requests, marble auction, lucky-bid wheel, desktop app, viewer login to see one's own amounts, public API tokens (after launch, Pro only), custom streamer themes (after launch, Pro).

## Auction board

The auction page (`/`) is the main screen: a table of lots on one side, a queue of incoming bids and the timer on the other. Every lot holds a name and a running total; the lot with the highest total leads.

**Lots**

| Function | Behaviour |
| --- | --- |
| Add lot | Type a name and an optional amount in the "Add Lot" form; lots get a sequential number (`#15`) used for fast targeting |
| Edit | Rename inline; change the amount directly or with "Add Cost" (adds on top of the current total) |
| Delete / Clear all | Delete one lot, or clear the whole table after a confirmation; a clear can be undone from a notification |
| Search | Filter lots by name |
| Pin | Pin favourite lots to the top (can be turned off in settings) |
| Winning chance | Optional column showing each lot's share of the total, rounded to 2 decimals |
| Locked percentage | Lock a lot to a fixed share of the total; it recalculates as other lots change (see formula below) |
| Contributors | Shows "by {name}" plus "+N"; a popover breaks down who contributed how much |
| Extras | Attach a YouTube trailer to a lot; links pasted as names are auto-converted to the linked title (toggle in settings) |
| Hide amounts | Setting that hides values of lots and bids, for blind auctions |
| Compact view / autoscroll | Denser table and automatic scrolling for long lists; animations are switched off above 100 lots |

Locked lot amount, where the denominator uses the sum of all locked percentages:

```latex
\text{locked} = \text{unlockedTotal} \times \frac{p}{100 - \sum p_{\text{locked}}}
```

Locked percentages together must stay below 100%. Editing a locked lot's amount by hand unlocks it.

**Bid queue**

Incoming bids appear as cards showing amount, user and message. Each card can be:

- dragged onto a lot to add its amount there,
- turned into a new lot ("New"),
- sent to a lot whose name matches ("To {lot}"),
- added to a random lot ("Add to Random Slot"),
- split across several lots, or deleted.

Splitting reads the bid message and suggests rows. Supported patterns: amounts (`30 Game A, 70 Game B`), percentages (`25% Game A, 75% Game B`), an even split (`Game A / Game B`) and lot numbers (`50 #15`). The split can only be applied when the rows add up to the bid total.

The queue can be sorted oldest, newest, lowest or highest first. "Try your luck" lets a donor gamble a bid on a small wheel; a win multiplies it, a loss keeps it as is. A *marble auction* mode converts every bid into marbles at a set price per marble.

**Timer**

| Control | Effect |
| --- | --- |
| Start / pause / reset | Reset returns to the initial time from settings |
| + / − and +×2 | Add or remove the configured step, or twice the step |
| Click on digits | Type an exact time from the keyboard |
| Auto-extend | Add time on a new lot, a leader change or a donation, unless the timer already shows more than a set limit |
| Total time | Optional counter of time the timer has actually run |

**Undo and history log**

An actions log records every change: lot added, renamed, re-priced, deleted, lots replaced, auction cleared, bid processed, split, edited or deleted, reward status changed. Each entry shows before → after and can be reverted. A second tab lists pending bids.

**Saves and archive**

The auction can be saved as named archives, overwritten, restored, exported to a file and imported. An autosave slot is always kept, and the last deleted or overwritten archive is kept as a safety copy. Lots can also be imported from a pasted list or a CSV with chosen name and cost columns.

**Ending the auction**

The streamer either takes the top lot or opens the wheel (next section). For Twitch, a bulk dialog then accepts or refunds channel-point redemptions: take all, refund all, refund all except the winner, or refund all except first place. It shows totals and the biggest contributor per group and is capped at 9,999 bids. In our version the dialog opens after every end with open redemptions, with "Accept all" preselected, and can be dismissed (see `docs/architecture/m3-design.md` §11).

## Wheel

The wheel page (`/wheel`) picks a winner at random, weighted by each lot's total, and every format gives each lot exactly its share of the total as its chance to win. The wheel takes its participants from the auction table, from an imported file or from pasted text.

**Formats**

| Format | How it plays | Fairness rule |
| --- | --- | --- |
| Normal (default) | One spin; slice size = share of total | P(win) = lot / total |
| Dropout, "New" (simulated, recommended) | Winner is drawn first with normal odds; the app then generates a dramatic elimination order and spins one loser off at a time | Same odds as Normal; eliminated slices are for show |
| Dropout, "Classic" | Each spin eliminates a lot using real-time probabilities, so slice sizes reflect elimination chance | Same odds as Normal, proven in a published PDF |
| Battle Royale | Lots are put in a bracket of duels between similar amounts; the winner of each spin takes the loser's points | P(win) = lot / total, proven by induction; the final is about 50/50 |

Battle Royale has a *Grouping* slider to put 3–4 lots in a round instead of 2, for large fields. Dropout has an option to hide dropped lots.

**Spin settings**

| Setting | Effect |
| --- | --- |
| Duration | Fixed seconds, or random between a min and max |
| Spicy final / pace | Re-spin near the end, a blocked random zone, max distance and spinning in reverse, for suspense |
| Dividing (split) | Breaks large lots into several slices spread around the wheel; visual only |
| Nesting | Groups cheap lots so fewer spins are needed |
| Centre image | Upload, URL, built-in images, or 7TV/BTTV/FFZ emotes once Twitch is connected |
| Import participants | Text file or pasted text, one per line as `name,amount`; amount defaults to 1; can be kept out of the auction |

**Randomness sources**

| Source | How it works | Limits |
| --- | --- | --- |
| Standard | The server's cryptographic random number generator | None; viewers must trust the service |
| Verifiable (own) | The server draws a secret number before the spin and shows its fingerprint and ticket ID; the number is shown after the spin, and anyone can recompute the result on a public ticket page (`/tickets/:id`) | Lot totals are public on the ticket page; the service itself holds the number until the spin |

**After the spin**

The winner is shown with "interesting facts": the lot's final chance and the chance that any lot priced at or below it would win. A lot can be deleted from the wheel and its points returned to the others; wheel lots can be saved back into the auction.

## Integrations

Integrations turn viewer payments into bids in real time; the streamer connects them from an "Connect Apps" dialog and can start or pause listening per group (channel points, donations). The repository has an adapter per service under `src/domains/bids/external-integrations/`.

| Service | Group | How it connects |
| --- | --- | --- |
| Twitch | Channel points | OAuth; the app creates custom rewards named "prefix + cost" on the channel |
| Kick | Channel points | Rewards created by the app |
| VK Video Live | Channel points | Rewards created by the app |
| Donation Alerts | Donations | OAuth |
| DonatePay | Donations | API key; region choice donatepay.ru or donatepay.eu |
| Donli | Donations | OAuth 2.0 or a personal key |
| Donate Helper | Donations | API token from its dashboard |
| DonateX, IHAQ Donate, MemeAlerts, Tourniquet | Donations | Each has its own login or key flow |

**Channel-point rewards (Twitch)**

- A list of rewards with cost and colour; one colour can be applied to all.
- Rewards can be bound to the timer: enabled while it runs, disabled when paused or finished.
- Cancelled redemptions can be returned automatically.
- Errors are explained in plain language: more than 50 rewards on the channel, titles over 45 characters, duplicate titles, cost below 1.

**Donations**

- Money is converted to points at a configurable rate, in either direction (for example 10 × 100 = 1,000 points).
- A donation can add time to the timer.
- Token-based services warn the streamer to hide their screen before showing an API key.
- Our version stores every bid as a record on the server (see *Bid data model*); personal data rules are in *Product decisions*.

**How a bid lands**

A setting decides auto-adding: *Always* (every bid becomes or joins a lot), *When matches* (only if the name fully matches a lot) or *Never* (all bids wait in the queue). Another setting decides whether the bid name comes from the message or the username.

**History of redemptions**

The history page lists completed orders (time, user, cost, message, which lot it went to, status) and can refund selected Twitch rewards.

**Public API**

A logged-in user can generate a personal token for the Pointauc API, so external tools can push bids or read state. A copy would need to decide whether to offer this.

## Settings and customization

Settings live on one long page with a table of contents (Website, Timer, Appearance, Extra modes, Integrations, Bids general, Channel points, Donations, Other, API) and are stored as switchable *presets*.

| Group | Settings |
| --- | --- |
| Presets | Several named settings templates; switch, create, import and export them |
| Timer | Initial time; +/− step; add time on new lot, on leader change, on donation; skip adding when the timer shows more than N; conditions for when to add or not add; show total running time |
| Auction display | Show total, winning chances, buyout, viewer names; hide amounts; lot pinning; auto-parse links in lot names; bid-queue sort order |
| Appearance | Primary colour, background tone, auction background (default, geometry with a colour, or uploaded image with overlay opacity and blur) |
| Rules | A rich-text rules panel (headings, colours, links, alignment) shown beside the board; resizable, with its own background |
| Extra modes | Lucky bid wheel and marble auction — **not in v1** |
| Bids general | Auto-add strategy (Always / When matches / Never); bid name from message or username |
| Channel points | Reward list, common reward name, bind rewards to timer, return cancelled rewards |
| Donations | Money-to-points rate and direction, add time on donation |
| API | Personal token, regenerate, link to API docs |
| State transfer | Export or import the full site state: table, pending bids, archive, app settings, wheel settings |

Some settings are saved to the account and some only in the browser, so clearing browser data can lose part of them. Keyboard hotkeys exist for timer actions, adding bids to lots and toggling integration groups.

## Other pages and features

| Page / feature | Route | What it does |
| --- | --- | --- |
| Auction history | `/history` | Past auctions with winner, chance and duration; filters by date (30/90 days); activity heatmap, weekday chart, top participants leaderboard (wins, points, donations, participation, streak), points vs donations; restore or delete an auction; tags such as "Underdog Victory" or "Long Run" |
| New auction | dialog | Names a new auction and resets the table and queue; the previous one moves to history once a winner is confirmed |
| Video requests (**not in v1**) | `/video-player` | Viewers pay to queue YouTube videos, Twitch clips or VODs; a player with now playing, queue, history, filters and "next pick" rules; chooses which integrations feed it |
| Ticket verification | `/tickets/:id` | Shows a ticket of the verifiable random and repeats its draws in the browser, so anyone can check a spin |
| Desktop app (**not in v1**) | `/desktop-sync` | A Windows (Electron) build; syncs saves, history and login with the browser |
| Recovery | `/recovery` | Saves local data back to the server after a failure |
| Changelog | dialog | "What's new" pop-up grouped as new functionality, improvements and fixes, crediting contributors |
| Tutorials | in-app | Step-by-step guided tours with progress ("Step 2 of 5") |
| User manual | `/docs` | Separate documentation site (VitePress), English and Russian |
| Languages | — | English, Russian, Ukrainian and Belarusian |
| Authenticity check | — | Each deploy publishes SHA-256 hashes of its files so anyone can compare the live site with the source |

The navigation menu shows Auction, Wheel, History, Settings, Ticket verification and Video requests, plus links to GitHub, Telegram and a support page.

## Bid data model

Every lot keeps its bids as an array of bidder records, and the lot total is the sum of that array. Nothing is stored as a bare number, so history, the dashboard and moderation can always answer "who put what into which lot".

```json
{
  "id": "lot_42",
  "number": 15,
  "name": "Hollow Knight: Silksong",
  "type": "game",
  "links": [{ "kind": "steam", "url": "https://store.steampowered.com/app/1030300" }],
  "total": 1500,
  "bids": [
    { "id": "bid_901", "nickname": "viewer_one", "title": "silksong pls", "amount": 1000, "source": "donationalerts", "createdAt": "2026-11-17T19:02:11Z" },
    { "id": "bid_917", "nickname": "viewer_two", "title": "Silksong", "amount": 500, "source": "twitch", "createdAt": "2026-11-17T19:05:40Z" }
  ]
}
```

| Bid field | Required | Meaning |
| --- | --- | --- |
| `nickname` | yes | Donor or viewer name from the payment service; "Anonymous" when missing |
| `title` | yes | The text the viewer wrote (the original bid message), kept even after the lot is renamed |
| `amount` | yes | Value in points after currency conversion |
| `id` | yes | Unique id, used for undo, refunds and splits |
| `source` | yes | `twitch`, `donationalerts`, `donatepay`, `manual`, … |
| `originalAmount`, `currency` | no | What the donor actually paid, before conversion |
| `externalId` | no | Redemption or donation id at the service, needed for Twitch refunds |
| `createdAt` | yes | When the bid arrived |
| `placedBy` | yes | `auto`, the streamer, or a moderator's id |

Rules that follow from this model:

- **Pending queue** = bids not yet placed in any lot, the same record shape.
- **Split** = one incoming bid becomes several records with the same `externalId`, one per target lot.
- **Merge lots** = the bid arrays are concatenated; no bid is lost.
- **Manual "Add Cost"** creates a bid with `source: manual` and the streamer's or moderator's name, so totals stay explainable.

## Public auction history

Every streamer gets a public page at `/@handle` (history) and `/@handle/live` (live board), which anyone can open without logging in. The handle is chosen at signup and defaults to the channel name. Viewers see who took part and what won; only the streamer (and moderators allowed to) see how much each person bid.

**What the page shows**

- **Auction list**, newest first: date, duration, auction type (game, movie, …), number of lots and participants, the winning lot and how it won (top bid, normal wheel, dropout, battle).
- **Auction detail**: every lot with its link, its final place, and the nicknames that bid into it; the winner with its winning chance at the moment of the spin.
- **Most active participants**: nicknames from donations and channel points, ranked by number of bids and auctions joined.
- **Most popular lots**: lots that appeared in the most auctions or collected bids from the most people, matched across auctions by their link (two "Silksong" spellings with the same Steam link count as one).
- **Search and filters**: by date range, auction type and nickname, so a viewer can find their own history.

**Who sees what**

| Data | Public viewer | Streamer | Moderator |
| --- | --- | --- | --- |
| Auctions, lots, winners, links | yes | yes | yes |
| Nicknames that bid into a lot | streamer setting, **off by default** | yes | yes |
| Per person: number of bids, auctions joined | yes | yes | yes |
| Per person: amounts bid (each bid and totals) | no | yes | with permission |
| Lot totals and winning chances | setting, off by default | yes | yes |
| Bid messages (`title`) | no | yes | yes |

**Rules**

- An auction appears on the public page when the streamer confirms a winner and ends it; running auctions are not shown.
- The streamer can hide a single auction, or make the whole page private.
- Anyone can ask to be erased (GDPR). Their nickname becomes "Anonymous" everywhere and their bid messages are deleted; amounts stay so totals still add up. Requests are handled in the admin area and logged.
- Every public page has a *Report* link that goes to the admin area. Lot names and nicknames pass a profanity filter the streamer can switch off.
- The public live board (`/@handle/live`) shows lots, lot totals (the streamer can hide them), winning chances and the timer of a running auction, read-only; never per-person amounts.
- Viewers cannot log in to see their own amounts across streamers in v1 (decided 2026-12-31).

## Streamer dashboard

The dashboard (`/dashboard`, logged in) is the private, numbers-included version of the history: how many auctions ran, who pays most, and which lots win, split by auction type.

**Auction types.** Each auction has a type chosen when it starts: Games, Movies, Series, Anime, Videos, or Other; the streamer can add custom types. Each lot inherits the type, and the AI step (next section) can correct it per lot.

| Widget | Shows | Filter |
| --- | --- | --- |
| Auction count | Auctions per week or month, total and per type | Date range |
| Totals | Points and money collected, split channel points vs donations | Date range, type |
| Most active viewers | Ranking by total amount, number of bids, auctions joined, wins; with a streak column | Date range, type |
| Viewer profile | One viewer's bids across all auctions: lots, amounts, dates | Click a nickname |
| Most popular lots | Per type: most auctions entered, most distinct bidders, most money, most wins | Type tabs: Games, Movies, Series, Anime, … |
| Winners | Each winning lot with its chance and selection method | Date range, type |
| Activity | Heatmap by day and a weekday chart | Date range |

All figures are computed from the bid records, so they always add up to the history page. Moderators can see the dashboard only if they have the *View amounts* permission.

## AI link enrichment and rule scoring

When a bid arrives from Donation Alerts or a similar service, an AI step works out what the viewer asked for, attaches a store or database link, and scores it from 1 to 10 against the streamer's rules. The score decides whether the bid is added automatically, waits for review or is rejected.

> Diagram: AI enrichment flow (donation → AI identifies lot → finds store link → scores vs rules 1–10 → auto-added 7–10 / review 4–6 / rejected 1–3)

Thresholds are defaults the streamer can change; a score of 7–10 is added, 4–6 goes to review, 1–3 is rejected.

**1. Identify and link**

| Lot type | Link sources | Facts pulled for scoring |
| --- | --- | --- |
| Games | Steam, Epic Games Store, GOG | Genre, release year, single/multiplayer |
| Movies | IMDb, Kinopoisk | Genre, year, runtime |
| Series | IMDb, Kinopoisk | Seasons, episodes, episode length |
| Anime | MyAnimeList, IMDb, Kinopoisk | Episodes, genre |
| Videos (later, not in M6) | YouTube | Length, channel |

The AI reads the bid message (typos, slang, mixed languages), picks the most likely title and type, and shows its confidence. If the found link matches an existing lot, the bid joins that lot instead of creating a duplicate. Low confidence or several candidates → the bid goes to review with the candidates listed.

**2. Streamer rules**

Rules are written in plain language per auction type. Each rule is either *hard* (breaking it caps the score at 1) or *soft* with a weight from 1 to 10 for how much it matters.

| Example rule | Kind | Weight |
| --- | --- | --- |
| No horror games | hard | — |
| Must be available on Steam or Epic | hard | — |
| Prefer games shorter than 20 hours | soft | 7 |
| Prefer singleplayer | soft | 5 |
| Movies released after 2000 | soft | 4 |

**3. Score and explanation**

The score is 1–10 with a short reason per rule, shown on the bid card, for example: *6/10 — singleplayer ✓, Steam ✓, length 40 h ✗ (prefer < 20 h)*. The streamer or a moderator with *Review AI* can override any score; overrides are logged.

**Operational rules**

- AI runs on the backend, never in the browser; API keys stay on the server.
- Only the bid message text is sent to the AI provider, never the nickname or any other viewer identity.
- Results are cached per title, so the same game is looked up once.
- If the AI or a store lookup fails or times out, the bid goes to the normal manual queue; bids are never lost.
- Channel-point bids can go through the same step; a rejected Twitch redemption can be refunded. Donations cannot be refunded by the app, so they stay flagged for the streamer.
- Links and facts come from our own copy of Wikidata and Steam's app list. A fact missing there (such as a game's length) is an AI estimate, labelled as one, and never triggers a hard rule.
- The bid is in the queue before the AI starts. A low-scored channel-point bid waits for a person to confirm the refund; the streamer can turn on automatic refunds.
- Providers: Claude and OpenAI, one main and one backup; the models are confirmed by an eval, on real bid messages once both providers are in the privacy text. Pro includes a monthly number of AI-checked bids (set after the eval); when it runs out, bids go to the manual queue.

## Moderators

Moderators work on the streamer's live auction from their own browser, with the permissions the streamer gives them. Every action is logged with who did it and can be undone. Because several people now edit one auction at once, the auction state must live on the server, not in the streamer's browser as in the original.

**Adding moderators**

- The streamer creates an invite link (single use, valid 24 hours), or imports the channel's Twitch moderators in one click.
- The moderator logs in with Twitch and sees the streamer's auction in their list.
- The streamer picks a preset, then ticks or unticks single permissions. Access can be removed at any time and takes effect immediately.

**Permissions**

| Permission | Allows | Helper | Moderator | Co-host |
| --- | --- | --- | --- | --- |
| Place bids | Move pending bids into lots, create a lot from a bid | yes | yes | yes |
| Edit lots | Add, rename and pin lots, fix links and lot type | yes | yes | yes |
| Group lots | Merge duplicate lots (bids are kept, see *Bid data model*) | yes | yes | yes |
| Split bids | Split one bid across several lots | no | yes | yes |
| Delete | Delete bids or lots (removing channel-point bids also needs *Refunds*) | no | yes | yes |
| Change amounts | Edit bid amounts, add manual bids and queue entries, lock a lot's percentage | no | no | yes |
| Review AI | Accept or reject bids the AI scored as borderline, override a score | no | yes | yes |
| Timer | Start, pause, add or remove time | no | yes | yes |
| Pick winner | Spin the wheel, end the auction | no | no | yes |
| Refunds | Remove channel-point bids from the auction (refund or remove without refund); settle redemptions at the end of the auction | no | no | yes |
| View amounts | See per-person amounts and the dashboard | yes | yes | yes |
| Edit AI rules and settings | Rename the auction and change its type; AI rules (M6). The streamer's settings page stays the streamer's | no | no | no |
| Undo others | Revert actions made by other people | no | yes | yes |
| Roll back | Restore the auction to an earlier event (also needs *Undo others*) | no | no | yes |

Managing moderators is reserved for the streamer and cannot be granted.

**Action history and rollback**

- Every change is an event: who, when, what, and the value before and after (same list as the original's actions log, plus the actor).
- Anyone can undo their own last actions; *Undo others* is needed for someone else's.
- **Undo one action** reverts just that event. If a later event depends on it (a bid was moved, then its lot merged), the app shows the dependent events and offers to revert them together.
- **Roll back to a point** restores the auction as it was at a chosen event; the rollback itself is logged and can be undone. Channel-point bids are never lost or brought back by it, and the timer is not changed (see *Product decisions* → Moderators).
- The log can be filtered by person and type, and everyone on the board sees a badge with the actor's name on every lot and bid change in real time.

## Technical architecture

In our version the Go backend owns the auction: it receives bids, runs the AI step, keeps the state and its event log, and pushes every change to all open clients over a WebSocket. This differs from the original, where the state lives in the streamer's browser; moderators, rollback and public history all need a single shared copy on the server.

> Diagram: payment sources → Go backend (integrations, auction state + event log, AI enrichment, history + stats) ⇄ WebSocket ⇄ Vue clients (streamer app, moderator app, dashboard, public history page); backend ⇄ database, backend ⇄ AI + store APIs

Integrations connect from the backend, so bids keep arriving while no browser is open and the AI step can run before anyone sees the bid. The browser tabs only display and send commands; the timer runs on the server and clients show its value.

| Layer | Original | Our version |
| --- | --- | --- |
| Frontend | React 19, TypeScript, Vite, Mantine, Tailwind, Tiptap | Vue 3, TypeScript, Vite; UI kit and rich-text editor to be chosen |
| Client state | Redux Toolkit, TanStack Query | Pinia, mirroring server state |
| Backend | Separate service, not in this repo | Go: REST for commands and history, WebSocket for live updates |
| Real time | Socket.IO, Centrifuge, SignalR | WebSocket hub per auction in Go; integration clients for each payment service in Go |
| Storage | Browser storage plus account saves | PostgreSQL (UpCloud Managed PostgreSQL) for auctions, bids, events, rules and permissions |
| AI | None | Backend calls an AI model and looks titles up in its own catalogue copy (Wikidata, Steam), with a cache |
| Auth | Twitch and service logins | Twitch login (Kick and VK ID later); moderators via invite links; public pages need no login |
| Overlays | OBS overlay pages | Not included |
| i18n | en, ru, ua, be | English and Russian at launch |

**Build order** (the full plan with story IDs is in `ROADMAP.md`)

1. Go backend with auction state, event log and WebSocket; Vue auction board with lots, bid records, timer, top-bid winner.
2. Normal wheel weighted by lot totals.
3. Twitch channel points feeding the bid queue from the backend.
4. Moderators with permissions and undo.
5. Public auction history, then the streamer dashboard.
6. AI link enrichment and rule scoring.
7. Then: dropout and battle formats, more tip and donation services, Kick.

The original is published under its own licence (see `LICENSE` and `NOTICE` in the repo); check it before reusing code, names or assets.

## Sources

- [Pointauc/pointauc\_frontend](https://github.com/Pointauc/pointauc_frontend) (README, AGENTS.md, routes, English locale file)
- [Pointauc user guide](https://pointauc.com/docs/)
