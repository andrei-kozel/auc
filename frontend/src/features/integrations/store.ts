/**
 * The streamer's integrations (M3-01, M3-02, M3-07; m3-design §7–§8): the Twitch channel-points
 * connection and its reward set. Loaded on demand, refetched when the server says something
 * changed (the `integrations` user message) and after the socket reconnects.
 *
 * The unsettled count changes without an `integrations` message (M3 review H9): settling or
 * refunding sends `redemptions`, ending an auction sends `auction` (its open redemptions become
 * unsettled). Both refetch the list (not the rewards) once something was loaded.
 *
 * Ordering (M3 review M2, L2): a message during a request reloads once more after it, and a
 * write's answer (listening, rewards save) wins over a read that was already on its way.
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { api } from '@/shared/api/http'
import { onAuctionAnnounced, onIntegrations, onRealtimeOpen, onRedemptions } from '@/shared/api/ws'
import { createReloader } from '@/shared/lib/reloader'
import type {
  Integration,
  IntegrationList,
  ListeningRequest,
  TwitchRewards,
  TwitchRewardsWrite,
} from '@/shared/api/contract'

export const integrationsPath = '/api/v1/integrations'
export const twitchPath = '/api/v1/integrations/twitch'

/**
 * Where "Connect" goes: a top-level navigation (not fetch), since it ends on Twitch's consent
 * page and comes back with a redirect.
 */
export function twitchConnectUrl(returnTo: string): string {
  return `${twitchPath}/connect?returnTo=${encodeURIComponent(returnTo)}`
}

export type LoadStatus = 'idle' | 'loading' | 'ready' | 'error'

/**
 * A navigation refetches the status at most this often (M3 review M27, owner decision: option c).
 * Counted from the end of the last list request, whichever caused it.
 */
export const navigationRefresh = { ms: 2000 }

