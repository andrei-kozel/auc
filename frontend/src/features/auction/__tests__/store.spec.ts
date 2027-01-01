import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { emitAuctionAnnouncement, setRealtimeClient } from '@/shared/api/ws'
import { deferred, json, mockApi, mockFetch } from '@/__tests__/fetchMock'
import { useAuctionStore } from '../store'
import { createFakeRealtime, type FakeRealtimeClient } from '../__fixtures__/fakeRealtime'
import { bid, header, lot, meta, state } from '../__fixtures__/builders'
import type { AuctionSummary, LiveEvent } from '@/shared/api/contract'

const summary: AuctionSummary = {
  id: 'auc-1',
  name: 'Friday games night',
  type: 'games',
  typeLabel: '',
  status: 'live',
  createdAt: '2026-11-21T19:00:00Z',
}

let fake: FakeRealtimeClient

beforeEach(() => {
  setActivePinia(createPinia())
  fake = createFakeRealtime()
  setRealtimeClient(fake)
})

afterEach(() => {
  // Stores of earlier tests would otherwise keep listening to announcements.
  useAuctionStore().$dispose()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const renamed = (seq: number, name: string): LiveEvent => ({
  seq,
  type: 'LotRenamed',
  at: '',
  actor: { kind: 'streamer' },
  ops: [{ op: 'lot.update', header: header(lot('l1', 1, 'A', [bid('b1', 100)]), { name }) }],
})

describe('auction store', () => {
  it('load(): no live auction → phase none, nothing subscribed', async () => {
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: null }) })
    const store = useAuctionStore()
    await store.load()
    expect(store.phase).toBe('none')
    expect(fake.subscriptions.size).toBe(0)
  })

  it('load(): follows the live auction, goes live on the snapshot and applies events', async () => {
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    expect(store.phase).toBe('loading')
    expect(fake.log).toEqual([{ auctionId: 'auc-1', afterSeq: undefined }])

    fake.snapshot('auc-1', state({ seq: 3, lots: [lot('l1', 1, 'A', [bid('b1', 100)])] }))
    expect(store.phase).toBe('live')
    expect(store.orderedLots.map((l) => l.name)).toEqual(['A'])
    expect(store.totalAmount).toBe(100)

    const before = store.live
    fake.events('auc-1', [renamed(4, 'Alpha')])
    expect(store.live).not.toBe(before)
    expect(store.live?.seq).toBe(4)
    expect(store.orderedLots[0]?.name).toBe('Alpha')
  })

  it('switches to ended when the auction meta says so', async () => {
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 3 }))
    fake.events('auc-1', [
      {
        seq: 4,
        type: 'AuctionEnded',
        at: '',
        actor: { kind: 'streamer' },
        ops: [
          { op: 'auction', auction: meta({ status: 'ended', endedAt: '2026-11-21T20:00:00Z' }) },
        ],
      },
    ])
    expect(store.phase).toBe('ended')
    expect(store.current?.status).toBe('ended')
    expect(store.isLive).toBe(false)
  })

  it('re-subscribes for a fresh snapshot when events do not follow its seq', async () => {
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 3, lots: [lot('l1', 1, 'A', [bid('b1', 100)])] }))
    fake.events('auc-1', [renamed(6, 'Gap')])
    expect(fake.log).toHaveLength(2)
    expect(fake.log[1]).toEqual({ auctionId: 'auc-1', afterSeq: undefined })
    expect(store.orderedLots[0]?.name).toBe('A')
  })

  it('retries a transient subscribe error with afterSeq; a hard error stops', async () => {
    vi.useFakeTimers()
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 7 }))
    fake.error('auc-1', { code: 'unavailable', message: 'draining' })
    expect(fake.log).toHaveLength(1)
    await vi.advanceTimersByTimeAsync(1500)
    expect(fake.log[1]).toEqual({ auctionId: 'auc-1', afterSeq: 7 })

    fake.error('auc-1', { code: 'auction_not_found', message: 'no' })
    expect(store.phase).toBe('error')
    expect(store.failure).toMatchObject({ code: 'auction_not_found' })
    expect(fake.subscriptions.size).toBe(0)
  })

  it('ignores frames of a subscription it already left', async () => {
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    const old = fake.subscriptions.get('auc-1')?.subscriber
    store.leave()
    old?.onSnapshot(state({ seq: 2 }), 2)
    expect(store.live).toBeNull()
    expect(store.phase).toBe('idle')
  })

  it('create(): posts and follows the new auction', async () => {
    const { requests } = mockApi({ 'POST /api/v1/auctions': () => json(201, summary) })
    const store = useAuctionStore()
    await store.create({ name: 'Friday games night', type: 'games' })
    expect(requests[0]?.body).toEqual({ name: 'Friday games night', type: 'games' })
    expect(store.phase).toBe('loading')
    expect(fake.subscriptions.has('auc-1')).toBe(true)
  })

  it('send(): posts the command to the followed auction', async () => {
    const { requests } = mockApi({
      'GET /api/v1/auctions/current': () => json(200, { auction: summary }),
      'POST /api/v1/auctions/auc-1/commands': () => json(200, { seq: 5, firstSeq: 4 }),
    })
    const store = useAuctionStore()
    await store.load()
    await expect(store.send('lot.add', { name: 'A', amount: 100 })).resolves.toEqual({
      seq: 5,
      firstSeq: 4,
    })
    expect(requests[1]?.body).toMatchObject({
      type: 'lot.add',
      payload: { name: 'A', amount: 100 },
    })
  })

  it('derived values: chance, leader, contributors, bid count', async () => {
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot(
      'auc-1',
      state({
        seq: 2,
        lots: [
          lot('l1', 1, 'A', [
            bid('b1', 100, { participantId: 'p1', nickname: 'one' }),
            bid('b2', 50, { participantId: 'p2', nickname: 'two' }),
            bid('b3', 50, { participantId: 'p1', nickname: 'one' }),
          ]),
          lot('l2', 2, 'B', [bid('b4', 100)]),
        ],
        pending: [bid('q1', 5)],
      }),
    )
    expect(store.leaderId).toBe('l1')
    expect(store.chance('l1')).toBeCloseTo(66.666, 2)
    expect(store.contributors('l1')).toEqual([
      { participantId: 'p1', nickname: 'one', amount: 150, bids: 2, staff: false },
      { participantId: 'p2', nickname: 'two', amount: 50, bids: 1, staff: false },
    ])
    expect(store.bidCount).toBe(5)
  })

  it('re-subscribes for a snapshot when ops cannot be applied (not only on gaps)', async () => {
    const report = vi.fn<(error: unknown) => void>()
    vi.stubGlobal('reportError', report)
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 3 }))
    const broken = { id: 'x', bids: 5 } as unknown as ReturnType<typeof lot>
    fake.events('auc-1', [
      {
        seq: 4,
        type: 'X',
        at: '',
        actor: { kind: 'system' },
        ops: [{ op: 'lot.add', lot: broken }],
      },
    ])
    expect(report).toHaveBeenCalled()
    expect(fake.log).toEqual([
      { auctionId: 'auc-1', afterSeq: undefined },
      { auctionId: 'auc-1', afterSeq: undefined },
    ])
    expect(store.live?.seq).toBe(3)
  })

  it('does not follow an auction when the user left before load() answered', async () => {
    const answer = deferred<Response>()
    mockFetch(() => answer.promise)
    const store = useAuctionStore()
    const loading = store.load()
    store.leave()
    answer.resolve(json(200, { auction: summary }))
    await loading
    expect(fake.subscriptions.size).toBe(0)
    expect(store.phase).toBe('idle')
  })

  it('backs off between transient re-subscribes', async () => {
    vi.useFakeTimers()
    vi.spyOn(Math, 'random').mockReturnValue(0.999)
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 7 }))
    const waits: number[] = []
    for (let i = 0; i < 4; i++) {
      const before = fake.log.length
      fake.error('auc-1', { code: 'unavailable', message: 'x' })
      let waited = 0
      while (fake.log.length === before) {
        await vi.advanceTimersByTimeAsync(100)
        waited += 100
      }
      waits.push(waited)
    }
    expect(waits[3]).toBeGreaterThan(waits[0]!)
    vi.restoreAllMocks()
  })

  it('never re-subscribes faster than once a second (server subscribe limit)', async () => {
    vi.useFakeTimers()
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 3, lots: [lot('l1', 1, 'A', [bid('b1', 100)])] }))
    fake.events('auc-1', [renamed(9, 'Gap')])
    expect(fake.log).toHaveLength(2)
    fake.snapshot('auc-1', state({ seq: 3, lots: [lot('l1', 1, 'A', [bid('b1', 100)])] }))
    fake.events('auc-1', [renamed(9, 'Gap again')])
    expect(fake.log).toHaveLength(2)
    await vi.advanceTimersByTimeAsync(1000)
    expect(fake.log).toHaveLength(3)
  })

  it('a deferred snapshot re-subscribe stops applying events to the broken state (M23)', async () => {
    vi.useFakeTimers()
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 3, lots: [lot('l1', 1, 'A', [bid('b1', 100)])] }))
    fake.events('auc-1', [renamed(9, 'Gap')]) // first re-subscribe goes out at once
    fake.snapshot('auc-1', state({ seq: 3, lots: [lot('l1', 1, 'A', [bid('b1', 100)])] }))
    fake.events('auc-1', [renamed(9, 'Gap again')]) // within 1 s: deferred
    expect(fake.subscriptions.size).toBe(0)
    fake.events('auc-1', [renamed(4, 'Late')])
    expect(store.orderedLots[0]?.name).toBe('A')
    await vi.advanceTimersByTimeAsync(1000)
    expect(fake.log).toHaveLength(3)
    expect(fake.subscriptions.size).toBe(1)
  })

  it('a healthy frame cancels a pending retry (M23)', async () => {
    vi.useFakeTimers()
    mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 3 }))
    fake.error('auc-1', { code: 'unavailable', message: 'x' })
    fake.snapshot('auc-1', state({ seq: 4 }))
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fake.log).toHaveLength(1)
    expect(store.live?.seq).toBe(4)
  })

  it('a load() answering after create() does not drop the new auction (H10)', async () => {
    const current = deferred<Response>()
    mockFetch((request) => (request.method === 'POST' ? json(201, summary) : current.promise))
    const store = useAuctionStore()
    const loading = store.load()
    await store.create({ name: 'Friday games night', type: 'games' })
    expect(fake.subscriptions.has('auc-1')).toBe(true)
    current.resolve(json(200, { auction: null }))
    await loading
    expect(store.current?.id).toBe('auc-1')
    expect(store.phase).toBe('loading')
    expect(fake.subscriptions.has('auc-1')).toBe(true)
  })

  it('does not subscribe when the user left while create() was out (H10)', async () => {
    const created = deferred<Response>()
    mockFetch(() => created.promise)
    const store = useAuctionStore()
    const creating = store.create({ name: 'Friday games night', type: 'games' })
    store.leave()
    created.resolve(json(201, summary))
    await expect(creating).resolves.toMatchObject({ id: 'auc-1' })
    expect(fake.subscriptions.size).toBe(0)
    expect(store.phase).toBe('idle')
  })

  it('a disposed store stops listening and following (M21)', async () => {
    const { requests } = mockApi({
      'GET /api/v1/auctions/current': () => json(200, { auction: summary }),
    })
    const store = useAuctionStore()
    store.follow(summary)
    expect(fake.subscriptions.size).toBe(1)
    store.$dispose()
    expect(fake.subscriptions.size).toBe(0)
    emitAuctionAnnouncement({ auctionId: 'auc-2', status: 'live' })
    expect(requests).toHaveLength(0)
  })

  it('a failed create() does not strand an in-flight load() in loading (review)', async () => {
    const current = deferred<Response>()
    mockFetch((request) =>
      request.method === 'POST'
        ? json(409, { code: 'live_auction_exists', message: 'x' })
        : current.promise,
    )
    const store = useAuctionStore()
    const loading = store.load()
    await expect(store.create({ name: 'x', type: 'games' })).rejects.toBeDefined()
    current.resolve(json(200, { auction: summary }))
    await loading
    expect(store.current?.id).toBe('auc-1')
    expect(fake.subscriptions.has('auc-1')).toBe(true)
  })
})
