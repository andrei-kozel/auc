import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope, nextTick } from 'vue'
import { deferred, json, mockApi, noContent } from '@/__tests__/fetchMock'
import { setRealtimeClient } from '@/shared/api/ws'
import type { Me } from '@/shared/api/generated/dto'
import type { Settings } from '@/shared/api/contract'
import { useAuthStore } from '@/features/auth/store'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import { defaultSettings, useSettingsStore } from '@/features/settings/store'
import { useOwnWheelStore } from '@/features/wheel/store'
import { useSignOutReset } from '../useSignOutReset'

const me = (id: string): Me => ({
  user: { id, displayName: id, role: 'user' },
  streamer: { handle: `${id}_live` },
})

const withVersion = (version: number, hideAmounts: boolean): Settings => ({
  ...defaultSettings(),
  version,
  display: { ...defaultSettings().display, hideAmounts },
})

beforeEach(() => {
  setActivePinia(createPinia())
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
})

describe('settings follow the signed-in account (M3 review M17)', () => {
  it("a second account's lower version is not refused after the first logs out", async () => {
    let user = 'a'
    mockApi({
      'GET /api/v1/me': () => json(200, me(user)),
      'GET /api/v1/settings': () =>
        json(200, user === 'a' ? withVersion(9, true) : withVersion(2, false)),
      'POST /api/v1/auth/logout': () => noContent(),
    })
    const scope = effectScope()
    scope.run(() => useSignOutReset())
    const auth = useAuthStore()
    const settings = useSettingsStore()
    await auth.ensureLoaded()
    await settings.ensureLoaded()
    expect(settings.settings.version).toBe(9)

    await auth.logout()
    await nextTick()
    expect(settings.status).toBe('idle')
    expect(settings.settings).toEqual(defaultSettings())
    expect(settings.effectiveHideAmounts).toBe(true) // unknown settings stay masked

    user = 'b'
    await auth.fetchMe()
    await settings.ensureLoaded()
    expect(settings.settings.version).toBe(2)
    expect(settings.settings.display.hideAmounts).toBe(false)
    scope.stop()
  })
})

describe('the own wheel list follows the signed-in account', () => {
  it("logout forgets the list, and the next account's failed load never shows it", async () => {
    let user = 'a'
    mockApi({
      'GET /api/v1/me': () => json(200, me(user)),
      'GET /api/v1/wheel': () =>
        user === 'a'
          ? json(200, { version: 4, items: [{ name: 'Secret', amount: 1 }], spin: null })
          : json(503, { code: 'unavailable', message: 'x' }),
      'POST /api/v1/auth/logout': () => noContent(),
    })
    const scope = effectScope()
    scope.run(() => useSignOutReset())
    const auth = useAuthStore()
    const own = useOwnWheelStore()
    await auth.ensureLoaded()
    await own.load()
    expect(own.items).toEqual([{ name: 'Secret', amount: 1 }])

    await auth.logout()
    await nextTick()
    expect(own.items).toEqual([])
    expect(own.phase).toBe('idle')

    user = 'b'
    await auth.fetchMe()
    await expect(own.load()).rejects.toMatchObject({ code: 'unavailable' })
    expect(own.phase).toBe('error')
    expect(own.items).toEqual([])
    scope.stop()
  })

  it('drops a load and a save that were out before the reset', async () => {
    const get = deferred<Response>()
    const put = deferred<Response>()
    let gets = 0
    mockApi({
      'GET /api/v1/wheel': () =>
        gets++ === 0
          ? json(200, { version: 1, items: [], spin: null })
          : (get.promise as unknown as Response),
      'PUT /api/v1/wheel': () => put.promise as unknown as Response,
    })
    const own = useOwnWheelStore()
    await own.load()
    own.setItems([{ name: 'Mine', amount: 1 }])
    const saving = own.flush()
    const loading = own.load()
    own.reset()
    put.resolve(json(200, { version: 2, items: [{ name: 'Mine', amount: 1 }], spin: null }))
    get.resolve(json(200, { version: 2, items: [{ name: 'Mine', amount: 1 }], spin: null }))
    await saving
    await loading
    expect(own.version).toBe(0)
    expect(own.items).toEqual([])
    expect(own.saving).toBe(false)
    expect(own.phase).toBe('idle')
  })
})

describe('settings store reset()', () => {
  it("drops a GET that was out before it (the old account's settings)", async () => {
    const answer = deferred<Response>()
    mockApi({ 'GET /api/v1/settings': () => answer.promise })
    const store = useSettingsStore()
    const load = store.load()
    store.reset()
    answer.resolve(json(200, withVersion(9, true)))
    await load
    expect(store.status).toBe('idle')
    expect(store.settings.version).toBe(0)
  })

  it('drops a failure of a GET that was out before it', async () => {
    const answer = deferred<Response>()
    mockApi({ 'GET /api/v1/settings': () => answer.promise })
    const store = useSettingsStore()
    const load = store.load()
    store.reset()
    answer.resolve(json(401, { code: 'unauthorized', message: 'x' }))
    await expect(load).resolves.toBeUndefined()
    expect(store.status).toBe('idle')
  })

  it('does not take the answer of a save that was out before it', async () => {
    const answer = deferred<Response>()
    mockApi({
      'GET /api/v1/settings': () => json(200, withVersion(1, false)),
      'PUT /api/v1/settings': () => answer.promise,
    })
    const store = useSettingsStore()
    await store.ensureLoaded()
    const save = store.update((draft) => {
      draft.display.hideAmounts = true
    })
    await Promise.resolve()
    store.reset()
    answer.resolve(json(200, withVersion(2, true)))
    await save
    expect(store.status).toBe('idle')
    expect(store.settings.version).toBe(0)
  })
})
