/**
 * The invite token lives in the URL fragment (`/invite#t=<token>`) so it never reaches a server.
 * `captureInviteToken` moves it to sessionStorage and strips the fragment from the address bar;
 * `main.ts` calls it before the router's first navigation, so no guard, login `returnTo` or
 * history entry ever sees it.
 */
const storageKey = 'auc.invite'
const invitePath = '/invite'

export function captureInviteToken(loc: Location = window.location): void {
  if (loc.pathname !== invitePath) return
  if (loc.hash === '') return
  const token = new URLSearchParams(loc.hash.slice(1)).get('t')
  if (token) {
    try {
      sessionStorage.setItem(storageKey, token)
    } catch {
      /* storage unavailable: the page then shows the link as invalid */
    }
  }
  window.history.replaceState(window.history.state, '', loc.pathname + loc.search)
}

export function readInviteToken(): string | null {
  try {
    return sessionStorage.getItem(storageKey) || null
  } catch {
    return null
  }
}

export function clearInviteToken(): void {
  try {
    sessionStorage.removeItem(storageKey)
  } catch {
    /* nothing to clear */
  }
}
