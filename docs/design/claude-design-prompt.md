# Claude Design prompt

Paste the block below into Claude Design. For a large brief, run it once for the design system and the auction board, then ask for the remaining screens a few at a time ("now screens 8 and 9"). The first export is in `docs/ui/`.

```text
Design the UI for "auc" (working name), a web app where streamers run live auctions that their viewers fund with channel points and tips. The streamer picks a winner by highest bid or with a weighted wheel. Global product, English and Russian UI (Russian text is ~20–30% longer — leave room). Streamers keep it open all evening while live, so it must look good when screen-shared and be fast to use mid-stream.

Users
- Streamer: owns the auction, connects integrations, runs timer and wheel, sees all amounts. Logs in with Twitch.
- Moderator: helps run the live auction with limited permissions, often from a phone.
- Public viewer: no login; watches the live board and browses a streamer's history.
- Admin (us): internal operations area.

Style
- Dark theme default, light theme too. Modern, clean, a little playful (it's for streams), never gamer-neon kitsch.
- Dense but readable: the lot table can have 100+ rows. Big legible numbers for totals and the timer.
- One accent colour plus status colours (success, warning, danger, info).
- Streamer board: desktop only (1920×1080 and 1440×900). Moderator view, public pages, dashboard and admin: must work at 360 px wide.
- Output a small design system first: colour tokens (light + dark), type scale, spacing, radius, motion, and the components listed below. It will be built in Vue 3, so keep components reusable.

Core concepts
- Lot: an option viewers bid on (a game, a movie, an anime). Number (#15), name, type (Games, Movies, Series, Anime, Videos, Other), optional links (Steam, IMDb, MyAnimeList…), total, list of bids.
- Bid: nickname, message, amount in points, source (Twitch, StreamElements, Streamlabs, Donation Alerts, manual), time.
- A lot's total is always the sum of its bids.
- Plans: Free and Pro (€4/month). Pro unlocks AI-checked bids, the dashboard, unlimited moderators, all integrations, verifiable random.

Screens
1. Auction board (streamer, desktop): lot table (#, name + link icon, type chip, total, winning-chance %, "by viewer_one +4" contributors with a popover of amounts, pin, lock-percentage); big countdown timer (start/pause/reset, +/−, ×2, click to type); incoming bid queue as cards (amount, nickname, message, source icon, AI score badge; drag onto a lot, new lot, split, delete, to matching lot); top bar with auction name and type, total, integration status pills (active / reconnecting / error), who's online (streamer + moderator avatars), buttons New auction / Spin wheel / End auction; collapsible rich-text rules panel; "edited by mod_anna" flash on changed lots; "Copy live board link" button.
2. Split-bid dialog: source bid, rows of lot + amount or %, remaining counter, suggestions parsed from the message, Apply disabled until rows sum to the total.
3. Wheel: weighted slices, centre image, participant list with chances, format selector (Normal, Dropout, Battle Royale), spin settings, winner reveal with "interesting facts", Battle Royale bracket view.
4. Moderator view (mobile first, 360 px): compact lot list, bid queue with place/split actions, timer controls if permitted; disabled controls show which permission is missing.
5. Moderators (streamer): list with presets (Helper, Moderator, Co-host), permission matrix of toggles, "Create invite link" (single use, expires in 24 h) with copy button, "Import Twitch moderators".
6. Event log: timeline with actor avatar, action, before → after, time, Undo per event, "Roll back to here"; dependent-events warning dialog; filters by person and type.
7. AI review queue and rules (Pro): bids scored 4–6 with original message, AI guess (title, type, cover, store link, confidence), score x/10, per-rule reasons (✓/✗), actions accept / pick another candidate / reject / override; rules editor with hard rules and soft rules (weight slider 1–10) and auto-add / review / reject thresholds. Show the monthly AI-checked-bid allowance and the "allowance used up → manual queue" state.
8. Public live board (/@handle/live, no login, mobile friendly): streamer header, timer, lots with totals and chances (totals may be hidden by the streamer — design that state), read-only, "auction ended → see results" state, Report link in the footer.
9. Public auction history (/@handle, no login, mobile friendly): streamer header; auction cards (date, duration, type, winner with cover, method, participant count); auction detail with every lot, link and final place; most popular lots by type; participants leaderboard by number of bids (nickname list only if the streamer enabled it — design both states); filters for date, type, nickname; NO amounts anywhere; Report link.
10. Streamer dashboard (Pro, works on mobile): KPI tiles, auctions per week by type, most active viewers with amounts/wins/streak, popular lots with tabs per type, winners, activity heatmap, viewer profile drawer.
11. Integrations: cards for Twitch channel points, StreamElements, Streamlabs, Donation Alerts, Kick, Ko-fi and others with connect/disconnect, status, Pro lock on extra integrations; conversion rate; auto-add strategy (Always / When matches / Never); "hold payments when no auction is open" toggle.
12. Settings: sticky table of contents (Timer, Auction display, Appearance, Bids, Channel points, Tips, Public page, Privacy) incl. "show donor nicknames on public pages" (off by default), profanity filter toggle, page private toggle.
13. Plans and billing: Free vs Pro comparison, trial banner ("Pro trial: 9 days left"), upgrade prompts on locked features, plan page with current plan and "Manage subscription".
14. Login and onboarding: "Log in with Twitch"; pick your handle (availability check, shows /@handle); then connect Twitch channel points, set the conversion rate, create the first auction.
15. Admin area (internal, desktop): user search, user detail (plan, trial, block), reports queue (reported page, reason, action), erasure requests, admin audit log.

States to show
- Empty states, loading skeletons, connection lost / reconnecting banner, permission-denied for moderators, AI unavailable fallback ("sent to manual queue"), Pro-locked feature, plan limit reached (e.g. "one live auction at a time").

Do NOT design OBS overlays, video requests, marble auction, lucky-bid wheel or a desktop app.
```
