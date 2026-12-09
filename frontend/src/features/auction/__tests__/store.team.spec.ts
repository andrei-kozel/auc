import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { effectScope } from 'vue'
import { emitAccess, emitTeam, setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi } from '@/__tests__/fetchMock'
import { useAuctionStore } from '../store'
import { useCapabilities } from '../useCapabilities'
import { createFakeRealtime, type FakeRealtimeClient } from '../__fixtures__/fakeRealtime'
import { bid, lot, state } from '../__fixtures__/builders'
import type { AuctionSummary, TeamMember, Viewer } from '@/shared/api/contract'

const summary: AuctionSummary = {
  id: 'auc-1',
  name: 'Friday games night',
  type: 'games',
  typeLabel: '',
  status: 'live',
  createdAt: '2026-11-21T19:00:00Z',
}

const team: TeamMember[] = [
  { userId: 'u-alice', name: 'Alice', role: 'streamer' },
  { userId: 'u-bob', name: 'Bob', role: 'moderator' },
]
const helper: Viewer = { role: 'moderator', permissions: ['placeBids', 'editLots', 'groupLots'] }

let fake: FakeRealtimeClient

beforeEach(() => {
  setActivePinia(createPinia())
  fake = createFakeRealtime()
  setRealtimeClient(fake)
  mockApi({ 'GET /api/v1/auctions/current': () => json(200, { auction: summary }) })
})

afterEach(() => {
  useAuctionStore().$dispose()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

/** A store following auc-1 as Bob (a helper of Alice). */
async function asModerator() {
  const store = useAuctionStore()
  await store.load()
  fake.snapshot('auc-1', state({ seq: 3, viewer: helper, team }))
  return store
}

describe('auction store: viewer and team (M4-03)', () => {
  it('keeps the viewer and the team of a snapshot', async () => {
    const store = await asModerator()
    expect(store.live?.viewer).toEqual(helper)
    expect(store.live?.team).toEqual(team)
    expect(store.viewer).toEqual(helper)
    expect(store.team).toEqual(team)
  })

  it('a snapshot without them (Grants off) means the streamer: everything allowed', async () => {
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', state({ seq: 3 }))
    expect(store.viewer).toBeUndefined()
    expect(store.team).toEqual([])
    expect(store.canRefund).toBe(true)
  })

  it('a reset op keeps the viewer and the team it does not carry', async () => {
    const store = await asModerator()
    fake.events('auc-1', [
      {
        seq: 4,
        type: 'RolledBack',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'reset', state: state({ seq: 4, lots: [lot('l1', 1, 'A', [bid('b1', 5)])] }) }],
      },
    ])
    expect(store.orderedLots.map((l) => l.name)).toEqual(['A'])
    expect(store.live?.viewer).toEqual(helper)
    expect(store.live?.team).toEqual(team)
  })

  it('other ops keep them too', async () => {
    const store = await asModerator()
    fake.events('auc-1', [
      {
        seq: 4,
        type: 'LotAdded',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'lot.add', lot: lot('l1', 1, 'A') }],
      },
    ])
    expect(store.live?.seq).toBe(4)
    expect(store.live?.viewer).toEqual(helper)
    expect(store.live?.team).toEqual(team)
  })

  it('a team message for the board’s auction replaces the team; another auction’s does not', async () => {
    const store = await asModerator()
    const next: TeamMember[] = [{ userId: 'u-alice', name: 'Alice', role: 'streamer' }]
    emitTeam({ auctionId: 'auc-9', team: next })
    expect(store.team).toEqual(team)
    emitTeam({ auctionId: 'auc-1', team: next })
    expect(store.team).toEqual(next)
    expect(store.live?.viewer).toEqual(helper)
  })

  it('access with new permissions for the board’s streamer updates the viewer', async () => {
    const store = await asModerator()
    expect(store.canRefund).toBe(false)
    emitAccess({
      streamerId: 'u-alice',
      role: 'moderator',
      permissions: ['placeBids', 'refunds'],
      preset: 'custom',
    })
    expect(store.viewer).toEqual({ role: 'moderator', permissions: ['placeBids', 'refunds'] })
    expect(store.canRefund).toBe(true)
    expect(store.phase).toBe('live')
  })

  it('access from another streamer changes nothing', async () => {
    const store = await asModerator()
    emitAccess({ streamerId: 'u-carol', role: 'none', permissions: [] })
    emitAccess({ streamerId: 'u-carol', role: 'moderator', permissions: ['refunds'] })
    expect(store.viewer).toEqual(helper)
    expect(store.phase).toBe('live')
  })

  it('access role none for the board’s streamer → phase forbidden, unsubscribed, no retry', async () => {
    vi.useFakeTimers()
    const store = await asModerator()
    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    expect(store.phase).toBe('forbidden')
    expect(store.failure).toMatchObject({ code: 'forbidden' })
    expect(store.live).toBeNull()
    expect(fake.subscriptions.size).toBe(0)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fake.log).toHaveLength(1)
    expect(store.phase).toBe('forbidden')
  })

  it('a forbidden subscription error → phase forbidden with no retry', async () => {
    vi.useFakeTimers()
    const store = await asModerator()
    fake.error('auc-1', { code: 'forbidden', message: 'revoked' })
    expect(store.phase).toBe('forbidden')
    expect(store.failure).toMatchObject({ code: 'forbidden' })
    expect(store.live).toBeNull()
    expect(fake.subscriptions.size).toBe(0)
    await vi.advanceTimersByTimeAsync(60_000)
    expect(fake.log).toHaveLength(1)
    // A later team or access message for it is ignored.
    emitTeam({ auctionId: 'auc-1', team })
    expect(store.live).toBeNull()
  })

  it('a forbidden refusal before any snapshot is forbidden too', async () => {
    const store = useAuctionStore()
    await store.load()
    fake.error('auc-1', { code: 'forbidden', message: '' })
    expect(store.phase).toBe('forbidden')
  })

  it('useCapabilities() follows the store’s viewer', async () => {
    const store = await asModerator()
    const scope = effectScope()
    const caps = scope.run(() => useCapabilities())
    if (!caps) throw new Error('no capabilities')
    expect(caps.can('editLots')).toBe(true)
    expect(caps.can('refunds')).toBe(false)
    expect(caps.canCommand('lot.add')).toBe(true)
    expect(caps.canCommand('lot.add', { amount: true })).toBe(false)
    expect(caps.canCommand('timer.start')).toBe(false)

    emitAccess({
      streamerId: 'u-alice',
      role: 'moderator',
      permissions: ['timer'],
      preset: 'custom',
    })
    expect(caps.canCommand('timer.start')).toBe(true)
    expect(caps.can('editLots')).toBe(false)

    store.leave()
    // No auction (no viewer): the streamer's own board allows everything.
    expect(caps.can('refunds')).toBe(true)
    scope.stop()
  })
})
