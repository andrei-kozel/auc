/**
 * The streamer's own wheel list (m2-design §5, §8.1): one list per streamer, kept on the
 * server for 30 days after its last change. Edits apply locally at once and are saved after a
 * pause (debounced `PUT {version, items}`); a lost race (409) reloads the server's list.
 * Own spins are drawn by the server (`POST /wheel/spin`) and broadcast to every tab of the
 * streamer as a `wheel` user message, so all tabs play the same spin. A game on the list (M7,
 * m7-wheels-design §5) is played round by round the same way; saving the list ends it.
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { api, isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import {
  getRealtimeClient,
  onRealtimeOpen,
  onWheelMessage,
  type WheelMessage,
} from '@/shared/api/ws'
import type {
  OwnGameStart,
  OwnSpinRequest,
  OwnSpinResult,
  OwnWheel,
  OwnWheelWrite,
  Spin,
  WheelGame,
  WheelItem,
} from '@/shared/api/contract'
import { spinEndsAt } from './geometry'
import { newClientCmdId, withRetries } from '@/features/auction/commands'

export const ownWheelPath = '/api/v1/wheel'
export const ownSpinPath = '/api/v1/wheel/spin'
export const ownGamePath = '/api/v1/wheel/game'

/** Pause after the last edit before it is saved (ms). */
export const saveDelay = { ms: 800 }

export type OwnWheelPhase = 'idle' | 'loading' | 'ready' | 'error'

/** Largest PUT body the server accepts (1 MiB request chain). */
export const MaxOwnWheelBodyBytes = 1024 * 1024

/** Something the view should tell the user about (shown once as a toast). */
export interface OwnWheelNotice {
  kind: 'conflict' | 'saveFailed' | 'tooBig' | 'gameEnded'
  error?: unknown
  /** Distinguishes two notices of the same kind. */
  at: number
}

const noItems: WheelItem[] = []

/** Pending edits could not be saved before a spin; the store already told the user why. */
export class OwnWheelSaveError extends Error {
  override readonly name = 'OwnWheelSaveError'
}

/**
 * The server's list, reusing the local item objects that are equal, so rows keyed by item
 * identity (the editor) are not remounted after a save or reload.
 */
export function reconcileItems(local: readonly WheelItem[], server: readonly WheelItem[]) {
  let same = local.length === server.length
  const next = server.map((item, i) => {
    const mine = local[i]
    if (mine && mine.name === item.name && mine.amount === item.amount) return mine
    same = false
    return item
  })
  return same ? (local as WheelItem[]) : next
}

function bodyBytes(body: OwnWheelWrite): number {
  return new TextEncoder().encode(JSON.stringify(body)).length
}

