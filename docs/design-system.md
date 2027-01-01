# auc design system

The Vue implementation of the auc UI design: tokens, fonts and base components in
`frontend/src/shared/ui/`, and a living style guide at **`/design-system`** (dev builds only:
`npm run dev`, then open <http://localhost:5173/design-system>).

Roadmap story M0-09 (done); it unblocks M1-05.

## Source

|                    |                                                                                                                                                                                                                                                                                                                                                                                                                                                            |
| ------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Design file        | `docs/ui/auc — Twitch auction UI.html` (Claude Design export, 5.6 MB)                                                                                                                                                                                                                                                                                                                                                                                      |
| How it was read    | The `__bundler/manifest` (base64 + gzip) was decoded with a standalone Python script in a scratch directory; each board is a nested bundle with its own manifest and template. No script from the file was run.                                                                                                                                                                                                                                            |
| Boards in the file | Design system · Themes (Sage, Caesar, Stratos × dark/light) · 1 Auction board · 2 Split bid · 3 Wheel · 3b Winner reveal & Battle Royale · 4 AI review queue · 4b AI rules editor · 5 Moderators & permissions · 5b Event log · 6 Integrations · 7 Settings · 8 Public history · 8b Public auction detail · 8c Public history (mobile, 390 px) · 9 Streamer dashboard · 9b Dashboard (mobile) · 10 Login · 10b Onboarding · States (empty, loading, error) |
| Fonts              | DM Sans (UI) and Outfit (display, numbers), bundled unchanged from Google Fonts; Onest for Cyrillic, added by us from Fontsource. All SIL OFL 1.1                                                                                                                                                                                                                                                                                                          |

The product screens are **not** built yet; only the system they will be built from.

## Files

```
frontend/src/
├── assets/fonts/            dm-sans-latin.woff2, dm-sans-latin-ext.woff2, outfit-latin.woff2,
│                            onest-cyrillic.woff2, onest-cyrillic-ext.woff2,
│                            fonts.css (@font-face), DMSans-OFL.txt, Outfit-OFL.txt, Onest-OFL.txt
├── shared/ui/
│   ├── index.ts             public API — import { AButton, … } from '@/shared/ui'
│   ├── tokens/
│   │   ├── tokens.css       primitives: type, spacing, radius, sizes, motion, z-index, lot types
│   │   ├── theme-dark.css   default theme (Sage) + Caesar/Stratos dark overrides
│   │   ├── theme-light.css  light theme (Sage) + Caesar/Stratos light overrides
│   │   ├── base.css         reset, body, focus ring, type helper classes, keyframes
│   │   └── index.ts         token names as data, breakpoints, cssVar()
│   ├── composables/         useTheme (initTheme), useField, focus helpers
│   ├── icons/icons.ts       icon shapes copied from the design (24 px grid, 1.8 stroke)
│   └── components/<AName>/  one component per folder, tests in __tests__/
└── dev/design-system/       /design-system page (DesignSystemView, DsShowcase)
```

## Theming

- `<html data-theme="dark|light" data-palette="sage|caesar|stratos">`. Sage is the default palette.
- **Default theme** (product owner, 2026-12-31): until someone chooses, public pages (routes with
  `meta.public`) follow the device's `prefers-color-scheme`, and the app, the login page and the
  admin area are dark. A stored choice wins everywhere. The default is never stored, and
  navigating between public pages and the app switches it (`router/themeDefault.ts`).
- `initTheme()` (called in `main.ts`) applies the stored preference or that default.
  `useTheme().setPreference()` accepts `dark`, `light` or `system`; `system` follows
  `prefers-color-scheme` and keeps following it when the OS setting changes. Preference and
  palette persist in `localStorage`.
- `public/theme-init.js` sets both attributes before the first paint, so no page flashes the wrong
  theme. It is a small blocking file because the CSP allows no inline scripts, and it repeats the
  storage keys and the list of public addresses; a unit test compares it with the router.
- Any element can open a nested theme scope by carrying **both** `data-theme` and
  `data-palette` (the style guide does this to show both themes side by side). Teleported
  content (`AModal`) inherits the scope only if its `to` target is inside it.
- Custom streamer themes (accent + base, described on the design board) are not implemented;
  the design's derivation rules are noted under _Open questions_.

## Tokens

All values are CSS custom properties. Components use nothing else. Hex values below are Sage.

### Colour (theme)

| Token                                       | Dark                  | Light                   | Use                                        |
| ------------------------------------------- | --------------------- | ----------------------- | ------------------------------------------ |
| `--color-bg`                                | `#0F1110`             | `#E9E7E2`               | Page background                            |
| `--color-surface`                           | `#181B19`             | `#FFFFFF`               | Cards, panels, dialogs                     |
| `--color-surface-2`                         | `#202421`             | `#F4F3EF`               | Inputs, nested tiles, bid cards            |
| `--color-surface-3`                         | `#2A2F2B`             | `#EAE8E2`               | Tracks, skeletons, neutral avatars         |
| `--color-border`                            | `#2B302C`             | `#E0DED8`               | Dividers, card outlines                    |
| `--color-border-strong`                     | `#6B736D`             | `#858A86`               | **Added.** Form control edges (≥ 3:1)      |
| `--color-text`                              | `#EDF0EE`             | `#191B1A`               | Body text                                  |
| `--color-text-2`                            | `#A9B1AC`             | `#565C58`               | Muted text, labels                         |
| `--color-text-3`                            | `#8E968F`             | `#646A66`\*             | Placeholders, disabled                     |
| `--color-accent`                            | `#8DB398`             | `#4E6B57`               | Primary buttons, selection, progress       |
| `--color-accent-2`                          | `#6E9A7B`             | `#6E8C77`               | Secondary accent (Twitch source dot)       |
| `--color-on-accent`                         | `#0D1A12`             | `#FFFFFF`               | Text on accent                             |
| `--color-accent-fg`                         | `#9DC4A8`             | `#3D5A46`               | Accent-coloured text and links, focus ring |
| `--color-accent-soft`                       | `#1F2C24`             | `#E2EAE3`               | Leader row, accent tints                   |
| `--color-success` / `-soft`                 | `#5CC48A` / `#15301F` | `#2A7346`\* / `#E1F0E6` | Active, paid, auto-add                     |
| `--color-warning` / `-soft`                 | `#EDB04C` / `#33260E` | `#94570A` / `#F9EAD2`   | Review, reconnecting                       |
| `--color-danger` / `-soft`                  | `#F07A6D` / `#3A1916` | `#B83228` / `#FAE2DF`   | Error, reject, destructive                 |
| `--color-on-danger`                         | `#181B19`             | `#FFFFFF`               | **Added.** Text on solid danger            |
| `--color-info` / `-soft`                    | `#74A9F2` / `#152439` | `#2560B3` / `#E0EAF8`   | Live edits, tips, AI fallback              |
| `--color-scrim`                             | `rgb(0 0 0 / .6)`     | `rgb(20 22 21 / .42)`   | Modal backdrop                             |
| `--color-inverse-bg` / `-fg`                | = text / bg           | = text / bg             | Tooltip, neutral toast                     |
| `--color-wheel-1…4`, `--color-on-wheel-1…4` | per palette           | per palette             | Wheel slices and their ink                 |
| `--shadow-1`                                | see file              | see file                | Cards                                      |
| `--shadow-2`                                | see file              | see file                | Popovers, dialogs, toasts                  |

\* Changed from the design to pass WCAG AA; see _Inconsistencies_.

Caesar (dark red `#650000` · `#8B0000` · `#A40000` on black `#000000` · `#0F0F0F` · `#171717`,
replaced the burgundy `#6D001A` on 2026-12-08) and Stratos (purple `#AC58E9`) override bg,
surfaces, border, text, accent family and wheel colours; status colours are shared. Caesar's
surfaces and text are neutral greys; its lighter steps (`accent-fg` `#F07070` dark /
`#8B0000` light, `accent-soft`) are derived so text reaches AA.

### Colour (fixed)

| Token                 | Value     | Rule                                                         |
| --------------------- | --------- | ------------------------------------------------------------ |
| `--color-type-games`  | `#5B8DEF` | Lot-type dots and charts only; never text (2–3.4:1 on white) |
| `--color-type-movies` | `#E07A3F` | 〃                                                           |
| `--color-type-series` | `#3FB28A` | 〃                                                           |
| `--color-type-anime`  | `#C463D6` | 〃                                                           |
| `--color-type-videos` | `#D9B23C` | 〃                                                           |
| `--color-type-other`  | `#8A8F99` | 〃                                                           |

### Typography

Families: `--font-sans` = DM Sans (UI), `--font-display` = Outfit (headings, timer, stats,
anything shown on stream). Use tabular figures (`.a-num`) for every number that changes.

**Cyrillic is Onest** in both stacks (product owner, 2026-12-31): DM Sans and Outfit have no
Cyrillic glyphs. Onest comes after them in `--font-sans` and `--font-display`, and its
`unicode-range` is Cyrillic only, so Latin letters, digits and spaces stay in DM Sans and Outfit,
and a page downloads it (15 KB; 10 KB more for the extended range) only when it shows Cyrillic.
Text in another language's own name must not trigger that: the language switch uses
`--font-sans-latin`, the UI stack without Onest, unless the page is in Russian.

| Role       | Class             | Size / weight / line height               | Family  |
| ---------- | ----------------- | ----------------------------------------- | ------- |
| Timer      | `.a-text-timer`   | 92 / 500 / 1, −0.03em                     | Outfit  |
| Display    | `.a-text-display` | 44 / 500 / 1.1                            | Outfit  |
| Stat       | `.a-text-stat`    | 30 / 500 / 1.1                            | Outfit  |
| H1         | `.a-text-h1`      | 28 / 500 / 1.25                           | Outfit  |
| H2         | `.a-text-h2`      | 18 / 500 / 1.25                           | Outfit  |
| Body       | `.a-text-body`    | 14 / 400 / 1.45                           | DM Sans |
| Small      | `.a-text-small`   | 13 / 500                                  | DM Sans |
| Label      | `.a-text-label`   | 12 / 500, sentence case                   | DM Sans |
| Lot number | `.a-lot-number`   | 13 / 400, tabular, muted by its container | Outfit  |

Size scale: `--font-size-2xs` 10 · `xs` 11 · `sm` 12 · `md` 13 · `base` 14 · `lg` 15 · `xl` 16 ·
`2xl` 18 · `3xl` 20 · `4xl` 22 · `5xl` 26 · `6xl` 28 · `7xl` 30 · `8xl` 36 · `9xl` 44 · `timer` 92 ·
`hero` clamp(40px, 6vw, 88px) (login tagline, with `--line-height-hero` 1.02 and
`--letter-spacing-hero` −0.02em; the board's clamp starts at 48 px, lowered so it fits at 360 px).
Weights: 400 and 500; 600 only for rare emphasis. Hierarchy comes from size and colour, not
weight. Labels and table headers are sentence case with no added tracking (unslop pass,
2026-12-08).

### Spacing, radius, sizes

| Spacing        | `--space-0-5` 2 · `1` 4 · `1-5` 6 · `2` 8 · `2-5` 10 · `3` 12 · `3-5` 14 · `4` 16 · `5` 20 · `6` 24 · `8` 32 · `10` 40 · `12` 48 · `16` 64                                                                                                                                                                                               |
| -------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Radius         | `--radius-xs` 6 (chip, skeleton) · `sm` 10 (tooltip) · `control` 12 (inputs, rows) · `md` 14 (toast, option card) · `inner` 16 (bid card, popover) · `banner` 18 (banner, KPI) · `lg` 22 (card) · `xl` 28 (panel, modal) · `pill` 999 (status badges, type chips, avatars and thin bars only; buttons use `control`, small buttons `sm`) |
| Control height | `--control-height-xs` 24 · `sm` 32 · `md` 44 · `lg` 52                                                                                                                                                                                                                                                                                   |
| Icon size      | `--icon-size-xs` 12 · `sm` 14 · `md` 16 · `lg` 18 · `xl` 24                                                                                                                                                                                                                                                                              |
| Logo mark      | `--logo-mark-md` 30 (headers, "10b Onboarding") · `--logo-mark-lg` 36 ("10 Login" hero)                                                                                                                                                                                                                                                  |
| Focus          | 2 px solid `--focus-ring-color` (= accent-fg), offset 2 px, on `:focus-visible`                                                                                                                                                                                                                                                          |
| Layers         | `--z-raised` 1 · `sticky` 10 · `nav` 15 (the phone's bottom bar) · `dropdown` 20 · `overlay` 40 · `modal` 50 · `popover` 60 · `toast` 70 · `tooltip` 80                                                                                                                                                                                  |
| Layout         | `--layout-max-width` 1280 · `--layout-gutter` 16                                                                                                                                                                                                                                                                                         |

### Motion

| Token                                              | Value  | Use                                         |
| -------------------------------------------------- | ------ | ------------------------------------------- |
| `--duration-fast`                                  | 120 ms | Hover, colour changes, popovers             |
| `--duration-base`                                  | 200 ms | Switch, modal, toast                        |
| `--duration-slow`                                  | 320 ms | Progress bars                               |
| `--duration-shimmer`                               | 1.4 s  | Skeleton (`a-shimmer`, from the design)     |
| `--duration-flash`                                 | 1.6 s  | Live-edit ring (`a-flash`, from the design) |
| `--ease-standard` / `--ease-out` / `--ease-in-out` |        |                                             |

With `prefers-reduced-motion: reduce` the three durations become 0 and looping animations
run once.

### Breakpoints

CSS variables cannot be used in media queries, so breakpoints live in
`tokens/index.ts` (`breakpoints`): `xs` 360 (smallest supported phone) · `sm` 640 · `md` 768 ·
`lg` 1024 · `xl` 1280. Everything must work at 360, and 320 must not break.

The board (`features/auction/useBoardLayout.ts`) has three layouts. Below 900 px it is
`PhoneHeader` and `PhoneBoard`: the timer and the tabs Bids · Lots · Log stay in view, bids and lots
are low cards (`compact`), two in a row where they get 320 px each. From 900 px it has two columns
(`WideBoard`) and `BoardTopBar`, the lots one line each (`LotCards line`). From 1100 px the lots are
the table. A moderator has the same board at the same widths, on a phone with a Team tab. Both roles
use the same parts.

From 900 px (`e2e/boardDesk.spec.ts`):

- The board is one screen where the window is at least 600 px high: the lots and the bids scroll
  inside their cards, the timer never leaves, the page does not scroll. In a lower window the page
  scrolls and the right column stays (sticky). A page asks for this with the `screen` prop of
  `AppShell` or `ModerationFrame`.
- `BoardTopBar` is one line of 44 px for both roles. What has no room is behind its "⋯", the whole
  name and the counts first: Log, New auction, a moderator's Leave and Log out; below 1100 px also
  the type and End auction. What needs the owner stays in the line, in words.
- One thing leads: solid accent is for Start and the first bid's button, and for Spin wheel once the
  time is up. Add, the later bids' buttons and counts are quiet.
- An AI check is one line (score, verdict, the reason that decided) until someone opens it.

On a phone the first bid and the first lot start within 250 px (`e2e/boardPhone.spec.ts`):

- `PhoneHeader` is one line: the name with its state under it, the wheel once there are lots, and
  "⋯" with everything else, the whole name first. What needs the owner (offline, Twitch, redemptions
  to settle) takes the state's place in words, and a tap opens the page that fixes it.
- A viewer who cannot run the timer has the time in the header, which then stays in view.
- A phone on its side (up to 500 px high) has the timer and the tabs in one line.
- A bid or a lot is typed in a sheet from the bottom, with its button in the sheet's footer.
- Every dialog stands above the on-screen keyboard (`useKeyboardInset`): an iPhone lays the keyboard
  over the page without changing its height, so `dvh` and `position: fixed` do not see it.
- An ended auction has `EndedHero` (the winner's lot, points, chance, what is next) in place of the
  timer and the empty queue, on a desktop too.

## Components

All in `frontend/src/shared/ui/components/`, exported from `@/shared/ui`. Props marked **req**
are required. Every user-visible string comes in through props or slots (i18n).

| Component                     | Key props                                                                                                                                                                                         | Emits / model                                            | Notes                                                                                                                                                                                                                                                                                                                                                                                                                                                                    |
| ----------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `AButton`                     | `variant` primary·secondary·ghost·danger·danger-solid, `size` sm 32·md 44·lg 52, `loading`, `disabled`, `softDisabled`, `iconStart`, `iconEnd`, `block`, `truncate`, `href`, `type`               | `click`                                                  | `ghost` is a plain button in the text colour, never in the accent, which is a red in Caesar; `danger` always has an icon. `softDisabled` keeps focus (aria-disabled) so a tooltip can say why: use it for permission-denied actions                                                                                                                                                                                                                                      |
| `ABackLink`                   | `label` **req**, `to`, `iconOnly`                                                                                                                                                                 | `click`                                                  | "‹ All auctions" at the top of a page: 44 px, no underline. A button when it has no `to`. `iconOnly` in a header that is one line high                                                                                                                                                                                                                                                                                                                                   |
| `APageTitle`                  |                                                                                                                                                                                                   |                                                          | The page's `<h1>`: one size (H1) on every page. Slot = the title                                                                                                                                                                                                                                                                                                                                                                                                         |
| `AIconButton`                 | `icon` **req**, `label` **req**, `variant` secondary·ghost·subtle·primary·inverse, `size` sm 32·md 40·lg 44·xl 52, `pressed`, `softDisabled`                                                      | `click`                                                  | `pressed` renders aria-pressed                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `AButtonRow`                  | `stack` true·px, `fill`, `align` start·end                                                                                                                                                        |                                                          | Every row of two or more buttons. One line by default; `stack` = one line or one button per row, never in between (`stack` for two buttons, `:stack="420"` for more: one line from that width of the row). `fill` shares the width. In an `end` row (dialogs) the main button is last in the line and first in the stack                                                                                                                                                 |
| `AMenu`                       | `items` **req** `{id,label,icon,danger,disabled,checked,test}[]`, `label` **req**, `icon`, `variant`, `size`, `softDisabled`                                                                      | `select` (id)                                            | The "⋯" for the actions a row has no room for. Arrows, Home, End; `select` comes after it closed and gave focus back to its button. Slot `head`: what the row had to shorten, whole                                                                                                                                                                                                                                                                                      |
| `AInput`                      | `label` **req**, `hideLabel`, `type`, `variant` default·search, `size`, `hint`, `error`, `iconStart`, `numeric`, `disabled`, `readonly`                                                           | `v-model`                                                | Extra attributes go to the `<input>`; slots `start`, `end`; `focus()` exposed                                                                                                                                                                                                                                                                                                                                                                                            |
| `AFilePicker`                 | `label` **req**, `button` **req**, `fileName`, `disabled`                                                                                                                                         | `change`                                                 | The browser's file field in the app's looks and language. Extra attributes (`accept`) go to the `<input>`                                                                                                                                                                                                                                                                                                                                                                |
| `ATextarea`                   | `label` **req**, `rows`, `maxlength`, `showCount`, `resize`, `hint`, `error`                                                                                                                      | `v-model`                                                |                                                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `ASelect`                     | `label` **req**, `options` **req** `{value,label,disabled}[]`, `placeholder`, `hint`, `error`, `size`                                                                                             | `v-model`                                                | Native `<select>` (best keyboard and mobile support)                                                                                                                                                                                                                                                                                                                                                                                                                     |
| `AStepper`                    | `label`, `decreaseLabel`, `increaseLabel` **req**, `min`, `max`, `step`, `format`                                                                                                                 | `v-model` (number)                                       | `role="spinbutton"`: arrows, PageUp/Down, Home/End. Buttons are 44 px on touch screens                                                                                                                                                                                                                                                                                                                                                                                   |
| `ACheckbox`                   | `label` or slot, `description`, `indeterminate`, `card`, `disabled`                                                                                                                               | `v-model` (boolean)                                      | Native checkbox, drawn by us (Safari changes the shade of an `accent-color`). A plain `<input type="radio">` gets the same look from `base.css`                                                                                                                                                                                                                                                                                                                          |
| `ASwitch`                     | `label` or slot, `description`, `disabled`                                                                                                                                                        | `v-model` (boolean)                                      | `role="switch"` button                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `ASlider`                     | `label` **req**, `min`, `max`, `step`, `format`, `hideValue`                                                                                                                                      | `v-model` (number)                                       | Native range; `format` also sets aria-valuetext                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `ASegmented`                  | `options` **req**, `label` **req**, `size`, `block`, `stack` px                                                                                                                                   | `v-model`                                                | `role="radiogroup"`, roving tabindex, arrow keys skip disabled. A segment never gets narrower than its text; `stack` puts long names one per row below that width                                                                                                                                                                                                                                                                                                        |
| `ATabs`                       | `tabs` **req** `{id,label,disabled,count}[]`, `label` **req**, `activation` auto·manual                                                                                                           | `v-model`                                                | One named slot per tab id = its panel; arrows, Home, End                                                                                                                                                                                                                                                                                                                                                                                                                 |
| `ABadge`                      | `tone` neutral·accent·success·warning·danger·info, `variant` soft·solid·surface, `size` sm 22·md 24·lg 32, `icon`, `dot` solid·hollow, `dotColor`, `pulse`, `numeric`                             |                                                          | Base for pills                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `AStatusPill`                 | `status` **req** active·reconnecting·error·idle·info, `size` md·lg                                                                                                                                |                                                          | Integration / connection status                                                                                                                                                                                                                                                                                                                                                                                                                                          |
| `ASourceBadge`                | `source` **req**, `label` **req**                                                                                                                                                                 |                                                          | Dot colour per bid source (twitch, donationalerts, donatepay, manual)                                                                                                                                                                                                                                                                                                                                                                                                    |
| `AChip`                       | `type` (lot type), `dotColor`, `pressed`, `removeLabel`, `disabled`, `numeric`                                                                                                                    | `toggle`, `remove`                                       | Static unless `pressed` is set                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `AScore`                      | `score` **req**, `max` 10, `thresholds` `{review: 4, autoAdd: 7}`, `size` sm·md·lg, `label`                                                                                                       |                                                          | Bands Reject 1–3 · Review 4–6 · Auto-add 7–10; `scoreBand()` exported                                                                                                                                                                                                                                                                                                                                                                                                    |
| `ACard`                       | `as`, `variant` raised·flat·outlined, `padding` none·sm·md·lg, `radius` inner·lg·xl                                                                                                               |                                                          | Slots `header`, default, `footer`                                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `AAvatar`                     | `name` **req**, `src`, `text`, `size` xs 22·sm 28·md 36·lg 56, `tone` accent·soft·info·neutral, `ring`, `decorative`                                                                              |                                                          | Initials fallback when `src` fails; `initials()` exported                                                                                                                                                                                                                                                                                                                                                                                                                |
| `AAvatarGroup`                | `items` **req**, `label` **req**, `max`, `size`                                                                                                                                                   |                                                          | Overlapping stack with "+N"                                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `ASkeleton`                   | `shape` text·pill·circle·block, `width`, `height`                                                                                                                                                 |                                                          | aria-hidden; mark the container `aria-busy`                                                                                                                                                                                                                                                                                                                                                                                                                              |
| `AEmptyState`                 | `title` **req**, `description`, `icon`, `tone` accent·neutral, `headingLevel`, `compact`                                                                                                          |                                                          | Default slot = actions                                                                                                                                                                                                                                                                                                                                                                                                                                                   |
| `ABanner`                     | `tone` success·warning·danger·info, `icon`, `compact`                                                                                                                                             |                                                          | Slots default, `meta`, `actions`; danger is `role="alert"`, others `role="status"`                                                                                                                                                                                                                                                                                                                                                                                       |
| `AToast`                      | `message` **req**, `tone` neutral·danger·success, `actionLabel`, `dismissLabel`                                                                                                                   | `action`, `dismiss`                                      | Presentational                                                                                                                                                                                                                                                                                                                                                                                                                                                           |
| `AToastRegion` + `useToast()` | `dismissLabel`, `label`                                                                                                                                                                           | `show({message, tone, actionLabel, onAction, duration})` | Mounted once in `App.vue`; from 900 px at the lower left beside the menu (`--layout-left`), on phones at the top; max 3, pause on hover/focus, errors in an assertive region                                                                                                                                                                                                                                                                                                                                                                                    |
| `ATimer`                      | `seconds` **req**, `size` sm 30·md 44·lg 92, `paused`, `urgent`, `editable`, `label`                                                                                                              | `edit`                                                   | `formatDuration()` exported (m:ss / h:mm:ss)                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `AProgress`                   | `value` **req**, `label` **req**, `max`, `valueText`, `tone`, `size` xs 4·sm 6, `segments`                                                                                                        |                                                          | `role="progressbar"`; `segments` = step indicator                                                                                                                                                                                                                                                                                                                                                                                                                        |
| `ATable`, `ATh`, `ATr`, `ATd` | ATable: `caption`, `hideCaption`, `density`, `stickyHeader`, `minWidth`, `maxHeight` · ATh: `align`, `sort`, `width` · ATr: `highlighted`, `flash`, `selected` · ATd: `align`, `numeric`, `muted` | ATh `sort`                                               | Native table semantics; scrolls sideways below `minWidth`                                                                                                                                                                                                                                                                                                                                                                                                                |
| `AModal`                      | `title` **req**, `description`, `closeLabel`, `size` sm 440·md 640·lg 800, `placement` center·end·start, `icon`, `iconTone`, `persistent`, `initialFocus`, `to`                                         | `v-model:open`, `close`                                  | Focus moves in, Tab is trapped, Esc closes, focus returns, body scroll locked; bottom sheet under 640 px. `start`: a panel over the left of a page from 900 px that leaves the right column in use: no scrim, no lock, Tab leaves it (the event log). A form's first field has the focus (`initialFocus`) where there is a mouse. Its buttons go into the `footer` slot, as an `AButtonRow stack align="end"`: the footer stays in view while the text scrolls. A submit button there names its form with `form`                                                                                                                                                                                 |
| `APopover`                    | `label` **req**, `placement`, `width`, `cover`, `beside`, `to`                                                                                                                                    | `v-model:open`                                           | `cover`: with no room on either side the panel covers its trigger instead of scrolling (menus). `beside`: the selector of an ancestor the panel stands to the left of while there is room, so that it stays in view (a bid while its lot is chosen). Panel teleported to `to` (body) with fixed position: never clipped by scrolling or overflow-hidden ancestors; flips above / shifts to stay in the viewport, follows scroll and resize, closes when the trigger scrolls out of view. Trigger slot gets `toggle` and `triggerProps`; Esc, outside click (panel included) and Tab past either end close it and return focus |
| `ATooltip`                    | `text` or `content` slot, `placement`, `delay`, `open`, `width`                                                                                                                                   |                                                          | Default slot gets `describedBy` — bind it to the trigger's `aria-describedby`; shows on hover (delayed) and focus, Esc hides                                                                                                                                                                                                                                                                                                                                             |
| `AIcon`                       | `name` **req**, `size`, `label`, `strokeWidth`                                                                                                                                                    |                                                          | 52 icons; decorative unless `label` is given                                                                                                                                                                                                                                                                                                                                                                                                                             |
| `ASpinner`                    | `size`, `label`                                                                                                                                                                                   |                                                          | Used by `AButton loading`                                                                                                                                                                                                                                                                                                                                                                                                                                                |
| `ALogo`                       | `label` **req** (wordmark, from i18n), `size` md·lg, `tone` accent·inherit, `markOnly`                                                                                                            |                                                          | Star mark from the Login/Onboarding boards; the mark is aria-hidden                                                                                                                                                                                                                                                                                                                                                                                                      |

Tests (Vitest, `__tests__/` next to each component) cover AButton, AInput, ACheckbox, ASwitch,
ASlider, AStepper, ASegmented, ATabs, AModal, APopover, ATooltip, toasts, AScore, ATimer,
AChip, initials, useTheme, and a smoke test that the style guide renders without Vue warnings.

## Usage rules

1. Import from `@/shared/ui`; never copy a component's styles into a feature.
2. No raw colours, sizes or durations in components — use a token. If one is missing, add it to
   the token files and to this document in the same change.
3. Light and dark are both required: check new UI on `/design-system` or with the theme switch.
4. Text on a coloured fill uses its pair: `--color-on-accent` on accent, `--color-on-danger` on
   danger, `-soft` backgrounds with the matching tone colour.
5. Lot-type colours are for dots, slices and charts only.
6. Numbers that change (amounts, timer, counts, percentages) use `.a-num`; numbers shown on
   stream use the display font.
7. Every icon-only control has a `label`. Permission-denied actions stay visible and focusable
   (`softDisabled`) with a tooltip naming the missing permission, as the design shows.
8. Errors use `role="alert"` (ABanner danger, error toasts); everything else is polite.
9. Shared components contain no business logic or copy; features pass text and decide states.
10. A row of buttons is an `AButtonRow`: a button never drops to a second line by accident. What does
    not fit goes into an `AMenu` at the end of the row.
    `e2e/buttonRows.spec.ts` checks it at 320, 360 and 390 px in both languages.
11. Don't animate without a duration token; reduced motion must still work.
12. A page with one main action keeps it in a bar at the bottom on phones (`WheelBar`): `position:
   sticky` above `--shell-bar-height`, one height in every resting state, so that nothing above it
    moves. The home line's inset is in `--shell-bar-height` already. Heights that must not jump when
    Safari hides its bars use `svh`. An action that is not possible gives its place to the one that
    helps, with the reason in the line above.
13. No `aspect-ratio` on an absolutely placed box with flex content: Safari stretches it. Give it a
    width and a height.
14. Loading blocks have the places and sizes of what they stand for (`BoardSkeleton`), so nothing
    moves when the content comes.
15. A phone's header says a state only when it needs someone; "all is well" is behind "⋯". What moves
    behind "⋯" keeps a clear name there, and what a row cuts is whole in the menu's `head`.
16. A box that measures itself (`AButtonRow`, `container-type`) has no width of its own: a parent that
    fits its content must give it one.
17. From 900 px every inner page starts beside the menu (`AppShell`), where the board and the wheel
    start, and is at most `--layout-max-width` wide. A page of a few fields may be narrower, never
    centred. A public page has its header in the same box as its content.

## Inconsistencies and gaps in the design

**Changed for accessibility (WCAG AA)**

| Where                                     | Design                                 | Implemented                              | Why                                                       |
| ----------------------------------------- | -------------------------------------- | ---------------------------------------- | --------------------------------------------------------- |
| Light `--color-success`                   | `#2E7A4C`                              | `#2A7346`                                | 4.45:1 on success-soft (12 px bold pills); now 4.89:1     |
| Light `--color-text-3`                    | `#6B716D`                              | `#646A66`                                | 4.07:1 on surface-3, 4.49:1 on surface-2; now 4.52 / 4.98 |
| Input / select / stepper / switch borders | `--border` (1.35:1 light, 1.29:1 dark) | new `--color-border-strong` (≈3.2–3.5:1) | WCAG 1.4.11 non-text contrast for control boundaries      |
| Solid danger text in dark                 | `#fff` on `#F07A6D` (Event log board)  | new `--color-on-danger` = surface        | White was 2.6:1                                           |
| Disabled button border                    | dashed `--border`                      | dashed `--color-border-strong`           | Same reason as inputs                                     |

Sage and Caesar were audited (Caesar after its 2026-12-08 recolour: every text pair ≥ 4.5:1,
light `--text-3` set to `#666666`, 4.82:1 on surface-3). Stratos light `--text-3` on surface-3 is
4.31:1 (just under 4.5); left as designed for now.

**Inconsistent between the design-system board and the screens**

- _Control height_: the board draws buttons and inputs at 44 px; the screens mostly use 46 px
  (104 times) and 40/52 px. Implemented 32 / 44 / 52 (+ 40 for icon buttons).
- _Radius_: the board lists xs 6 · sm 10 (input) · md 14 (row) · lg 22 · xl 28. Every screen draws
  inputs and lot rows at 12 px and inner cards / popovers at 16, banners at 18, component cards at 24. Implemented the board's names plus `control` 12, `inner` 16, `banner` 18; 24 and 20 / 36
  were folded into `lg` 22 / `inner` / `xl`.
- _Danger button_: outlined on the board, solid with hard-coded `#fff` in the Event log and
  States boards. Both are offered (`danger`, `danger-solid`).
- _Disabled button_: board = dashed border + surface-2; Integrations dialog = surface-3 fill,
  no border. Implemented the board's version.
- _Spacing_: the 4 px scale on the board omits 6, 10 and 14, which the screens use constantly
  (gap 6 ×90, 10 ×66, 14 ×23). Added `--space-1-5`, `--space-2-5`, `--space-3-5`. Screens also
  use 5, 18 and 22 px; not tokenised.
- _Segmented control_: the board marks it up as `aria-pressed` buttons, Settings as a
  radiogroup. Implemented the radiogroup (one selection from a set).
- _Font sizes_: the screens use 17 sizes (10–46 px plus 92 and a 48–88 px clamp on the winner
  reveal); the type card defines 8 roles. The scale keeps the common ones; 17, 19, 32, 34, 40,
  46 and the clamp are not tokens.
- _Section headings_ in screens are 16, 18, 20 and 22 px / 600 rather than the H2 18 px role.
- _Twitch source dot_ uses `--accent-2` (green in Sage), not a Twitch colour; per-source colours
  are not defined for the other integrations in SPEC (StreamElements, Streamlabs, Kick, Ko-fi…).
- _Wheel colours_ are defined per palette but not per mode, unlike everything else.

**Missing from the design (decided here, review welcome)**

- No transitions or durations at all, apart from the shimmer and flash keyframes: the motion
  scale is ours.
- No breakpoints or media queries; layouts rely on flex-wrap. Breakpoints are ours.
- No z-index scale, no focus ring token (the board uses `outline: 2px solid --accent-fg`, kept),
  no hover or pressed states for any control, no textarea, select or checkbox styling beyond
  native `accent-color`, no avatar images, no sort indicator in tables, no toast placement or
  timing, no skeleton for cards other than lots and bids.
- No Cyrillic in DM Sans and Outfit, and the product ships a Russian UI (SPEC _Market_): Onest
  fills in, see _Typography_.
- Outfit's latin-ext subset was not bundled (the file links it from fonts.gstatic.com), so
  Outfit covers only basic Latin; other Latin letters fall back to DM Sans.

## Open questions

1. **Control height 44 vs 46.** Confirm 44 (board) as the standard.
2. **Custom streamer themes.** The board describes deriving soft, fg and on-accent from a
   picked accent and base (soft = accent at 14 % on surface; fg nudged to 4.5:1; on-accent
   black or white). Not in v1: after launch, as a Pro feature (product owner, 2026-12-31). The
   derivation rules are settled then.
3. **AI score thresholds.** Implemented as props defaulting to 4 / 7 from the rules editor;
   confirm they are per auction type as the editor implies.
4. **Caesar / Stratos AA.** Darken their light `--text-3` slightly, as was done for Sage?
