import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import { emitAccess, emitModeratedChange } from '@/shared/api/ws'
import { reloadThrottle } from '@/shared/lib/reloader'
import { json, lastOf, mockApi, noContent } from '@/__tests__/fetchMock'
import { moderating } from '../__fixtures__/moderating'
import { useModerationStore } from '../store'

/** M4-08: the streamers the user moderates (`GET /moderating`) and how they stay current. */

const throttle = reloadThrottle.ms

beforeEach(() => {
  setActivePinia(createPinia())
  reloadThrottle.ms = 0
})

afterEach(() => {
  useModerationStore().$dispose()
  reloadThrottle.ms = throttle
  vi.unstubAllGlobals()
})

describe('moderation store', () => {
  it('loads the list once for ensureLoaded and finds a streamer by handle', async () => {
    const api = mockApi({
      'GET /api/v1/moderating': () => json(200, { items: [moderating()] }),
    })
    const store = useModerationStore()
    await store.ensureLoaded()
    await store.ensureLoaded()
    expect(api.requests).toHaveLength(1)
    expect(store.status).toBe('ready')
    expect(store.moderatesAnyone).toBe(true)
    expect(store.byHandle('ALICE')?.streamerId).toBe('u-alice')
    expect(store.byHandle('bob')).toBeUndefined()
  })

  it('a failed first load is an error the caller sees', async () => {
    mockApi({ 'GET /api/v1/moderating': () => json(503, { code: 'unavailable', message: '' }) })
    const store = useModerationStore()
    await expect(store.load()).rejects.toMatchObject({ status: 503 })
    expect(store.status).toBe('error')
    expect(store.moderatesAnyone).toBe(false)
  })

  it('leave deletes the grant and drops the row', async () => {
    const api = mockApi({
      'GET /api/v1/moderating': () =>
        json(200, {
          items: [moderating(), moderating({ streamerId: 'u-bob', streamerHandle: 'bob' })],
        }),
      'DELETE /api/v1/moderating/u-alice': () => noContent(),
    })
    const store = useModerationStore()
    await store.load()
    await store.leave('u-alice')
    expect(lastOf(api.requests)).toMatchObject({
      method: 'DELETE',
      url: '/api/v1/moderating/u-alice',
    })
    expect(store.items.map((i) => i.streamerHandle)).toEqual(['bob'])
  })

  it('access messages update permissions, drop ended grants and fetch new ones', async () => {
    let items = [moderating()]
    const api = mockApi({ 'GET /api/v1/moderating': () => json(200, { items }) })
    const store = useModerationStore()
    await store.load()

    emitAccess({
      streamerId: 'u-alice',
      role: 'moderator',
      permissions: ['placeBids', 'timer'],
      preset: 'custom',
    })
    expect(store.byHandle('alice')).toMatchObject({
      permissions: ['placeBids', 'timer'],
      preset: 'custom',
    })

    // A grant not in the list (accepted in another tab): the list is read again.
    items = [moderating(), moderating({ streamerId: 'u-bob', streamerHandle: 'bob' })]
    emitAccess({ streamerId: 'u-bob', role: 'moderator', permissions: ['placeBids'] })
    await flushPromises()
    expect(api.requests.length).toBeGreaterThanOrEqual(2)
    expect(store.byHandle('bob')).toBeDefined()

    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    expect(store.byHandle('alice')).toBeUndefined()
  })

  it('a moderated streamer’s auction or settings message refetches the list (PD-15)', async () => {
    let display = { hideAmounts: false, showChances: true, pinning: true }
    const api = mockApi({
      'GET /api/v1/moderating': () => json(200, { items: [moderating({ display })] }),
    })
    const store = useModerationStore()
    await store.load()
    display = { hideAmounts: true, showChances: false, pinning: true }
    emitModeratedChange({ streamerId: 'u-alice', type: 'settings', version: 7 })
    await flushPromises()
    expect(api.requests).toHaveLength(2)
    expect(store.byHandle('alice')?.display.hideAmounts).toBe(true)
  })

  it('ignores messages before anything was loaded, and forgets the list on reset', async () => {
    const api = mockApi({ 'GET /api/v1/moderating': () => json(200, { items: [moderating()] }) })
    const store = useModerationStore()
    emitModeratedChange({ streamerId: 'u-alice', type: 'auction', auctionId: 'a', status: 'live' })
    await flushPromises()
    expect(api.requests).toHaveLength(0)
    await store.load()
    store.reset()
    expect(store.status).toBe('idle')
    expect(store.items).toEqual([])
  })
})
