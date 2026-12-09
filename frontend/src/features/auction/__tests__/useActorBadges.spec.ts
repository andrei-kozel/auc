import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { nextTick } from 'vue'
import { setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi } from '@/__tests__/fetchMock'
import { useAuthStore } from '@/features/auth/store'
import type { AuctionState, EventActor, LiveEvent, Op, TeamMember } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { fromState } from '../ops'
import { badgeDurationMs, badgeFor, badgeTargets, useActorBadges } from '../useActorBadges'
import { createFakeRealtime, type FakeRealtimeClient } from '../__fixtures__/fakeRealtime'
import { bid, header, lot, state } from '../__fixtures__/builders'

/** M4-07 (m4-design §8, PD-18): who changed which lot or bid, for 5 s, never one's own. */

const team: TeamMember[] = [
  { userId: 'u-alice', name: 'Alice', role: 'streamer' },
  { userId: 'u-bob', name: 'Bob', role: 'moderator' },
  { userId: 'u-cat', name: 'Cat', role: 'moderator' },
]

const bob: EventActor = { kind: 'moderator', id: 'u-bob' }
const cat: EventActor = { kind: 'moderator', id: 'u-cat' }
const alice: EventActor = { kind: 'streamer', id: 'u-alice' }
const twitch: EventActor = { kind: 'integration' }
const system: EventActor = { kind: 'system' }

const base = (): AuctionState =>
  state({
    seq: 10,
    team,
    lots: [
      lot('l1', 1, 'Elden Ring', [bid('b1', 100)]),
      lot('l2', 2, 'Hades II', [bid('b2', 50)], { lockedBp: 2500, effective: 33 }),
    ],
    pending: [bid('q1', 10)],
  })

describe('badgeFor', () => {
  it('names a teammate, by the team', () => {
    expect(badgeFor(bob, 'u-alice', team)).toEqual({ name: 'Bob', kind: 'moderator' })
    expect(badgeFor(alice, 'u-bob', team)).toEqual({ name: 'Alice', kind: 'streamer' })
  })

  it('never for one’s own actions, system events or an actor without id', () => {
    expect(badgeFor(bob, 'u-bob', team)).toBeNull()
    expect(badgeFor(system, 'u-alice', team)).toBeNull()
    expect(badgeFor({ kind: 'moderator' }, 'u-alice', team)).toBeNull()
  })

  it('Twitch for an integration; no name for someone no longer on the team', () => {
    expect(badgeFor(twitch, 'u-alice', team)).toEqual({ name: null, kind: 'integration' })
    expect(badgeFor({ kind: 'moderator', id: 'u-gone' }, 'u-alice', team)).toEqual({
      name: null,
      kind: 'moderator',
    })
  })
})

describe('badgeTargets', () => {
  const before = fromState(base())
  const l1 = before.lots.l1!
  const l2 = before.lots.l2!

  it('collects lot ids from lot ops and both ids from bid.add', () => {
    const ops: Op[] = [
      { op: 'lot.add', index: 2, lot: lot('l3', 3, 'Frieren') },
      { op: 'lot.update', header: header(l1, { name: 'Elden Ring DLC' }) },
      { op: 'lot.remove', lotId: 'l9' },
      { op: 'bid.remove', bidId: 'q1' },
      { op: 'bid.add', where: 'l1', index: 1, bid: bid('q1', 10) },
      { op: 'bid.add', where: 'pending', index: 0, bid: bid('q2', 5) },
      { op: 'lot.order', lotIds: ['l2', 'l1'] },
      { op: 'timer', timer: base().timer },
    ]
    expect(badgeTargets(ops, before)).toEqual({
      lots: ['l3', 'l1', 'l9', 'l1'],
      bids: ['q1', 'q2'],
      queueBids: 1,
    })
  })

  it('a lot.update that only moves effective (a locked lot following others) is not a change', () => {
    const ops: Op[] = [{ op: 'lot.update', header: header(l2, { effective: 40 }) }]
    expect(badgeTargets(ops, before).lots).toEqual([])
    const pinned: Op[] = [{ op: 'lot.update', header: header(l2, { pinned: true }) }]
    expect(badgeTargets(pinned, before).lots).toEqual(['l2'])
  })

  it('a reset (a large rollback) names nothing', () => {
    expect(badgeTargets([{ op: 'reset', state: base() }], before)).toEqual({
      lots: [],
      bids: [],
      queueBids: 0,
    })
  })
})

