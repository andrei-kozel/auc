import { onBeforeUnmount, onMounted, ref } from 'vue'
import { PublicLiveNone, type PublicLive } from '@/shared/api/generated/dto'
import { publicApi, publicFetch } from './api'

/** A tab that comes back after this long asks again (ms). */
export const liveNowMaxAge = 60_000

/**
 * Whether an auction runs now, for the link to the live page (PG-13). Asked once with `ask()`,
 * and again when the tab is shown after a minute or more; no polling. While it is not known, and
 * after any error, the answer is no. The profile does not carry it: that is cached for an hour.
 */
export function useLiveNow(handle: () => string) {
  const live = ref(false)
  let askedAt = 0
  let request: AbortController | undefined

  async function ask() {
    askedAt = Date.now()
    request?.abort()
    const mine = new AbortController()
    request = mine
    let now = false
    try {
      const { data } = await publicFetch<PublicLive>(publicApi.liveUrl(handle()), {
        signal: mine.signal,
      })
      now = data !== null && data.state !== PublicLiveNone
    } catch {
      /* the quiet link is right for anything but a sure yes */
    }
    if (request === mine) live.value = now
  }

  /** Another streamer's page: nothing is known, and an answer on its way is not for it. */
  function forget() {
    request?.abort()
    request = undefined
    askedAt = 0
    live.value = false
  }

  function onShown() {
    if (!document.hidden && askedAt && Date.now() - askedAt >= liveNowMaxAge) void ask()
  }
  onMounted(() => document.addEventListener('visibilitychange', onShown))
  onBeforeUnmount(() => {
    document.removeEventListener('visibilitychange', onShown)
    forget()
  })

  return { live, ask, forget }
}
