import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { json, mockApi } from '@/__tests__/fetchMock'
import {
  SettingsConflictError,
  defaultSettings,
  mergeSettings,
  useSettingsStore,
  withDefaults,
} from '../store'

beforeEach(() => {
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('settings store', () => {
  it('fills missing fields with defaults', () => {
    const merged = withDefaults({ version: 3, timer: { stepMs: 30_000 }, display: null })
    expect(merged.version).toBe(3)
    expect(merged.timer.stepMs).toBe(30_000)
    expect(merged.timer.initialMs).toBe(600_000)
    expect(merged.display).toEqual(defaultSettings().display)
    expect(merged.auctionTypes).toEqual([])
  })

  it('keeps server fields the defaults lack (QA BUG-01: the centre image URL)', () => {
    const url = 'https://cdn.example.com/hub.png'
    const merged = withDefaults({
      ...defaultSettings(),
      wheel: { ...defaultSettings().wheel, centerImage: { kind: 'url', url } },
      future: { flag: true },
    })
    expect(merged.wheel.centerImage).toMatchObject({ kind: 'url', url })
    expect((merged as unknown as { future: unknown }).future).toEqual({ flag: true })
    // Nested defaults still fill what is missing.
    expect(withDefaults({ wheel: { dividing: 3 } }).wheel.duration).toEqual(
      defaultSettings().wheel.duration,
    )
  })

  it('loads, then PUTs the changed copy with its version', async () => {
    const saved = { ...defaultSettings(), version: 2 }
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version: 1 }),
      'PUT /api/v1/settings': () => json(200, saved),
    })
    const store = useSettingsStore()
    await store.ensureLoaded()
    expect(store.status).toBe('ready')
    await store.update((draft) => {
      draft.display.hideAmounts = true
    })
    expect(requests[1]?.body).toMatchObject({ version: 1, display: { hideAmounts: true } })
    expect(store.settings.version).toBe(2)
  })

  it('on 409 refetches and rejects with SettingsConflictError', async () => {
    let gets = 0
    mockApi({
      'GET /api/v1/settings': () => {
        gets += 1
        return json(200, { ...defaultSettings(), version: gets === 1 ? 1 : 5 })
      },
      'PUT /api/v1/settings': () => json(409, { code: 'conflict', message: 'stale', seq: 5 }),
    })
    const store = useSettingsStore()
    await store.load()
    await expect(store.update(() => {})).rejects.toBeInstanceOf(SettingsConflictError)
    expect(store.settings.version).toBe(5)
  })

  it('a slow GET that answers after a save does not undo it (M21)', async () => {
    let releaseGet: (() => void) | undefined
    let gets = 0
    mockApi({
      'GET /api/v1/settings': async () => {
        gets += 1
        if (gets === 2) await new Promise<void>((resolve) => (releaseGet = resolve))
        return json(200, { ...defaultSettings(), version: 1 })
      },
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 2 }),
    })
    const store = useSettingsStore()
    await store.load()
    const slow = store.load()
    await store.update((draft) => {
      draft.display.pinning = false
    })
    releaseGet?.()
    await slow
    expect(store.settings.version).toBe(2)
    expect(store.settings.display.pinning).toBe(false)
  })

  it('runs saves one after another, each from the previous result (M21)', async () => {
    let version = 1
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version }),
      'PUT /api/v1/settings': (r) => {
        const body = r.body as ReturnType<typeof defaultSettings>
        if (body.version !== version) return json(409, { code: 'conflict', message: 'stale' })
        version += 1
        return json(200, { ...body, version })
      },
    })
    const store = useSettingsStore()
    await store.load()
    const first = store.update((draft) => {
      draft.display.queueSort = 'newest'
    })
    const second = store.update((draft) => {
      draft.display.lotSort = 'number'
    })
    expect(store.saving).toBe(true)
    await first
    expect(store.saving).toBe(true)
    await second
    expect(store.saving).toBe(false)
    expect(
      requests
        .filter((r) => r.method === 'PUT')
        .map((r) => (r.body as { version: number }).version),
    ).toEqual([1, 2])
    expect(store.settings.display).toMatchObject({ queueSort: 'newest', lotSort: 'number' })
  })

  it('save(draft) sends the draft’s own version (H13)', async () => {
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version: 2 }),
      'PUT /api/v1/settings': () => json(409, { code: 'conflict', message: 'stale' }),
    })
    const store = useSettingsStore()
    await store.load()
    await expect(store.save({ ...defaultSettings(), version: 1 })).rejects.toBeInstanceOf(
      SettingsConflictError,
    )
    expect(requests.find((r) => r.method === 'PUT')?.body).toMatchObject({ version: 1 })
  })
})

describe('mergeSettings (Keep my changes)', () => {
  const base = { ...defaultSettings(), version: 1 }
  const with_ = (change: (s: ReturnType<typeof defaultSettings>) => void, version = 1) => {
    const copy = structuredClone({ ...base, version })
    change(copy)
    return copy
  }

  it('keeps the other tab’s change to a field this draft did not touch', () => {
    const mine = with_((s) => (s.display.pinning = false))
    const theirs = with_((s) => (s.timer.showTotalTime = true), 2)
    const merged = mergeSettings(base, mine, theirs)
    expect(merged.version).toBe(2)
    expect(merged.display.pinning).toBe(false)
    expect(merged.timer.showTotalTime).toBe(true)
  })

  it('takes mine where both changed the same field', () => {
    const mine = with_((s) => (s.timer.stepMs = 30_000))
    const theirs = with_((s) => (s.timer.stepMs = 120_000), 2)
    expect(mergeSettings(base, mine, theirs).timer.stepMs).toBe(30_000)
  })

  it('treats lists such as custom types as one value', () => {
    const mine = with_((s) => (s.auctionTypes = [{ id: 'a', name: 'A' }]))
    const theirs = with_((s) => (s.auctionTypes = [{ id: 'b', name: 'B' }]), 2)
    expect(mergeSettings(base, mine, theirs).auctionTypes).toEqual([{ id: 'a', name: 'A' }])
    const untouched = with_(() => {})
    expect(mergeSettings(base, untouched, theirs).auctionTypes).toEqual([{ id: 'b', name: 'B' }])
  })
})
