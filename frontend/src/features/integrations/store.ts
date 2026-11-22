/**
 * The streamer's integrations (M3-01, M3-02, M3-07; m3-design §7–§8): the Twitch channel-points
 * connection and its reward set. Loaded on demand, refetched when the server says something
 * changed (the `integrations` user message) and after the socket reconnects.
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { api } from '@/shared/api/http'
import { onIntegrations, onRealtimeOpen } from '@/shared/api/ws'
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

/** Leaves the page for Twitch's consent screen (replaced in tests). */
export const navigation = {
  assign: (url: string) => window.location.assign(url),
}

export type LoadStatus = 'idle' | 'loading' | 'ready' | 'error'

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

  let pending: Promise<void> | null = null
  /** Bumped by every load so an older answer never replaces a newer one. */
  let generation = 0

  function load(): Promise<void> {
    if (pending) return pending
    const mine = ++generation
    if (status.value !== 'ready') status.value = 'loading'
    pending = api
      .get<IntegrationList>(integrationsPath)
      .then(
        (result) => {
          if (mine !== generation) return
          items.value = result?.items ?? []
          status.value = 'ready'
          // The connection went away (another tab disconnected): its rewards went with it.
          if (!connected.value) {
            rewards.value = null
            rewardsStatus.value = 'idle'
          }
        },
        (error: unknown) => {
          if (mine === generation && status.value !== 'ready') status.value = 'error'
          throw error
        },
      )
      .finally(() => {
        pending = null
      })
    return pending
  }

  async function ensureLoaded(): Promise<void> {
    if (status.value === 'ready') return
    await load()
  }

  /** Replaces one integration with what the server just answered. */
  function replace(next: Integration): void {
    const rest = items.value.filter((item) => item.provider !== next.provider)
    items.value = [...rest, next]
  }

  let rewardsPending: Promise<void> | null = null
  function loadRewards(): Promise<void> {
    if (rewardsPending) return rewardsPending
    if (rewardsStatus.value !== 'ready') rewardsStatus.value = 'loading'
    rewardsPending = api
      .get<TwitchRewards>(`${twitchPath}/rewards`)
      .then(
        (result) => {
          rewards.value = result
          rewardsStatus.value = 'ready'
        },
        (error: unknown) => {
          if (rewardsStatus.value !== 'ready') rewardsStatus.value = 'error'
          throw error
        },
      )
      .finally(() => {
        rewardsPending = null
      })
    return rewardsPending
  }

  /**
   * Saves the reward set (synchronous on the server: every row comes back with its state).
   * Rejects with ApiError (409 conflict: another tab saved first; 400; 429).
   */
  async function saveRewards(write: TwitchRewardsWrite): Promise<TwitchRewards> {
    const result = await api.put<TwitchRewards>(`${twitchPath}/rewards`, write)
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
    rewards.value = null
    rewardsStatus.value = 'idle'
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

  function refetch(): void {
    if (status.value === 'idle') return
    void load()
      .then(() => {
        if (rewardWatchers.value > 0 && connected.value) return loadRewards()
      })
      .catch(() => {})
  }

  // Always refetch: the message also covers count changes (unsettled) that keep the version.
  const stopMessages = onIntegrations(() => {
    if (status.value === 'idle') void load().catch(() => {})
    else refetch()
  })
  // A reconnect may have missed a message: whatever was loaded is refetched.
  const stopOpen = onRealtimeOpen(refetch)
  onScopeDispose(() => {
    stopMessages()
    stopOpen()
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
    loadRewards,
    saveRewards,
    setListening,
    check,
    disconnect,
    watchRewards,
  }
})
