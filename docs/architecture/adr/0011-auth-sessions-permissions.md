# ADR-0011: Twitch OIDC login (more providers later), no emails, server-side sessions, single-use moderator invites, permissions enforced inside the auction actor

Status: accepted · Date: 2026-11-17 · **Revised 2026-11-17** (see note at the end)

## Context

Streamers and moderators log in with Twitch at launch (SPEC); Kick and VK ID logins come later and
one account may link several logins. We store **no email addresses**. Permissions are granular
(place bids, edit lots, split, delete, change amounts, review AI, timer, pick winner, refunds, view
amounts, undo others) and revocation must take effect immediately. Moderators join through a
single-use invite link valid 24 hours, or by "import Twitch channel moderators". Plans limit the
number of moderators (Free 1, Pro unlimited; ADR-0012). Public pages need no login. There is also an
internal admin role (`security.md` §Admin area). The browser talks to our API over REST and
WebSocket on the same site.

## Decision

- **Identity model:** `users(id, created_at, role)` is our account; `user_logins(user_id, provider,
  provider_user_id, display_name, linked_at)` with unique `(provider, provider_user_id)`. Launch has
  one provider (`twitch`); adding Kick/VK ID is a new row type, not a schema change. Linking a
  second login requires being logged in to the account *and* completing the second provider's
  OAuth in the same session (never by matching names). Unlinking the last login is refused.
- **Login:** OAuth 2.0 authorization code + PKCE with Twitch's OIDC endpoint
  (`golang.org/x/oauth2`); `state` and `nonce` bound to a short-lived pre-login cookie. Login scopes
  are minimal: `openid` only — **no `user:read:email` and no `email` claim**; if a provider returns
  an email anyway it is dropped before persistence (test asserts no column or log line receives
  it). Integration scopes (channel points, moderator list) are requested separately when the
  streamer connects Twitch as a payment source (incremental consent).
- **Signup:** the first login creates the user and asks the streamer for a **unique public handle**
  (`streamers.handle`, `[a-z0-9_]{3,25}`, unique on `lower(handle)`, reserved list: `admin`, `api`,
  `live`, `login`, `static`, `www`, …; the Twitch login name is the default suggestion). Handle
  changes: once every 90 days; the old handle redirects and stays reserved for 90 days (decided
  2026-12-31, M8-10).
- **Sessions:** opaque 256-bit random token in a cookie `__Host-auc_session` (`Secure`,
  `HttpOnly`, `SameSite=Lax`, `Path=/`); stored as SHA-256 hash in `sessions` with user, created,
  last seen and a coarse UA summary — **no IP address** (IPs are only kept in memory for rate
  limiting and in 14-day logs, ADR-0013); 30-day sliding expiry, revocable ("log out everywhere").
  No JWTs in the browser (cannot be revoked immediately; no need for stateless auth at our scale).
- **CSRF:** `SameSite=Lax` + state-changing endpoints accept only `application/json` and require
  the `Origin` header to match `ALLOWED_ORIGINS`; WebSocket upgrade checks `Origin` too (cookies are
  sent on cross-site WS handshakes, so this check is mandatory).
- **Moderator invites:** `moderator_invites(id, streamer_id, token_hash, preset, permissions,
  created_by, expires_at = now()+24h, used_at, used_by)`. The streamer creates an invite and gets
  `https://{domain}/invite/{token}` (token 256-bit random, only its SHA-256 stored). Acceptance =
  log in, then one statement `UPDATE moderator_invites SET used_at=now(), used_by=$user WHERE
  token_hash=$1 AND used_at IS NULL AND expires_at > now() RETURNING ...` in the same transaction
  that inserts the grant **and re-checks the plan's moderator limit** (Free: 1) with the streamer
  row locked (`SELECT ... FOR UPDATE`), so two invites accepted at once cannot exceed the limit.
  Streamers can revoke unused invites; invite pages are `noindex`, the token is never logged
  (path redaction in the access log) and the page sets `Referrer-Policy: no-referrer`.
- **Import Twitch channel moderators:** with the streamer's `moderation:read` grant, list channel
  moderators and create **pending grants keyed by Twitch user id**; a grant activates when that
  Twitch user first logs in. The plan limit applies at activation in the same locked transaction.
