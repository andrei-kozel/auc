# M4-01 Twitch moderator import (step 6): design

Date: 2026-12-09 · Story: `ROADMAP.md` M4-01 · Binding design:
[`docs/architecture/m4-design.md`](../../architecture/m4-design.md) §2.3, §7.1 (import routes),
§8 row M4-01, §10 import tests, PD-7 – PD-10, PD-12.

This note records what step 6 builds and the calls made where m4-design leaves something open.
Routes, flow, error codes and limits are taken from m4-design §2.3 as written.

## Intent

A streamer's Twitch channel already has moderators. One click in Settings brings them over:
people who already use auc become moderators at once (as Helper, PD-7); the rest are remembered by
Twitch id and become moderators the first time they log in with that Twitch account. The Twitch
token is used once and revoked (PD-10). Re-importing adds new people and never removes anyone.

## What exists already

The store side is done (step 2): `Store.Import` (one transaction, limit, skips, pending rows with
cleaned names and 30-day expiry, `Activated` user ids, `NotModerators` grant ids),
`Store.ActivatePending`, and the cleanup job that drops expired pending rows. Step 6 is the
OAuth flow, the Helix call, the fake, the login hook and the Settings UI.

## Goals

Backend:
- `GET /api/v1/moderators/twitch/import?returnTo=` and `GET /api/v1/moderators/twitch/callback`
  as §2.3 steps 1–6: sealed state cookie `__Host-auc_modimport` (dev `auc_modimport`), AAD
  `"auc/modimport-state/v1:" + userID`, 10 min, PKCE when `TWITCH_PKCE`, scope `moderation:read`
  only, `force_verify=true`; callback checks state and session first, exchanges the code,
  validates, requires one of the streamer's Twitch logins (`wrong_account`) and the scope
  (`missing_scopes`), pages Get Moderators (`first=100`, at most 1,000, 10 s budget), revokes the
  token (best effort), calls `Store.Import`, then 303 to
  `returnTo?imported=&pending=&skipped=[&limited=][&truncated=1][&gone=]` or `?import_error=`
  (`cancelled`, `wrong_account`, `missing_scopes`, `twitch_unavailable`, plus `expired`/`failed`
  for a bad state as M3 does). Never logs the code, token or query string.
- After an import: `GrantsChanged(streamer)` and an `access` message to each newly active user.
- Activation on login: `auth.Handler` gains an `OnLogin(ctx, userID, provider, subject)` hook
  (auth cannot import moderators); the app wires it to `ActivatePending`, then
  `GrantsChanged` and `access` for every streamer activated. Errors are logged and never block
  the login.
- `twitch`: `GetModerators` (paged), scope constant `moderation:read`. The fake Twitch serves
  `/helix/moderation/moderators` (per-channel list, cursor paging, 401 for a missing scope or a
  mismatched broadcaster, no Affiliate requirement) and gets a knob to set a channel's
  moderators (also in `cmd/devtwitch` for QA).
- Metric `auc_moderator_imports_total{result}`.
- `.env.example` lists the third Twitch redirect URL.

Frontend:
- Settings → Moderators: "Import from Twitch" (a top-level link to the start route, as M3's
  connect button), with a line saying imported moderators start as Helper.
- A toast from the result query (`imported`/`pending`/`skipped`/`truncated`/`gone`, or
  `import_error`), then the params are stripped, as M3's `useIntegrationsApp` does; the list
  reloads.
- i18n en + ru.

## Non-goals

- The moderator's one-time "you were added" notice and Leave button (PD-8): step 13, with `/mod`.
- Continuous sync with Twitch (PD-10).
- Showing *which* moderators are no longer Twitch moderators (see below).

## Calls made here

- **Login hook, not an import.** `auth` gets a callback field like its existing `OnSessionEnd`;
  the app closure does the store call and the notifications. This keeps auth free of moderators.
- **Access message after activation.** `ActivatePending` returns streamer ids only; the hook
  reads the new grant (preset and permissions) through a small store lookup before sending
  `access`, because a pending row may have been edited by the streamer meanwhile.
- **"No longer a Twitch moderator" (PD-10).** The result carries a count, `gone=<n>`, and the
  toast says how many moderators are no longer moderators on Twitch and that they were kept. A
  per-row marker would need a stored flag; left for later.
- **Reuse the M3 Twitch client** (`integrations.Service.Client()`); copy the connect flow's
  unexported pieces (cookie name, state read, login check, redirect) into `moderators` rather
  than refactor M3's package in this step.
- **Rate limit** the start route per user (5/min, like M3's connect); over it → `import_error`
  `rate_limited`.

## Approaches considered

1. **Separate one-shot consent, token revoked (m4-design, chosen).** Works for every streamer,
   stores nothing.
2. **Reuse the M3 channel-points connection.** Rejected in m4-design: it only exists for
   Affiliate/Partner channels.
3. **Keep a token and sync continuously.** Rejected by PD-10.
