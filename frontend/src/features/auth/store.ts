import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { ApiError, api, isApiError } from '@/shared/api/http'
import type { ClaimHandleRequest, Me } from '@/shared/api/generated/dto'
import { sanitizeReturnTo } from '@/shared/lib/returnTo'

export type AuthStatus = 'idle' | 'loading' | 'authenticated' | 'anonymous'

/** Not logged in (or no longer): the API answered 401. */
const isUnauthorized = (error: unknown) => isApiError(error) && error.status === 401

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

  const isAuthenticated = computed(() => status.value === 'authenticated')
  const hasHandle = computed(() => Boolean(me.value?.streamer))

  function setAnonymous(): void {
    me.value = null
    status.value = 'anonymous'
  }

  /**
   * Loads the logged-in user. Concurrent calls share one request. Resolves with `null` when
   * not logged in (401); rejects with `ApiError` on other failures, leaving the previous state.
   */
  function fetchMe(): Promise<Me | null> {
    if (pending) return pending
    const previous = status.value
    status.value = 'loading'
    pending = api
      .get<Me>('/api/v1/me')
      .then(
        (result) => {
          me.value = result
          status.value = 'authenticated'
          loadError.value = null
          return result
        },
        (error: unknown) => {
          if (isUnauthorized(error)) {
            setAnonymous()
            loadError.value = null
            return null
          }
          status.value = previous
          loadError.value = error instanceof ApiError ? error : null
          throw error
        },
      )
      .finally(() => {
        pending = null
      })
    return pending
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
    setAnonymous()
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
    try {
      const result = await api.post<Me>('/api/v1/me/handle', body)
      me.value = result
      status.value = 'authenticated'
      return result
    } catch (error) {
      if (isUnauthorized(error)) setAnonymous()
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
