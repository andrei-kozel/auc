/**
 * The streamer's server-side settings (M1 design §8.1): timer rules, auction display,
 * custom auction types and the wheel (M2 design §7.2). Loaded once, refetched when another tab or browser changes them (the
 * `settings` realtime message), saved with optimistic concurrency on `version`.
 */
import { defineStore } from 'pinia'
import { ref, shallowRef } from 'vue'
import { api, isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import { onSettingsChanged } from '@/shared/api/ws'
import type { Settings } from '@/shared/api/contract'

export function defaultSettings(): Settings {
  return {
    version: 0,
    timer: {
      initialMs: 600_000,
      stepMs: 60_000,
      extendOnNewLot: { enabled: false, ms: 30_000 },
      extendOnLeaderChange: { enabled: false, ms: 30_000 },
      extendOnBid: { enabled: false, ms: 30_000 },
      skipAboveMs: 120_000,
      showTotalTime: false,
    },
    display: {
      showChances: true,
      hideAmounts: false,
      pinning: true,
      queueSort: 'oldest',
      lotSort: 'amount',
    },
    auctionTypes: [],
    wheel: {
      duration: { mode: 'fixed', fixedMs: 12_000, minMs: 8_000, maxMs: 16_000 },
      dividing: 1,
      centerImage: { kind: 'builtin', builtin: 'logo' },
    },
  }
}

type Plain = Record<string, unknown>
const isPlain = (value: unknown): value is Plain =>
  typeof value === 'object' && value !== null && !Array.isArray(value)

/**
 * Fills missing fields from the defaults (the server does the same; this guards old clients).
 * Every field the server sent is kept, including optional ones the defaults do not have (e.g.
 * `wheel.centerImage.url`); only absent or null fields take the default.
 */
export function withDefaults(value: unknown): Settings {
  const merge = (base: Plain, over: unknown): Plain => {
    if (!isPlain(over)) return base
    const out: Plain = { ...base }
    for (const [key, next] of Object.entries(over)) {
      if (next === undefined || next === null) continue
      const baseValue = base[key]
      out[key] = isPlain(baseValue) && isPlain(next) ? merge(baseValue, next) : next
    }
    return out
  }
  return merge(defaultSettings() as unknown as Plain, value) as unknown as Settings
}

/** The save lost a race with another tab: the store now holds the newer settings. */
export class SettingsConflictError extends Error {
  override readonly name = 'SettingsConflictError'
}

export const settingsPath = '/api/v1/settings'

export const useSettingsStore = defineStore('settings', () => {
  const settings = shallowRef<Settings>(defaultSettings())
  const status = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
  const saving = ref(false)
  let pending: Promise<void> | null = null

  function load(): Promise<void> {
    if (pending) return pending
    if (status.value !== 'ready') status.value = 'loading'
    pending = api
      .get<Settings>(settingsPath)
      .then(
        (result) => {
          settings.value = withDefaults(result)
          status.value = 'ready'
        },
        (error: unknown) => {
          if (status.value !== 'ready') status.value = 'error'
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

  /**
   * Saves a changed copy (`change` edits a deep clone). Rejects with SettingsConflictError
   * when another tab saved first (the newer settings are loaded), or with ApiError.
   */
  async function update(change: (draft: Settings) => void): Promise<Settings> {
    const draft = structuredClone(settings.value) as Settings
    change(draft)
    saving.value = true
    try {
      const result = await api.put<Settings>(settingsPath, draft)
      settings.value = withDefaults(result)
      status.value = 'ready'
      return settings.value
    } catch (error) {
      if (isApiError(error, CodeConflict)) {
        await load().catch(() => {})
        throw new SettingsConflictError('settings changed elsewhere')
      }
      throw error
    } finally {
      saving.value = false
    }
  }

  onSettingsChanged((version) => {
    if (version > settings.value.version) void load().catch(() => {})
  })

  return { settings, status, saving, load, ensureLoaded, update }
})