export const useOwnWheelStore = defineStore('ownWheel', () => {
  const version = ref(0)
  const items = shallowRef<WheelItem[]>(noItems)
  const spin = shallowRef<Spin | null>(null)
  /** The list's game after its latest round, null without one. */
  const game = shallowRef<WheelGame | null>(null)
  const expiresAt = ref<string | undefined>()
  const phase = ref<OwnWheelPhase>('idle')
  /** Local edits not saved yet (or being saved). */
  const dirty = ref(false)
  const saving = ref(false)
  const spinning = ref(false)
  const notice = shallowRef<OwnWheelNotice | null>(null)

  /** The list as it was when the latest spin was drawn (its version), for `current`. */
  let spinVersion = -1
  let saveTimer: ReturnType<typeof setTimeout> | undefined
  let inFlight: Promise<void> | null = null
  let loading: Promise<void> | null = null
  /** A newer version announced while this tab had unsaved edits or a save in flight. */
  let announced = 0
  let active = 0
  /** Bumped by every acceptSpin: a reload sent before a spin must not take it back. */
  let spinEpoch = 0
  /** Bumped by reset(): answers to requests from before it belong to another account. */
  let epoch = 0

  const total = computed(() => items.value.reduce((sum, item) => sum + item.amount, 0))
  /** The latest spin was drawn on exactly this list. */
  const spinCurrent = computed(
    () => !!spin.value && spin.value.current && !dirty.value && version.value === spinVersion,
  )

  function tell(kind: OwnWheelNotice['kind'], error?: unknown) {
    notice.value = { kind, error, at: Date.now() }
  }

  /**
   * The spin of a reloaded list. None means there is none any more (the list expired: m2-design
   * §12 wipes the items and the spin, keeping the version; M3 review M20), unless a spin arrived
   * after the request went out.
   */
  function acceptLoadedSpin(result: OwnWheel, drawnOn: number, sentAt: number) {
    if (result.spin) {
      acceptSpin(result.spin, drawnOn)
      acceptGame(result.game)
    } else if (spinEpoch === sentAt) {
      spin.value = null
      game.value = null
      spinVersion = -1
    }
  }

  /** Is `next` an earlier round of the game this tab already has further on? */
  function isEarlierRound(id: string | undefined, round: number | undefined) {
    return !!game.value && game.value.id === id && (round ?? 0) < game.value.round
  }

  /** Takes the game that goes with the latest spin; a late answer never takes a round back. */
  function acceptGame(next: WheelGame | null | undefined) {
    if (next && isEarlierRound(next.id, next.round)) return
    game.value = next ?? null
  }

  /** A game is on, or its last wheel still turns. */
  function playing(): boolean {
    if (!game.value) return false
    if (game.value.left.length > 1) return true
    return !!spin.value && spinEndsAt(spin.value) > getRealtimeClient().serverNow()
  }

  /**
   * A newer list came without the game that was on: it was saved elsewhere, which ends a game. A
   * spin of this tab that met the newer list explains itself.
   */
  function noticeEnd(wasPlaying: boolean, newVersion: number) {
    if (wasPlaying && !game.value && newVersion > version.value && !spinning.value)
      tell('gameEnded')
  }

  function accept(result: OwnWheel, sentAt: number) {
    const wasPlaying = playing()
    acceptLoadedSpin(result, result.spin?.current ? result.version : -1, sentAt)
    noticeEnd(wasPlaying, result.version)
    version.value = result.version
    items.value = reconcileItems(items.value, result.items ?? [])
    expiresAt.value = result.expiresAt
    phase.value = 'ready'
  }

  /** Takes a spin from the server (response, message or reload); a new id replaces the old. */
  function acceptSpin(next: Spin, drawnOn = version.value) {
    if (isEarlierRound(next.game, next.round)) return
    spinEpoch += 1
    const previous = spin.value
    if (previous && previous.id === next.id && previous.current === next.current) return
    if (!previous || previous.id !== next.id) spinVersion = next.current ? drawnOn : -1
    spin.value = next
  }

  /** Loads the list (on entering /wheel, on reconnect, after a conflict or a newer version). */
  function load(): Promise<void> {
    if (loading) return loading
    if (phase.value !== 'ready') phase.value = 'loading'
    const sentAt = spinEpoch
    const mine = epoch
    const request = api
      .get<OwnWheel>(ownWheelPath)
      .then(
        (result) => {
          if (mine !== epoch) return
          // Edits made while the request was out win, but keep the version they were made on
          // (M3 review H7): if another tab saved meanwhile, the PUT must get its 409, not
          // overwrite that list. Only an empty server list (expired, never filled) simply takes
          // these edits as its next version, as save() decides on a 409 for version 0.
          if (dirty.value) {
            if (version.value === 0 && (result.items ?? []).length === 0)
              version.value = result.version
            acceptLoadedSpin(result, -1, sentAt)
            phase.value = 'ready'
            return
          }
          accept(result, sentAt)
        },
        (error: unknown) => {
          if (mine !== epoch) return
          if (phase.value !== 'ready') phase.value = 'error'
          throw error
        },
      )
      .finally(() => {
        if (loading === request) loading = null
      })
    loading = request
    return request
  }

  /** Replaces the list locally and saves it after a pause. */
  function setItems(next: WheelItem[]) {
    items.value = next
    dirty.value = true
    scheduleSave()
  }

  function scheduleSave() {
    clearTimeout(saveTimer)
    saveTimer = setTimeout(() => {
      saveTimer = undefined
      void save().catch(() => {})
    }, saveDelay.ms)
  }

  async function save(): Promise<void> {
    if (inFlight) {
      await inFlight
      if (dirty.value && !saveTimer) return save()
      return
    }
    if (!dirty.value) return
    const sent = items.value
    const body: OwnWheelWrite = { version: version.value, items: sent }
    if (bodyBytes(body) > MaxOwnWheelBodyBytes) {
      // Never send what the server must refuse (and never retry it).
      tell('tooBig')
      throw new OwnWheelSaveError('the list is too large to save')
    }
    let retryWith: number | undefined
    const mine = epoch
    saving.value = true
    const request = (async () => {
      try {
        const result = await api.put<OwnWheel>(ownWheelPath, body)
        if (mine !== epoch) return
        version.value = result.version
        expiresAt.value = result.expiresAt
        game.value = result.game ?? null
        if (items.value === sent) {
          // The server's cleaned names replace the local ones (equal items keep their identity).
          items.value = reconcileItems(sent, result.items ?? sent)
          dirty.value = false
        }
      } catch (error) {
        if (mine !== epoch) return
        if (isApiError(error, CodeConflict) && body.version === 0 && error.seq !== undefined) {
          // Creating over a list the server already has: if it is empty (expired, or never
          // filled), these edits simply become its next version. Otherwise another tab made a
          // list first: that is a real conflict.
          const server = await api.get<OwnWheel>(ownWheelPath).catch(() => undefined)
          if (mine !== epoch) return
          if (server && (server.items ?? []).length === 0) {
            version.value = server.version
            retryWith = server.version
            return
          }
        }
        if (isApiError(error, CodeConflict)) {
          dirty.value = false
          tell('conflict', error)
          await load().catch(() => {})
          // Not a success (M3 review H6): a spin waiting for this save must not go on to spin
          // the other tab's list, which the streamer has not seen yet.
          throw new OwnWheelSaveError('the list changed in another tab')
        }
        tell('saveFailed', error)
        throw error
      }
    })()
    inFlight = request
    try {
      await request
    } finally {
      if (inFlight === request) {
        inFlight = null
        saving.value = false
      }
    }
    if (mine !== epoch) return
    if (retryWith !== undefined) return save()
    if (announced > version.value && !dirty.value) {
      announced = 0
      await load().catch(() => {})
    }
    if (dirty.value && !saveTimer) await save()
  }

  /** Saves pending edits now (before a spin or when leaving). */
  async function flush(): Promise<void> {
    if (saveTimer) {
      clearTimeout(saveTimer)
      saveTimer = undefined
    }
    if (dirty.value || inFlight) await save()
  }

  /**
   * Spins the own list: the server draws the winner and broadcasts the spin. While a game is on
   * it plays the next round; with `start` it starts a game and plays its first round. Retried
   * with the same `clientSpinId` on network errors and 503. Rejects with ApiError. Resolves null
   * when a spin is being asked for already.
   */
  async function spinList(
    options: {
      start?: OwnGameStart
      /** The running game whose next round is meant. */
      game?: string
      onRetry?: (error: unknown, attempt: number) => void
    } = {},
  ): Promise<OwnSpinResult | null> {
    if (spinning.value) return null
    spinning.value = true
    try {
      try {
        await flush()
      } catch (error) {
        throw error instanceof OwnWheelSaveError ? error : new OwnWheelSaveError(String(error))
      }
      if (dirty.value) throw new OwnWheelSaveError('the list could not be saved')
      const body: OwnSpinRequest = { version: version.value, clientSpinId: newClientCmdId() }
      if (options.start) body.start = options.start
      if (options.game) body.game = options.game
      const drawnOn = body.version
      const mine = epoch
      try {
        const result = await withRetries(() => api.post<OwnSpinResult>(ownSpinPath, body), options)
        if (mine === epoch) {
          acceptSpin(result.spin, drawnOn)
          acceptGame(result.game)
        }
        return result
      } catch (error) {
        // The list changed in another tab: show the server's list (the user spins again).
        if (isApiError(error, CodeConflict)) await load().catch(() => {})
        throw error
      }
    } finally {
      spinning.value = false
    }
  }

  /** Gives the game up. Rejects with ApiError. */
  async function cancelGame(): Promise<void> {
    const mine = epoch
    const sentAt = spinEpoch
    const result = await api.delete<OwnWheel>(ownGamePath)
    if (mine !== epoch) return
    if (dirty.value) game.value = null
    else accept(result, sentAt)
  }

  function onMessage(message: WheelMessage) {
    if (active === 0) return
    const wasPlaying = playing()
    if (message.spin) acceptSpin(message.spin, message.version)
    acceptGame(message.game)
    if (!dirty.value && !inFlight) noticeEnd(wasPlaying, message.version)
    if (message.version <= version.value) return
    if (dirty.value || inFlight) {
      // Our own save may be the cause; check once it is done.
      announced = Math.max(announced, message.version)
      return
    }
    void load().catch(() => {})
  }

  const stopMessages = onWheelMessage(onMessage)
  const stopOpen = onRealtimeOpen(() => {
    // A failed load gets another try too (M3 review L23): the socket is back, so the API
    // probably is.
    if (active > 0 && phase.value !== 'loading' && !dirty.value) void load().catch(() => {})
  })
  // The module-level listener sets outlive the store; a disposed store must leave them.
  onScopeDispose(() => {
    stopMessages()
    stopOpen()
    clearTimeout(saveTimer)
    saveTimer = undefined
  })

  /**
   * Forgets the signed-in account's list (logout, session ended): the next account must never
   * see it, not even while its own list loads or if that fails. Answers to requests made before
   * the reset are dropped; an unsaved edit is dropped too (its session is gone).
   */
  function reset() {
    epoch += 1
    clearTimeout(saveTimer)
    saveTimer = undefined
    loading = null
    inFlight = null
    version.value = 0
    items.value = noItems
    spin.value = null
    game.value = null
    spinVersion = -1
    spinEpoch += 1
    expiresAt.value = undefined
    phase.value = 'idle'
    dirty.value = false
    saving.value = false
    notice.value = null
    announced = 0
  }

  /** The /wheel page is open: follow messages and reconnects. Returns the release function. */
  function activate(): () => void {
    active += 1
    let released = false
    return () => {
      if (released) return
      released = true
      active -= 1
      if (active === 0) void flush().catch(() => {})
    }
  }

  return {
    version,
    items,
    spin,
    game,
    expiresAt,
    phase,
    dirty,
    saving,
    spinning,
    notice,
    total,
    spinCurrent,
    load,
    setItems,
    flush,
    spinList,
    cancelGame,
    activate,
    acceptSpin,
    reset,
  }
})
