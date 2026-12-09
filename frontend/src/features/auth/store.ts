import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { ApiError, api, isUnauthorized } from '@/shared/api/http'
import { onRealtimeUnauthorized, peekRealtimeClient, setRealtimeUserId } from '@/shared/api/ws'
import type { ClaimHandleRequest, Me } from '@/shared/api/generated/dto'
import { sanitizeReturnTo } from '@/shared/lib/returnTo'

export type AuthStatus = 'idle' | 'loading' | 'authenticated' | 'anonymous'

export const loginPath = '/api/v1/auth/twitch/login'

/** Full-page navigation; replaced in tests. */
export const browser = {
  assign(url: string): void {
    window.location.assign(url)
  },
}

export const useAuthStore = defineStore('auth', () => {
  const me = ref<Me | null>(null)
  const status = ref<AuthStatus>('idle')
  /** Why the last `fetchMe` failed for a reason other than "not logged in" (e.g. offline). */
  const loadError = shallowRef<ApiError | null>(null)
  let pending: Promise<Me | null> | null = null
  /** Bumped when the state changes for a reason newer than any `GET /me` in flight. */
  let epoch = 0

  const isAuthenticated = computed(() => status.value === 'authenticated')
  const hasHandle = computed(() => Boolean(me.value?.streamer))

  function setAnonymous(): void {
    me.value = null
    status.value = 'anonymous'
    loadError.value = null
  }

  /** A `GET /me` still in flight answers for an older state: it must not overwrite this one. */
  function invalidatePending(): void {
    epoch += 1
    pending = null
  }

  // Since M4 `auction` and `settings` messages carry streamerId: the realtime client tells the
  // user's own from those of a streamer they moderate by the signed-in user's id.
  watch(() => me.value?.user?.id, setRealtimeUserId, { immediate: true, flush: 'sync' })

  // The realtime connection found the session gone (4401, or 401 behind a failed upgrade).
  onScopeDispose(
    onRealtimeUnauthorized(() => {
      invalidatePending()
      setAnonymous()
    }),
  )

  /**
   * Loads the logged-in user. Concurrent calls share one request. Resolves with `null` when
   * not logged in (401); rejects with `ApiError` on other failures, leaving the previous state.
   * A signed-in user stays signed in (`isAuthenticated`) while the request runs. An answer that
   * arrives after `logout()` or `claimHandle()` changed the state is ignored.
   */
  function fetchMe(): Promise<Me | null> {
    if (pending) return pending
    const previous = status.value
    const current = epoch
    if (previous !== 'authenticated') status.value = 'loading'
    const request: Promise<Me | null> = api
      .get<Me>('/api/v1/me')
      .then(
        (result) => {
          if (current !== epoch) return me.value
          me.value = result
          status.value = 'authenticated'
          loadError.value = null
          return result
        },
        (error: unknown) => {
          if (isUnauthorized(error)) {
            if (current === epoch) setAnonymous()
            return null
          }
          if (current === epoch) {
            status.value = previous
            loadError.value = error instanceof ApiError ? error : null
          }
          throw error
        },
      )
      .finally(() => {
        if (pending === request) pending = null
      })
    pending = request
    return request
  }

  /** Loads the user once; later calls reuse the known state. */
  async function ensureLoaded(): Promise<void> {
    if (status.value === 'authenticated' || status.value === 'anonymous') return
    await fetchMe()
  }

  /** Leaves the app for Twitch; the backend sends the browser back to `returnTo`. */
  function login(returnTo: unknown = '/'): void {
    const target = sanitizeReturnTo(returnTo)
    browser.assign(`${loginPath}?returnTo=${encodeURIComponent(target)}`)
  }

  async function endSession(path: string): Promise<void> {
    try {
      await api.post<void>(path, {})
    } catch (error) {
      // Already logged out on the server: the outcome the user wanted.
      if (!isUnauthorized(error)) throw error
    }
    invalidatePending()
    setAnonymous()
    // Only if something created it: closing must not instantiate the client.
    peekRealtimeClient()?.close()
  }

  /** Ends this session. */
  function logout(): Promise<void> {
    return endSession('/api/v1/auth/logout')
  }

  /** Ends every session of this account on every device. */
  function logoutAll(): Promise<void> {
    return endSession('/api/v1/auth/logout-all')
  }

  /** Claims the public handle; rejects with `ApiError` (handle_invalid, handle_taken, …). */
  async function claimHandle(handle: string): Promise<Me> {
    const body: ClaimHandleRequest = { handle }
    const current = epoch
    try {
      const result = await api.post<Me>('/api/v1/me/handle', body)
      // Logged out (or the session ended) while this was out: do not sign back in.
      if (current !== epoch) return result
      invalidatePending()
      me.value = result
      status.value = 'authenticated'
      loadError.value = null
      return result
    } catch (error) {
      if (isUnauthorized(error) && current === epoch) {
        invalidatePending()
        setAnonymous()
      }
      throw error
    }
  }

  return {
    me,
    status,
    loadError,
    isAuthenticated,
    hasHandle,
    fetchMe,
    ensureLoaded,
    login,
    logout,
    logoutAll,
    claimHandle,
  }
})
