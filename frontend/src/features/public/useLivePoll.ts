import { onBeforeUnmount, ref, shallowRef, watch, type Ref } from 'vue'
import type { PublicLive } from '@/shared/api/generated/dto'
import { publicApi, publicFetch } from './api'
import { publicFailure, type PublicFailure } from './errors'

/** Poll intervals (ms), m5-design §9.3. Replaced in tests. */
export const livePollTiming = {
  visible: 2_000,
  hidden: 15_000,
  backoff: 10_000,
  /** A tab hidden this long stops polling until it is shown again. */
  stopAfterHidden: 10 * 60_000,
}

/**
 * Polls `GET /api/public/s/{handle}/live` (m5-design §9.3): `If-None-Match` with the last ETag
 * (304 keeps the snapshot), every 2 s while the tab is visible and 15 s while hidden, 10 s after
 * a 429/5xx/network error, stopped after 10 min hidden and resumed when the tab shows again.
 * `serverOffsetMs` is server now − local now, from `serverTimeMs + Age` (a cached snapshot is up
 * to a second old, so the timer would otherwise run ahead).
 */
export function useLivePoll(handle: Ref<string>) {
  const data = shallowRef<PublicLive | null>(null)
  const failure = ref<PublicFailure | null>(null)
  /** The last request failed transiently; the previous snapshot (if any) stays on screen. */
  const stale = ref(false)
  const serverOffsetMs = ref(0)

  let etag: string | null = null
  let timer: ReturnType<typeof setTimeout> | undefined
  let request: AbortController | undefined
  let hiddenSince: number | null = document.hidden ? Date.now() : null
  let stopped = false
  let disposed = false

  function schedule(ms: number) {
    clearTimeout(timer)
    timer = setTimeout(() => void poll(), ms)
  }

  function nextDelay(): number | null {
    if (hiddenSince === null) return livePollTiming.visible
    if (Date.now() - hiddenSince >= livePollTiming.stopAfterHidden) return null
    return livePollTiming.hidden
  }

  async function poll() {
    if (disposed) return
    clearTimeout(timer)
    timer = undefined
    request?.abort()
    const mine = new AbortController()
    request = mine
    const sentAt = Date.now()
    let delay: number | null
    try {
      const response = await publicFetch<PublicLive>(publicApi.liveUrl(handle.value), {
        signal: mine.signal,
        etag,
      })
      if (request !== mine) return
      if (response.data) {
        data.value = response.data
        etag = response.etag
        // The snapshot was built `Age` seconds before the edge answered; take the request's
        // midpoint as the local time of that answer.
        const localAt = (sentAt + Date.now()) / 2
        serverOffsetMs.value = response.data.serverTimeMs + response.ageSeconds * 1000 - localAt
      }
      failure.value = null
      stale.value = false
      delay = nextDelay()
    } catch (error) {
      if (request !== mine || mine.signal.aborted) return
      const kind = publicFailure(error)
      if (kind !== 'other') {
        // Private, unavailable or unknown: nothing to poll for until the page is reloaded.
        failure.value = kind
        data.value = null
        stopped = true
        return
      }
      stale.value = true
      if (data.value === null) failure.value = 'other'
      // 429, 5xx or no connection: back off, still respecting the hidden-tab stop deadline.
      delay =
        hiddenSince !== null && Date.now() - hiddenSince >= livePollTiming.stopAfterHidden
          ? null
          : livePollTiming.backoff
    }
    if (delay === null) {
      stopped = true
      return
    }
    schedule(delay)
  }

  function onVisibility() {
    if (document.hidden) {
      hiddenSince = Date.now()
      return
    }
    hiddenSince = null
    // Shown again: refresh now (also restarts a poll stopped after 10 min hidden).
    if (!failure.value || failure.value === 'other') {
      stopped = false
      void poll()
    }
  }

  function onFocus() {
    if (stopped && (!failure.value || failure.value === 'other')) {
      hiddenSince = null
      stopped = false
      void poll()
    }
  }

  /** Polls again now (the Retry button). */
  function retry() {
    failure.value = null
    stopped = false
    void poll()
  }

  document.addEventListener('visibilitychange', onVisibility)
  window.addEventListener('focus', onFocus)

  watch(
    handle,
    () => {
      etag = null
      data.value = null
      failure.value = null
      stopped = false
      void poll()
    },
    { immediate: true },
  )

  onBeforeUnmount(() => {
    disposed = true
    clearTimeout(timer)
    request?.abort()
    document.removeEventListener('visibilitychange', onVisibility)
    window.removeEventListener('focus', onFocus)
  })

  return { data, failure, stale, serverOffsetMs, retry }
}