export const useIntegrationsStore = defineStore('integrations', () => {
  const items = shallowRef<Integration[]>([])
  const status = ref<LoadStatus>('idle')
  const rewards = shallowRef<TwitchRewards | null>(null)
  const rewardsStatus = ref<LoadStatus>('idle')
  /** Screens that show the reward set (the rewards editor): they refetch it on changes. */
  const rewardWatchers = ref(0)

  const twitch = computed<Integration | undefined>(() =>
    items.value.find((item) => item.provider === 'twitch'),
  )
  const connected = computed(() => twitch.value?.connected === true)
  const needsReauth = computed(() => connected.value && twitch.value?.status === 'needs_reauth')
  /** Open redemptions of ended auctions (the board pill and the redemptions tab). */
  const unsettled = computed(() => twitch.value?.unsettled ?? 0)

  function clearRewards() {
    rewardsLoader.invalidate()
    rewards.value = null
    rewardsStatus.value = 'idle'
  }

  /** List requests in flight, and when the last one ended (for `refreshOnNavigation`). */
  let listInFlight = 0
  let listEnded = -Infinity

  const listLoader = createReloader(
    () => {
      listInFlight += 1
      return api.get<IntegrationList>(integrationsPath).finally(() => {
        listInFlight -= 1
        listEnded = Date.now()
      })
    },
    (result) => {
      items.value = result?.items ?? []
      status.value = 'ready'
      // The connection went away (another tab disconnected): its rewards went with it.
      if (!connected.value) clearRewards()
    },
    () => {
      if (status.value !== 'ready') status.value = 'error'
    },
  )

  const rewardsLoader = createReloader(
    () => api.get<TwitchRewards>(`${twitchPath}/rewards`),
    (result) => {
      rewards.value = result
      rewardsStatus.value = 'ready'
    },
    () => {
      if (rewardsStatus.value !== 'ready') rewardsStatus.value = 'error'
    },
  )

  function load(): Promise<void> {
    if (status.value !== 'ready') status.value = 'loading'
    return listLoader.load()
  }

  async function ensureLoaded(): Promise<void> {
    if (status.value === 'ready') return
    await load()
  }

  function loadRewards(): Promise<void> {
    if (rewardsStatus.value !== 'ready') rewardsStatus.value = 'loading'
    return rewardsLoader.load()
  }

  /**
   * The signed-in shell moved to another page (M3 review M27, option c): refetch the status
   * quietly, so the Reconnect banner shows up on pages that do not hold the socket. Nothing
   * shows loading or an error; it is skipped before the first load (the banner's own load does
   * that), while a list request is out, and within `navigationRefresh.ms` of the last answer.
   */
  function refreshOnNavigation(): void {
    if (status.value !== 'ready' || listInFlight > 0) return
    if (Date.now() - listEnded < navigationRefresh.ms) return
    void listLoader.load().catch(() => {})
  }

  /** Replaces one integration with what a write just answered; a read in flight is older. */
  function replace(next: Integration): void {
    listLoader.invalidate()
    const rest = items.value.filter((item) => item.provider !== next.provider)
    items.value = [...rest, next]
    status.value = 'ready'
  }

  /**
   * Saves the reward set (synchronous on the server: every row comes back with its state).
   * Rejects with ApiError (409 conflict: another tab saved first; 400; 429).
   */
  async function saveRewards(write: TwitchRewardsWrite): Promise<TwitchRewards> {
    const result = await api.put<TwitchRewards>(`${twitchPath}/rewards`, write)
    rewardsLoader.invalidate()
    rewards.value = result
    rewardsStatus.value = 'ready'
    return result
  }

  async function setListening(listening: boolean): Promise<void> {
    const body: ListeningRequest = { listening }
    replace(await api.put<Integration>(`${twitchPath}/listening`, body))
  }

  /** Asks the server to set the connection up again ("Check again"); the result comes over WS. */
  async function check(): Promise<void> {
    await api.post(`${twitchPath}/check`)
  }

  /**
   * Disconnects. Without `force` the server refuses with 409 `unsettled_redemptions` (and the
   * count) while redemptions are still open.
   */
  async function disconnect(force = false): Promise<void> {
    await api.delete(force ? `${twitchPath}?force=true` : twitchPath)
    // Gone now, whether or not the refetch below works: screens that show the connection (the
    // rewards editor) must not wait for it (review L28). A read in flight is older.
    replace({ provider: 'twitch', connected: false, listening: false, version: 0, unsettled: 0 })
    clearRewards()
    await load().catch(() => {})
  }

  /** Keeps the reward set fresh while a screen shows it; returns the release function. */
  function watchRewards(): () => void {
    rewardWatchers.value += 1
    let released = false
    return () => {
      if (released) return
      released = true
      rewardWatchers.value -= 1
    }
  }

  /** Something changed on the server: refetch what is shown (throttled for bursts). */
  function refetch(): void {
    if (status.value === 'idle') return
    listLoader.schedule()
    if (rewardWatchers.value > 0 && connected.value) rewardsLoader.schedule()
  }

  /**
   * Logout: nothing of this account stays in memory, and no refetch still waiting out the
   * throttle runs afterwards (review M16).
   */
  function reset(): void {
    listLoader.cancel()
    rewardsLoader.cancel()
    items.value = []
    status.value = 'idle'
    clearRewards()
  }

  // Always refetch: the message also covers count changes (unsettled) that keep the version.
  const stopMessages = onIntegrations(() => {
    if (status.value === 'idle') void load().catch(() => {})
    else refetch()
  })
  // The unsettled count (review H9): settles/refunds, and an auction ending.
  function refetchCount(): void {
    if (status.value !== 'idle') listLoader.schedule()
  }
  const stopRedemptions = onRedemptions(refetchCount)
  const stopAuctions = onAuctionAnnounced(({ status: auctionStatus }) => {
    if (auctionStatus === 'ended') refetchCount()
  })
  // A reconnect may have missed a message: whatever was loaded is refetched.
  const stopOpen = onRealtimeOpen(refetch)
  onScopeDispose(() => {
    stopMessages()
    stopRedemptions()
    stopAuctions()
    stopOpen()
    listLoader.dispose()
    rewardsLoader.dispose()
  })

  return {
    items,
    status,
    twitch,
    connected,
    needsReauth,
    unsettled,
    rewards,
    rewardsStatus,
    load,
    ensureLoaded,
    refreshOnNavigation,
    loadRewards,
    saveRewards,
    setListening,
    check,
    disconnect,
    watchRewards,
    reset,
  }
})