- **Permissions:** `moderator_grants(streamer_id, user_id, preset, permissions bitset, version,
  active)`. The auction actor holds the grants of its streamer (loaded on activation, refreshed on a
  `GrantsChanged` notification) and checks **every command** against them — handlers do not decide.
  Revocation increments `version`, notifies the actor, which rejects further commands and tells the
  gateway to close that user's sockets with 4403. Managing moderators is streamer-only and not
  grantable. On downgrade to Free, grants beyond the limit become `active=false` (which one stays
  is the streamer's choice, else the longest-serving moderator; decided 2026-12-31, M9-07).
- **Admin role:** `users.role = 'admin'` is set only by a CLI command on the server (never through
  the API); admin endpoints live under a separate hostname and route group (`security.md`).
- **Data visibility:** DTO selection by permission (public / moderator / *View amounts*), enforced
  in one place (`httpapi/dto`), unit-tested per field.
- **Service-to-service:** internal forwarding endpoints require a shared secret header and listen
  only on the private interface; webhooks are authenticated by provider signatures.
- **Public API tokens** (after launch, Pro only; decided 2026-12-31): separate hashed tokens with scopes and their own rate tier.

## Alternatives considered

- **JWT access + refresh tokens in the SPA**: stateless, but revocation lag and XSS exposure of
  tokens in JS storage.
- **Permission checks in HTTP handlers**: duplicated across REST and WS and racy with revocation;
  the actor is the single serialisation point anyway.
- **Invite by Twitch nickname** (previous M4-01 wording): the streamer types a name, we resolve it
  to a Twitch user id. Workable, but a typo grants a stranger; a link the streamer hands over in
  their own channel is harder to misdirect. Kept as the import path only (ids come from Twitch).
- **Reusable invite links / no expiry**: convenient, but a leaked link in a public chat grants
  access to anyone; single-use + 24 h bounds the damage.
- **Email + password or magic-link login**: would require storing emails; rejected by the
  no-email rule. Consequence: no account recovery outside the OAuth providers.
- **Third-party auth (Auth0, Clerk)**: unnecessary — few IdPs and a sessions table.

## Consequences

- One DB lookup per request for the session (cached in process for 30 s, invalidated on logout).
- Moderator revocation is effective within one command round-trip.
- Twitch outage blocks new logins but not existing sessions.
- **No email ⇒ no direct channel to users.** Trial-ending and billing mails come from Paddle (which
  holds the buyer's email as merchant of record, ADR-0012); product notices are in-app banners. A
  user who loses their Twitch account loses access until a second login is linked — support must
  handle this manually through the admin area.
- Adding Kick / VK ID login later needs only an OAuth adapter per provider plus the linking UI.

## Revised 2026-11-17

Was: Twitch OIDC with "user identity" scopes, sessions storing an IP/UA summary, moderators added
by name. Changed because the owner settled: Twitch only at launch, Kick and VK ID later, several
logins per account later; no emails stored; moderators join by a single-use 24 h invite link or by
importing Twitch channel moderators; plan limits on moderators enforced server-side; public handle
chosen at signup; an internal admin role.

## Revised 2026-12-08 (M4)

Made concrete for M4 ([`m4-design.md`](../m4-design.md) §2, §3, §6; product decisions 2026-12-08):

- **Invite URL:** `https://{domain}/invite#t={token}` — the token is in the fragment, which browsers
  never send, so it reaches no access log, no Cloudflare log and no `Referer`. The SPA keeps it in
  `sessionStorage` across the login redirect and strips it from the address bar. Preview and
  accept are `POST /api/v1/invites/preview|accept {token}`; unknown, used, revoked and expired
  tokens get the same 404. At most 10 open invites per streamer. Accepting when already a
  moderator is refused and leaves the invite unused. (Was: `/invite/{token}` in the path.)
- **Import:** a separate one-shot consent asking only for `moderation:read`; Helix Get Moderators
  is paged, then the token is **revoked and nothing is stored** (the channel-points connection is
  not reused: it exists only for Affiliate/Partner channels). Known users get an active grant at
  once; others a pending grant keyed by Twitch id (with the Twitch display name), which activates
  on their next login and is deleted after 30 days unused. Default preset Helper. Re-import only
  adds.
- **Grants:** `moderator_grants(id, streamer_id, user_id NULL while pending, twitch_user_id,
  pending_name, source, preset, permissions, status pending|active, version, …)`; removal deletes
  the row. The plan limit counts active grants only; until billing (M9) it comes from config
  `MAX_MODERATORS` (0 = unlimited). `suspended` for downgrades is M9's.
- **Revocation** ends only the affected subscriptions (`error{auctionId, code:"forbidden"}`) and
  sends the user an `access` message; it no longer closes every socket of the user with 4403,
  because the same user may be a streamer or moderate others. `CloseUser` stays for "log out
  everywhere". The actor resolves the acting user's permissions per batch from the grants it
  holds and reloads them on every change, so revocation still applies to the next command.
- **New permission *Roll back*** (bit 13, Co-host only by default). Any removal of paid bids, with
  or without refund, needs *Refunds* (was: *Refunds* only for a refund).
- **Data visibility:** two privileged audiences — `full` (streamer, *View amounts*) and `masked`
  (no per-bid amounts) — for snapshots, live frames and the event log.

## Revised 2026-12-09 (M5)

Made concrete for the admin area ([`m5-design.md`](../m5-design.md) §7; the access path is
PD5-19, pending the product owner):

- **Admin sessions** are `sessions` rows with `kind = 'admin'`, created only by a login on the admin
  host (`ADMIN_BASE_URL`) by a user who already has `role = 'admin'`; cookie `__Host-auc_admin`,
  **8 h absolute** (never extended), not accepted on the app host (and app cookies not on the admin
  host). Erasure, access export, block and unblock need a login within the last 10 minutes. When
  `CF_ACCESS_TEAM_DOMAIN`/`CF_ACCESS_AUD` are set, admin requests must also carry a valid Cloudflare
  Access JWT.
- The CLI gains `api admin revoke`; both CLI commands write an `admin_audit` row.
- **Blocked users** (`users.blocked_at`): sessions deleted and not resolvable, sockets closed,
  login refused; a blocked streamer's auction actor stops and refuses access (`blocked`).
- Moderators with *View amounts* read the streamer's dashboard (SPEC); viewer profiles stay
  streamer-only.
