import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises } from '@vue/test-utils'
import { emitAccess, emitAuctionAnnouncement, setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi } from '@/__tests__/fetchMock'
import type { TeamMember, Viewer } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { createFakeRealtime, type FakeRealtimeClient } from '../__fixtures__/fakeRealtime'
import { meta, state } from '../__fixtures__/builders'

/** M4-08: following a moderated streamer's auction by id (m4-design §8 "all"). */

const team: TeamMember[] = [
  { userId: 'u-alice', name: 'Alice', role: 'streamer' },
  { userId: 'u-bob', name: 'Bob', role: 'moderator' },
]
const helper: Viewer = { role: 'moderator', permissions: ['placeBids', 'editLots'] }
const alices = state({
  seq: 4,
  auction: meta({ id: 'auc-a', name: 'Alice live' }),
  viewer: helper,
  team,
})

let fake: FakeRealtimeClient

beforeEach(() => {
  setActivePinia(createPinia())
  fake = createFakeRealtime()
  setRealtimeClient(fake)
})

afterEach(() => {
  useAuctionStore().$dispose()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
})

describe('auction store: loadFor', () => {
  it('checks access with GET /auctions/{id}, then follows it over the socket', async () => {
    const api = mockApi({ 'GET /api/v1/auctions/auc-a': () => json(200, alices) })
    const store = useAuctionStore()
    const loading = store.loadFor('auc-a')
    expect(store.phase).toBe('loading')
    await loading
    expect(api.requests.map((r) => `${r.method} ${r.url}`)).toEqual(['GET /api/v1/auctions/auc-a'])
    expect(store.current?.name).toBe('Alice live')
    expect(fake.log).toEqual([{ auctionId: 'auc-a', afterSeq: undefined }])
    expect(store.phase).toBe('loading')

    fake.snapshot('auc-a', alices)
    expect(store.phase).toBe('live')
    expect(store.viewer).toEqual(helper)
  })

  it('a 403 means the grant is gone: phase forbidden, nothing followed', async () => {
    mockApi({
      'GET /api/v1/auctions/auc-a': () => json(403, { code: 'forbidden', message: 'no access' }),
    })
    const store = useAuctionStore()
    await expect(store.loadFor('auc-a')).rejects.toMatchObject({ code: 'forbidden' })
    expect(store.phase).toBe('forbidden')
    expect(store.live).toBeNull()
    expect(fake.subscriptions.size).toBe(0)
  })

  it('other failures are errors that can be retried', async () => {
    mockApi({
      'GET /api/v1/auctions/auc-a': () => json(404, { code: 'auction_not_found', message: '' }),
    })
    const store = useAuctionStore()
    await expect(store.loadFor('auc-a')).rejects.toMatchObject({ code: 'auction_not_found' })
    expect(store.phase).toBe('error')
    expect(store.failure?.code).toBe('auction_not_found')
  })

  it('an answer for an auction the user moved away from is dropped', async () => {
    let release!: () => void
    mockApi({
      'GET /api/v1/auctions/auc-a': () =>
        new Promise((resolve) => {
          release = () => resolve(json(200, alices))
        }),
    })
    const store = useAuctionStore()
    const loading = store.loadFor('auc-a')
    store.leave()
    release()
    await loading
    expect(store.phase).toBe('idle')
    expect(fake.subscriptions.size).toBe(0)
  })

  it('the user’s own new auction (another tab) does not replace a moderated board', async () => {
    const api = mockApi({ 'GET /api/v1/auctions/auc-a': () => json(200, alices) })
    const store = useAuctionStore()
    await store.loadFor('auc-a')
    fake.snapshot('auc-a', alices)
    emitAuctionAnnouncement({ auctionId: 'auc-own', status: 'live' })
    await flushPromises()
    expect(api.requests.some((r) => r.url.endsWith('/auctions/current'))).toBe(false)
    expect(store.current?.id).toBe('auc-a')
  })

  it('an access message ending the grant stops following (§6.2)', async () => {
    mockApi({ 'GET /api/v1/auctions/auc-a': () => json(200, alices) })
    const store = useAuctionStore()
    await store.loadFor('auc-a')
    fake.snapshot('auc-a', alices)
    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    expect(store.phase).toBe('forbidden')
    expect(fake.subscriptions.size).toBe(0)
  })
})
