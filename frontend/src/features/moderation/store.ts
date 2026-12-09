/**
 * The streamers the signed-in user moderates (M4-08, m4-design §7.1 `GET /moderating`): each
 * with its preset, permissions, live auction and display settings (PD-15). Kept current by the
 * realtime user messages: `access` (a grant changed or ended) and the moderated streamers'
 * `auction` and `settings` messages (§7.3), which refetch the list.
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { AccessRoleNone, type Moderating } from '@/shared/api/contract'
import { onAccess, onModeratedChange, onRealtimeOpen } from '@/shared/api/ws'
import { createReloader } from '@/shared/lib/reloader'
import { leaveStreamer, listModerating } from '@/features/moderators/api'

export type ModerationStatus = 'idle' | 'loading' | 'ready' | 'error'

/**
 * A navigation refetches the list at most this often. Counted from the end of the last read,
 * whichever caused it.
 */
export const moderationNavigationRefresh = { ms: 2000 }

export const useModerationStore = defineStore('moderation', () => {
  const items = shallowRef<Moderating[]>([])
  const status = ref<ModerationStatus>('idle')
  /** Why the last load failed (status `error`, or a refresh that failed while `ready`). */
  const failure = shallowRef<unknown>(null)
  /** Bumped by reset(): a leave answering for the previous account changes nothing. */
  let epoch = 0
  /** List requests in flight, and when the last one ended (for `refreshOnNavigation`). */
  let listInFlight = 0
  let listEnded = -Infinity

  const reloader = createReloader(
    () => {
      listInFlight += 1
      return listModerating().finally(() => {
        listInFlight -= 1
        listEnded = Date.now()
      })
    },
    (result) => {
      items.value = result?.items ?? []
      status.value = 'ready'
      failure.value = null
    },
    (error) => {
      failure.value = error
      if (status.value !== 'ready') status.value = 'error'
    },
  )

  /** Does the user moderate anyone? Known only once loaded. */
  const moderatesAnyone = computed(() => items.value.length > 0)

  /** Loads the list now (a newer answer replaces an older one). Rejects with ApiError. */
  function load(): Promise<void> {
    if (status.value !== 'ready') status.value = 'loading'
    return reloader.load()
  }

  /** Loads the list unless it is already known. */
  async function ensureLoaded(): Promise<void> {
    if (status.value === 'ready') return
    await load()
  }

  /**
   * The signed-in shell moved to another page: refetch quietly so grants gained or lost while on
   * pages without a socket update the navigation rail. Skipped before the first load, while a
   * read is out, and within `moderationNavigationRefresh.ms` of the last read.
   */
  function refreshOnNavigation(): void {
    if (status.value !== 'ready' || listInFlight > 0) return
    if (Date.now() - listEnded < moderationNavigationRefresh.ms) return
    void reloader.load().catch(() => {})
  }

  /** The streamer with public handle `handle` (case-insensitive), if the user moderates them. */
  function byHandle(handle: string): Moderating | undefined {
    const key = handle.trim().toLowerCase()
    return items.value.find((item) => item.streamerHandle.toLowerCase() === key)
  }

  /** Gives up moderating `streamerId` (PD-23). Rejects with ApiError; a 404 means already gone. */
  async function leave(streamerId: string): Promise<void> {
    const mine = epoch
    await leaveStreamer(streamerId)
    if (mine !== epoch) return
    // A list request still out may predate the leave: its answer must not bring the row back.
    reloader.invalidate()
    items.value = items.value.filter((item) => item.streamerId !== streamerId)
  }

  /** Forgets the list (sign-out): the next account loads its own. */
  function reset(): void {
    epoch += 1
    reloader.cancel()
    items.value = []
    status.value = 'idle'
    failure.value = null
  }

  // A grant changed (§6.2): new permissions apply at once; an ended grant drops the streamer; a
  // grant not in the list yet (accepted elsewhere, activated by a login) needs the full row.
  const stopAccess = onAccess((message) => {
    if (status.value === 'idle') return
    const known = items.value.some((item) => item.streamerId === message.streamerId)
    if (message.role === AccessRoleNone) {
      items.value = items.value.filter((item) => item.streamerId !== message.streamerId)
      reloader.schedule() // a list request still out may predate this change
      return
    }
    if (!known) {
      reloader.schedule()
      return
    }
    items.value = items.value.map((item) =>
      item.streamerId === message.streamerId
        ? {
            ...item,
            permissions: [...message.permissions],
            preset: message.preset ?? item.preset,
          }
        : item,
    )
    reloader.schedule()
  })
  // A moderated streamer's auction went live or ended, or their display settings changed
  // (PD-15): the list carries both, so it is fetched again.
  const stopChanges = onModeratedChange(() => {
    if (status.value === 'idle') return
    reloader.schedule()
  })
  // A reconnect may have missed `auction`, `settings` or `access` messages: read the list again.
  const stopOpen = onRealtimeOpen(() => {
    if (status.value === 'idle') return
    reloader.schedule()
  })
  onScopeDispose(() => {
    stopAccess()
    stopChanges()
    stopOpen()
    reloader.dispose()
  })

  return {
    items,
    status,
    failure,
    moderatesAnyone,
    load,
    ensureLoaded,
    refreshOnNavigation,
    byHandle,
    leave,
    reset,
  }
})
