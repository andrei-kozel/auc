/**
 * The streamer's server-side settings (M1 design §8.1): timer rules, auction display,
 * custom auction types, the wheel (M2 design §7.2, M7 wheels §6) and how bids arrive (M3 design §7.2). Loaded once, refetched when another tab or browser changes them (the
 * `settings` realtime message), saved with optimistic concurrency on `version`.
 */
import { defineStore } from 'pinia'
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { api, isApiError } from '@/shared/api/http'
import { CodeConflict } from '@/shared/api/generated/dto'
import { onSettingsChanged } from '@/shared/api/ws'
import type { DisplayView, Settings } from '@/shared/api/contract'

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
      format: 'normal',
      group: 2,
      show: 10,
      roundMs: 5_000,
      autoNext: true,
      hideOut: false,
      verifiable: false,
    },
    // M3-04 (m3-design §7.2, decided): match a lot by name, else wait in the queue.
    bids: { autoAdd: 'whenMatches', nameFrom: 'message' },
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

/**
 * Three-way merge for "Keep my changes": `theirs` (the newer settings) plus only the fields this
 * draft changed since `base` (the version it was edited from). Plain objects merge per field,
 * anything else (numbers, strings, arrays such as the custom types) counts as one value. Where
 * both sides changed a field, `mine` wins: that is what keeping my changes means. The result
 * carries `theirs`' version, so saving it is not refused as stale.
 */
export function mergeSettings(base: Settings, mine: Settings, theirs: Settings): Settings {
  const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b)
  const merge = (b: unknown, m: unknown, t: unknown): unknown => {
    if (isPlain(b) && isPlain(m) && isPlain(t)) {
      const out: Plain = { ...t }
      for (const key of new Set([...Object.keys(m), ...Object.keys(b)])) {
        if (!(key in m)) continue
        out[key] = merge(b[key], m[key], t[key])
      }
      return out
    }
    return same(m, b) ? t : m
  }
  const merged = merge(base, mine, theirs) as Settings
  return JSON.parse(JSON.stringify({ ...merged, version: theirs.version })) as Settings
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
  /**
   * The display settings of the streamer whose board this user moderates right now (M4-08,
   * PD-15: their Hide amounts and Show chances apply on moderators' screens too); null on the
   * user's own pages. Set by the moderator view, never saved.
   */
  const moderatedDisplay = shallowRef<DisplayView | null>(null)
  /**
   * Whether amounts and chances are hidden right now: the setting, and also while the settings are
   * not known (still loading, or failed to load), so a blind auction never shows its numbers by
   * accident. On a moderated board the streamer's setting decides (PD-15). Every screen reads
   * this, never `display.hideAmounts` directly.
   */
  const effectiveHideAmounts = computed(() =>
    moderatedDisplay.value
      ? moderatedDisplay.value.hideAmounts
      : status.value !== 'ready' || settings.value.display.hideAmounts,
  )
  let pending: Promise<void> | null = null
  /** Saves run one after another, so each starts from the version the previous one produced. */
  let queue: Promise<unknown> = Promise.resolve()
  let inFlight = 0
  /** Bumped by reset(): answers to requests from before it belong to another session. */
  let epoch = 0

  /**
   * Takes settings from the server unless they are older than what the store holds (versions
   * only grow): a slow GET must not undo a save that finished while it was out.
   */
  function accept(result: Settings): void {
    const next = withDefaults(result)
    if (status.value === 'ready' && next.version < settings.value.version) return
    settings.value = next
    status.value = 'ready'
  }

  function load(): Promise<void> {
    if (pending) return pending
    if (status.value !== 'ready') status.value = 'loading'
    const mine = epoch
    const request = api
      .get<Settings>(settingsPath)
      .then(
        (result) => {
          if (mine === epoch) accept(result)
        },
        (error: unknown) => {
          if (mine !== epoch) return
          if (status.value !== 'ready') status.value = 'error'
          throw error
        },
      )
      .finally(() => {
        if (pending === request) pending = null
      })
    pending = request
    return request
  }

  async function ensureLoaded(): Promise<void> {
    if (status.value === 'ready') return
    await load()
  }

  /** Runs `put` after any save in flight; `saving` stays true until the last one is done. */
  function enqueue(put: () => Promise<Settings>): Promise<Settings> {
    inFlight += 1
    saving.value = true
    const run = queue.then(put, put).finally(() => {
      inFlight -= 1
      saving.value = inFlight > 0
    })
    queue = run.catch(() => {})
    return run
  }

  async function put(body: Settings): Promise<Settings> {
    const mine = epoch
    try {
      const result = await api.put<Settings>(settingsPath, body)
      // Logged out meanwhile: the answer belongs to the old session, not to this store.
      if (mine !== epoch) return withDefaults(result)
      accept(result)
      return settings.value
    } catch (error) {
      if (mine === epoch && isApiError(error, CodeConflict)) {
        await load().catch(() => {})
        throw new SettingsConflictError('settings changed elsewhere')
      }
      throw error
    }
  }

  /**
   * Saves a changed copy of the current settings (`change` edits a deep clone, taken when the
   * save starts). Rejects with SettingsConflictError when another tab saved first (the newer
   * settings are loaded), or with ApiError.
   */
  function update(change: (draft: Settings) => void): Promise<Settings> {
    return enqueue(() => {
      const draft = structuredClone(settings.value) as Settings
      change(draft)
      return put(draft)
    })
  }

  /**
   * Saves a whole draft with the version it was edited from, so a draft older than the stored
   * settings is refused (409 → SettingsConflictError) instead of overwriting them.
   */
  function save(draft: Settings): Promise<Settings> {
    // A JSON copy: the draft may be a reactive proxy, which structuredClone refuses.
    const body = JSON.parse(JSON.stringify(draft)) as Settings
    return enqueue(() => put(body))
  }

  /**
   * Forgets the signed-in user's settings (logout, session ended; M3 review M17). Without it the
   * next account's settings would be refused as older (versions only grow per account), and its
   * screens would show the previous account's settings until a reload. Answers to requests made
   * before the reset are dropped.
   */
  function reset(): void {
    epoch += 1
    pending = null
    settings.value = defaultSettings()
    status.value = 'idle'
    moderatedDisplay.value = null
  }

  /** The moderator view shows `display` (a streamer's, PD-15) until called with null. */
  function setModeratedDisplay(display: DisplayView | null): void {
    moderatedDisplay.value = display
  }

  const stopListening = onSettingsChanged((version) => {
    if (version > settings.value.version) void load().catch(() => {})
  })
  onScopeDispose(stopListening)

  return {
    settings,
    status,
    saving,
    effectiveHideAmounts,
    moderatedDisplay,
    setModeratedDisplay,
    load,
    ensureLoaded,
    update,
    save,
    reset,
  }
})
