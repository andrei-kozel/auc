import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { json, mockApi } from '@/__tests__/fetchMock'
import { SettingsConflictError, defaultSettings, useSettingsStore, withDefaults } from '../store'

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
})
