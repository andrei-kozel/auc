import type { RouteLocationNormalized, RouteLocationRaw, Router } from 'vue-router'
import { sanitizeReturnTo } from '@/shared/lib/returnTo'
import { useAuthStore } from '@/features/auth/store'

declare module 'vue-router' {
  interface RouteMeta {
    /** Signed-in users only; others go to /login?returnTo=… */
    requiresAuth?: boolean
    /** Signed-in users with a handle; implies requiresAuth. Others pick a handle first. */
    requiresStreamer?: boolean
    /** Signed-out users only (the login page); signed-in users go to returnTo or /. */
    guestOnly?: boolean
    /** The handle picker: signed-in users without a handle only. */
    onboarding?: boolean
  }
}

export const loginRoute = '/login'
export const onboardingRoute = '/onboarding/handle'

type AuthStore = ReturnType<typeof useAuthStore>

/** Where to go after login or onboarding; never back to the login page itself. */
function afterAuth(returnTo: unknown): string {
  const target = sanitizeReturnTo(returnTo)
  return target === loginRoute || target.startsWith(`${loginRoute}?`) ? '/' : target
}

/**
 * Decides where a navigation may go. Loads the user once (shared request) the first time a
 * route needs to know. If the API cannot be reached, protected routes go to the login page,
 * which explains and offers a retry.
 */
export async function authGuard(
  to: RouteLocationNormalized,
  auth: AuthStore,
): Promise<true | RouteLocationRaw> {
  const meta = to.matched.reduce<RouteLocationNormalized['meta']>(
    (all, record) => ({ ...all, ...record.meta }),
    {},
  )
  const needsStreamer = Boolean(meta.requiresStreamer)
  const needsAuth = needsStreamer || Boolean(meta.requiresAuth) || Boolean(meta.onboarding)
  if (!needsAuth && !meta.guestOnly) return true

  // The API just failed (offline, 503): the login page shows that and offers a retry, so
  // do not ask again on the way there.
  if (meta.guestOnly && auth.loadError !== null) {
    return auth.isAuthenticated ? afterAuth(to.query.returnTo) : true
  }

  try {
    await auth.ensureLoaded()
  } catch {
    // Unknown session state (offline, 503): only the login page can help.
    return needsAuth ? { path: loginRoute, query: { returnTo: to.fullPath } } : true
  }

  if (meta.guestOnly) {
    return auth.isAuthenticated ? afterAuth(to.query.returnTo) : true
  }
  if (!auth.isAuthenticated) {
    return { path: loginRoute, query: { returnTo: to.fullPath } }
  }
  if (meta.onboarding && auth.hasHandle) {
    return afterAuth(to.query.returnTo)
  }
  if (needsStreamer && !auth.hasHandle) {
    return { path: onboardingRoute, query: { returnTo: to.fullPath } }
  }
  return true
}

export function installAuthGuards(router: Router, getAuth: () => AuthStore = useAuthStore): void {
  router.beforeEach((to) => authGuard(to, getAuth()))
}
