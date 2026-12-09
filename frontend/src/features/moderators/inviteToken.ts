import { readonly, ref } from 'vue'
import type { Router } from 'vue-router'

/**
 * The invite token lives in the URL fragment (`/invite#t=<token>`) so it never reaches a server.
 * It is moved to sessionStorage and the fragment is stripped before any guard, login `returnTo`
 * or history entry sees it, in two places:
 * - `captureInviteToken`, called by `router/index.ts` right before `createWebHistory()`, for the
 *   link that loads the app;
 * - `installInviteTokenGuard`, the router's first guard, for a link that arrives while the app
 *   runs (a second link pasted into a tab already on /invite changes only the fragment, so the
 *   page does not reload).
 */
const storageKey = 'auc.invite'
const invitePath = '/invite'

const arrivals = ref(0)
/** Counts tokens taken from a link, so an open invite page knows to load the new one. */
export const inviteTokenArrivals = readonly(arrivals)

function tokenFromHash(hash: string): string | null {
  return new URLSearchParams(hash.replace(/^#/, '')).get('t') || null
}

function storeInviteToken(token: string): void {
  try {
    sessionStorage.setItem(storageKey, token)
  } catch {
    /* storage unavailable: the page then shows the link as invalid */
  }
  arrivals.value++
}

export function captureInviteToken(loc: Location = window.location): void {
  if (loc.pathname !== invitePath) return
  if (loc.hash === '') return
  const token = tokenFromHash(loc.hash)
  if (token) storeInviteToken(token)
  window.history.replaceState(window.history.state, '', loc.pathname + loc.search)
}

/**
 * Install before every other guard: a redirect stops the navigation, so later guards never see
 * the token. The redirect replaces the history entry, which also clears the token vue-router has
 * already written into `history.state` for a fragment-only change.
 */
export function installInviteTokenGuard(router: Router): void {
  router.beforeEach((to) => {
    if (to.path !== invitePath || to.hash === '') return true
    const token = tokenFromHash(to.hash)
    if (token) storeInviteToken(token)
    return { path: invitePath, query: to.query, replace: true }
  })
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
