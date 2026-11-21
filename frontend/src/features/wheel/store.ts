/**
 * The streamer's own wheel list (m2-design §5, §8.1): one list per streamer, kept on the
 * server for 30 days after its last change. Edits apply locally at once and are saved after a
 * pause (debounced `PUT {version, items}`); a lost race (409) reloads the server's list.
 * Own spins are drawn by the server (`POST /wheel/spin`) and broadcast to every tab of the
 * streamer as a `wheel` user message, so all tabs play the same spin.
 */
import { defineStore } from 'pinia'
import { computed, ref, shallowRef } from 'vue'
import { api, isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import { onRealtimeOpen, onWheelMessage, type WheelMessage } from '@/shared/api/ws'
import type {
  OwnSpinRequest,
  OwnWheel,
  OwnWheelWrite,
  Spin,
  WheelItem,
} from '@/shared/api/contract'
import { newClientCmdId, withRetries } from '@/features/auction/commands'

export const ownWheelPath = '/api/v1/wheel'
export const ownSpinPath = '/api/v1/wheel/spin'

/** Pause after the last edit before it is saved (ms). */
export const saveDelay = { ms: 800 }

export type OwnWheelPhase = 'idle' | 'loading' | 'ready' | 'error'

/** Something the view should tell the user about (shown once as a toast). */
export interface OwnWheelNotice {
  kind: 'conflict' | 'saveFailed'
  error?: unknown
  /** Distinguishes two notices of the same kind. */
  at: number
}

const noItems: WheelItem[] = []

export const useOwnWheelStore = defineStore('ownWheel', () => {
  const version = ref(0)
  const items = shallowRef<WheelItem[]>(noItems)
  const spin = shallowRef<Spin | null>(null)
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

  const total = computed(() => items.value.reduce((sum, item) => sum + item.amount, 0))
  /** The latest spin was drawn on exactly this list. */
  const spinCurrent = computed(
    () => !!spin.value && spin.value.current && !dirty.value && version.value === spinVersion,
  )

  function tell(kind: OwnWheelNotice['kind'], error?: unknown) {
    notice.value = { kind, error, at: Date.now() }
  }

  function accept(result: OwnWheel) {
    version.value = result.version
    items.value = result.items ?? []
    expiresAt.value = result.expiresAt
    if (result.spin) acceptSpin(result.spin, result.spin.current ? result.version : -1)
    phase.value = 'ready'
  }

  /** Takes a spin from the server (response, message or reload); a new id replaces the old. */
  function acceptSpin(next: Spin, drawnOn = version.value) {
    const previous = spin.value
    if (previous && previous.id === next.id && previous.current === next.current) return
    if (!previous || previous.id !== next.id) spinVersion = next.current ? drawnOn : -1
    spin.value = next
  }

  /** Loads the list (on entering /wheel, on reconnect, after a conflict or a newer version). */
  function load(): Promise<void> {
    if (loading) return loading
    if (phase.value !== 'ready') phase.value = 'loading'
    loading = api
      .get<OwnWheel>(ownWheelPath)
      .then(
        (result) => {
          // Edits made while the request was out win; they are saved against the new version.
          if (dirty.value) {
            version.value = result.version
            if (result.spin) acceptSpin(result.spin, -1)
            phase.value = 'ready'
            return
          }
          accept(result)
        },
        (error: unknown) => {
          if (phase.value !== 'ready') phase.value = 'error'
          throw error
        },
      )
      .finally(() => {
        loading = null
      })
    return loading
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
    let retryCreate = false
    const body: OwnWheelWrite = { version: version.value, items: sent }
    saving.value = true
    inFlight = (async () => {
      try {
        const result = await api.put<OwnWheel>(ownWheelPath, body)
        version.value = result.version
        expiresAt.value = result.expiresAt
        if (items.value === sent) {
          // The server's cleaned names replace the local ones.
          items.value = result.items ?? sent
          dirty.value = false
        }
      } catch (error) {
        if (isApiError(error, CodeConflict) && error.seq === 0 && body.version !== 0) {
          // The list expired on the server (30 days): recreate it from the local edits.
          version.value = 0
          retryCreate = true
          return
        }
        if (isApiError(error, CodeConflict)) {
          dirty.value = false
          tell('conflict', error)
          await load().catch(() => {})
          return
        }
        tell('saveFailed', error)
        throw error
      }
    })()
    try {
      await inFlight
    } finally {
      inFlight = null
      saving.value = false
    }
    if (retryCreate) return save()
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
   * Spins the own list: the server draws the winner and broadcasts the spin. Retried with the
   * same `clientSpinId` on network errors and 503. Rejects with ApiError.
   */
  async function spinList(options: { onRetry?: (error: unknown, attempt: number) => void } = {}) {
    if (spinning.value) return spin.value
    spinning.value = true
    try {
      await flush()
      const body: OwnSpinRequest = { version: version.value, clientSpinId: newClientCmdId() }
      const drawnOn = body.version
      try {
        const result = await withRetries(() => api.post<Spin>(ownSpinPath, body), options)
        acceptSpin(result, drawnOn)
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

  function onMessage(message: WheelMessage) {
    if (active === 0) return
    if (message.spin) acceptSpin(message.spin, message.version)
    if (message.version <= version.value) return
    if (dirty.value || inFlight) {
      // Our own save may be the cause; check once it is done.
      announced = Math.max(announced, message.version)
      return
    }
    void load().catch(() => {})
  }

  onWheelMessage(onMessage)
  onRealtimeOpen(() => {
    if (active > 0 && phase.value === 'ready' && !dirty.value) void load().catch(() => {})
  })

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
    activate,
    acceptSpin,
  }
})