describe('useActorBadges', () => {
  let fake: FakeRealtimeClient
  let seq = 10

  beforeEach(() => {
    setActivePinia(createPinia())
    fake = createFakeRealtime()
    setRealtimeClient(fake)
    seq = 10
    const s = base()
    mockApi({
      'GET /api/v1/auctions/current': () =>
        json(200, {
          auction: {
            id: s.auction.id,
            name: s.auction.name,
            type: s.auction.type,
            typeLabel: '',
            status: 'live',
            createdAt: s.auction.createdAt,
          },
        }),
    })
    useAuthStore().$patch({
      me: { user: { id: 'u-alice', displayName: 'Alice', role: 'user' }, streamer: null },
      status: 'authenticated',
    })
  })

  afterEach(() => {
    useAuctionStore().$dispose()
    setRealtimeClient(undefined)
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  async function following() {
    const store = useAuctionStore()
    await store.load()
    fake.snapshot('auc-1', base())
    const badges = useActorBadges()
    vi.useFakeTimers()
    return { store, badges }
  }

  function event(actor: EventActor, ops: Op[]): LiveEvent {
    seq += 1
    return { seq, type: 'X', at: '', actor, ops }
  }

  const rename = (name: string): Op => ({
    op: 'lot.update',
    header: header(lot('l1', 1, name, [bid('b1', 100)])),
  })

  it('shows a teammate’s badge for 5 s', async () => {
    const { badges } = await following()
    fake.events('auc-1', [event(bob, [rename('Elden Ring 2')])])
    expect(badges.lot('l1')).toEqual({ name: 'Bob', kind: 'moderator' })
    vi.advanceTimersByTime(badgeDurationMs - 1)
    expect(badges.lot('l1')).toBeDefined()
    vi.advanceTimersByTime(1)
    expect(badges.lot('l1')).toBeUndefined()
  })

  it('latest wins, and its own 5 s count from the latest change', async () => {
    const { badges } = await following()
    fake.events('auc-1', [event(bob, [rename('A')])])
    vi.advanceTimersByTime(3_000)
    fake.events('auc-1', [event(cat, [rename('B')])])
    expect(badges.lot('l1')?.name).toBe('Cat')
    // Bob's timer runs out without removing Cat's badge.
    vi.advanceTimersByTime(2_500)
    expect(badges.lot('l1')?.name).toBe('Cat')
    vi.advanceTimersByTime(2_500)
    expect(badges.lot('l1')).toBeUndefined()
  })

  it('within one batch the later event wins, even when reverting back to the original name', async () => {
    const { badges } = await following()
    fake.events('auc-1', [event(bob, [rename('A')]), event(cat, [rename('Elden Ring')])])
    expect(badges.lot('l1')?.name).toBe('Cat')
  })

  it('within one batch an effective-only update on a locked lot does not badge the second actor', async () => {
    const { badges } = await following()
    const renamedLocked = lot('l2', 2, 'Hades III', [bid('b2', 50)], {
      lockedBp: 2500,
      effective: 33,
    })
    fake.events('auc-1', [
      event(alice, [{ op: 'lot.update', header: header(renamedLocked) }]),
      event(cat, [
        { op: 'lot.update', header: header(lot('l1', 1, 'Elden Ring', [bid('b1', 200)])) },
        { op: 'lot.update', header: header(renamedLocked, { effective: 67 }) },
      ]),
    ])
    expect(badges.lot('l1')?.name).toBe('Cat')
    expect(badges.lot('l2')).toBeUndefined()
  })

  it('clears earlier badges on a reset op', async () => {
    const { badges } = await following()
    fake.events('auc-1', [event(bob, [rename('A')])])
    expect(badges.lot('l1')?.name).toBe('Bob')
    fake.events('auc-1', [event(cat, [{ op: 'reset', state: base() }])])
    expect(badges.lot('l1')).toBeUndefined()
  })

  it('none for one’s own actions or the timer; Twitch for paid bids', async () => {
    const { badges } = await following()
    fake.events('auc-1', [event(alice, [rename('Mine')])])
    expect(badges.lot('l1')).toBeUndefined()
    fake.events('auc-1', [event(system, [{ op: 'timer', timer: base().timer }])])
    expect(badges.lot('l1')).toBeUndefined()
    fake.events('auc-1', [
      event(twitch, [
        { op: 'bid.add', where: 'pending', index: 1, bid: bid('q2', 300, { source: 'twitch' }) },
      ]),
    ])
    expect(badges.bid('q2')).toEqual({ name: null, kind: 'integration' })
    expect(badges.lastTeamChange).toBeNull() // Twitch is not announced
  })

  it('records a teammate’s change for the announcement', async () => {
    const { badges } = await following()
    fake.events('auc-1', [
      event(bob, [
        { op: 'bid.remove', bidId: 'q1' },
        { op: 'bid.add', where: 'l1', index: 1, bid: bid('q1', 10) },
        { op: 'lot.update', header: header(lot('l1', 1, 'Elden Ring', [bid('b1', 110)])) },
      ]),
    ])
    expect(badges.bid('q1')?.name).toBe('Bob')
    expect(badges.lastTeamChange).toMatchObject({ lotIds: ['l1'], queueBids: 0 })
  })

  it('clears when the board leaves the auction', async () => {
    const { store, badges } = await following()
    fake.events('auc-1', [event(bob, [rename('A')])])
    expect(badges.lot('l1')).toBeDefined()
    store.leave()
    await nextTick()
    expect(badges.lot('l1')).toBeUndefined()
    expect(badges.lastTeamChange).toBeNull()
  })
})
