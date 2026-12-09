# M4-01 invites (PR 4): design

Date: 2026-12-09 · Story: `ROADMAP.md` M4-01 (invite half) · Binding design:
[`docs/architecture/m4-design.md`](../../architecture/m4-design.md) §2.2, §6.2, §7, §8, §9 step 4.

This note records only what PR 4 builds and the calls made where m4-design leaves the order of
work open. Everything m4-design fixes (routes, DTOs, error codes, token in the URL fragment,
the accept transaction, limits) is taken as written and not repeated here.

## Intent

A streamer can create a single-use invite link valid for 24 hours, send it to someone, and that
person becomes their moderator by opening it, logging in with Twitch and accepting. The streamer
sees open invites and can revoke them. This is the first half of M4-01; the Twitch import
(m4-design step 6) is a separate PR.

## Goals

- Real handlers for `GET /moderators`, `POST /moderators/invites`,
  `DELETE /moderators/invites/{id}`, `POST /invites/preview`, `POST /invites/accept`.
- Daily cleanup job `moderators.cleanup` (River periodic), calling the existing `Store.Cleanup`.
- Frontend: public `/invite` page and a `#moderators` section in Settings with the invite dialog,
  open invites with Revoke, and the current moderators listed read-only.

## Non-goals (later PRs of m4-design §9)

- Editing or removing moderators, `/moderating`, leaving (step 5).
- Twitch import and `ActivatePending` on login (step 6).
- A moderator acting on an auction: needs the engine's grant resolution (step 3, not merged).
- Moderator view `/mod/:handle` (step 13).

## Anti-goals

- The token appears in a log line, a URL path or query, a `Referer`, or the login `returnTo`.
- Preview or accept answers differ for unknown, used, revoked and expired tokens.
- A refused accept (own invite, already a moderator, limit) uses up the invite.

## Approaches

1. **One PR per m4-design step, invites first (picked by the product owner, 2026-12-09).**
   Backend and frontend of invites together, so the PR can be tried end to end in a browser.
2. All of M4-01 (invites + import) in one PR: bigger review, and the import's OAuth flow would
   hold back the simpler invite flow.
3. Backend first, frontend in a follow-up: smaller PRs, but nothing to try until both land.

## Calls made for this PR (the builder's, not the product owner's)

1. **Where the handlers live.** `internal/moderators/handlers.go`, a `Handler` implementing
   `httpapi.ModeratorHandlers`, as `internal/integrations` does. Methods of later steps keep
   answering 501 `not_implemented` (navigations: redirect to `/login` without a user, as the stub).
2. **`GET /moderators` lands now**, read-only, because the section needs the open invites.
3. **Engine hook.** The handler takes a small `Notifier` with `GrantsChanged(streamerID)`; the
   app passes a no-op until step 3 adds the engine method. After a successful accept the handler
   calls it and sends `access{streamerId, role:"moderator", permissions, preset}` to the new
   moderator. The `team` message waits for step 5 (it needs the team list).
4. **Rate limits** (security.md): preview and accept 10/min per IP and per user, in-memory
   `httpx.KeyLimiter` per instance, 429 with `Retry-After`. Create relies on the store's limits
   (10 open → 409 `limit` `invites`; 20/day → 429).
5. **Invite dialog chooses a preset only** and shows that preset's permissions read-only.
   Per-permission toggles arrive with `PermissionEditor` (step 5). The API already accepts
   `custom`.
6. **After accepting**, `/invite` shows a success state naming the streamer and the preset, since
   `/mod/:handle` does not exist yet; step 13 changes it to a redirect.
7. **UI** follows the "5 · Moderators & permissions" board in `docs/ui/`, built by the frontend
   agent; en + ru strings under `moderators.*` and `invite.*`.

## Tests

- Handler tests on Postgres: each route's success and every error code in m4-design §7.1,
  look-alike 404s, `Referrer-Policy`/`Cache-Control` on `/invites/*`, 429 after 10 previews.
- App e2e: streamer creates → second user previews → accepts → appears in `GET /moderators`;
  the token never appears in captured logs.
- Frontend unit: `/invite` strips the hash and stores the token before any redirect; logged-out
  path goes to `/login?returnTo=/invite` without the token; preview, accept and error states;
  section lists, creates (link shown once, copy), revokes.
- QA in a browser with two fake-login accounts (m4-design §10.3, invite rows).
