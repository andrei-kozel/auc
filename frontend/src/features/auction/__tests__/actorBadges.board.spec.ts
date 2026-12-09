import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { emitTeam } from '@/shared/api/ws'
import type { AuctionState, EventActor, LiveEvent, Op, TeamMember } from '@/shared/api/contract'
import { cleanup, mountBoard, page } from './boardHarness'
import { bid, header, sampleState } from '../__fixtures__/builders'
import { badgeDurationMs } from '../useActorBadges'

/**
 * M4-07 on the board: badges on the changed lot row or bid card for 5 s (PD-18), the team list
 * in the top bar, and the polite announcement. The harness signs in as u-1 (Carlic).
 */

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const team: TeamMember[] = [
  { userId: 'u-1', name: 'Carlic', role: 'streamer' },
  { userId: 'u-bob', name: 'Bob', role: 'moderator' },
]
const bob: EventActor = { kind: 'moderator', id: 'u-bob' }

function board(): AuctionState {
  return { ...sampleState(), team }
}

let seq = 12
function event(actor: EventActor, ops: Op[]): LiveEvent {
  seq += 1
  return { seq, type: 'X', at: '', actor, ops }
}

async function mounted() {
  seq = 12
  const result = await mountBoard({ state: board() })
  vi.useFakeTimers()
  return result
}

/** The lot row of `lotId`. */
function row(wrapper: Awaited<ReturnType<typeof mountBoard>>['wrapper'], lotId: string) {
  return wrapper.get(`[data-test="lot-row"][data-lot-id="${lotId}"]`)
}

function renameLot1(name: string): Op {
  const s = board()
  return { op: 'lot.update', header: header(s.lots[0]!, { name }) }
}

describe('actor badges on the board (M4-07)', () => {
  it('a moderator’s rename badges the lot row with their name for 5 s', async () => {
    const { wrapper, fake } = await mounted()
    fake.events('auc-1', [event(bob, [renameLot1('Elden Ring DLC')])])
    await flushPromises()
    const badge = row(wrapper, 'lot-1').get('[data-test="actor-badge"]')
    expect(badge.text()).toContain('Bob')
    // Screen readers read who changed it, not just a name.
    expect(badge.get('.a-visually-hidden').text()).toBe('Changed by Bob')
    expect(row(wrapper, 'lot-2').find('[data-test="actor-badge"]').exists()).toBe(false)

    vi.advanceTimersByTime(badgeDurationMs)
    await flushPromises()
    expect(row(wrapper, 'lot-1').find('[data-test="actor-badge"]').exists()).toBe(false)
  })

  it('no badge for the viewing user’s own actions', async () => {
    const { wrapper, fake } = await mounted()
    fake.events('auc-1', [event({ kind: 'streamer', id: 'u-1' }, [renameLot1('Mine')])])
    await flushPromises()
    expect(wrapper.find('[data-test="actor-badge"]').exists()).toBe(false)
  })

  it('a Twitch bid in the queue gets a "Twitch" badge on its card', async () => {
    const { wrapper, fake } = await mounted()
    fake.events('auc-1', [
      event({ kind: 'integration' }, [
        {
          op: 'bid.add',
          where: 'pending',
          index: 3,
          bid: bid('q-9', 700, { nickname: 'twitch_fan', source: 'twitch', fromQueue: true }),
        },
      ]),
    ])
    await flushPromises()
    const card = wrapper
      .findAll('[data-test="bid-card"]')
      .find((c) => c.text().includes('twitch_fan'))
    expect(card?.get('.actor-badge__name').text()).toBe('Twitch')
    expect(card?.get('[data-test="actor-badge"]').attributes('data-kind')).toBe('integration')
  })

  it('placing a queued bid badges the lot and announces it politely', async () => {
    const { wrapper, fake } = await mounted()
    const s = board()
    const placed = s.pending[0]!
    fake.events('auc-1', [
      event(bob, [
        { op: 'bid.remove', bidId: placed.id },
        { op: 'bid.add', where: 'lot-1', index: 3, bid: placed },
        { op: 'lot.update', header: header(s.lots[0]!, { total: 8500, effective: 8500 }) },
      ]),
    ])
    await flushPromises()
    expect(row(wrapper, 'lot-1').get('[data-test="actor-badge"]').text()).toContain('Bob')
    const status = wrapper.get('[data-test="team-change-status"]')
    expect(status.attributes('aria-live')).toBe('polite')
    expect(status.text()).toBe('Bob changed lot #1 Elden Ring')
  })
})

describe('team list on the board (M4-07)', () => {
  it('hidden while the streamer has no moderator', async () => {
    const { wrapper } = await mountBoard({ state: { ...sampleState(), team: [team[0]!] } })
    expect(wrapper.find('[data-test="board-team"]').exists()).toBe(false)
  })

  it('lists the streamer and the moderators, and follows team messages', async () => {
    const { wrapper } = await mountBoard({ state: board() })
    const trigger = wrapper.get('[data-test="board-team"]')
    expect(trigger.attributes('aria-label')).toBe('Team: 2 people')
    await trigger.trigger('click')
    await flushPromises()
    const names = () =>
      page()
        .findAll('[data-test="board-team-member"]')
        .map((m) => m.text())
    expect(names()).toEqual([
      expect.stringMatching(/Carlic\s*\(you\)\s*Streamer$/),
      expect.stringMatching(/Bob\s*Moderator$/),
    ])

    emitTeam({
      auctionId: 'auc-1',
      team: [...team, { userId: 'u-cat', name: 'Cat', role: 'moderator' }],
    })
    await flushPromises()
    expect(names()).toHaveLength(3)
    expect(wrapper.get('[data-test="board-team"]').attributes('aria-label')).toBe('Team: 3 people')

    emitTeam({ auctionId: 'auc-1', team: [team[0]!] })
    await flushPromises()
    expect(wrapper.find('[data-test="board-team"]').exists()).toBe(false)

    // When a moderator rejoins, the popover starts closed and opens on the first click.
    emitTeam({ auctionId: 'auc-1', team })
    await flushPromises()
    expect(page().find('[data-test="board-team-list"]').exists()).toBe(false)
    await wrapper.get('[data-test="board-team"]').trigger('click')
    await flushPromises()
    expect(names()).toHaveLength(2)
  })

  it('Russian plurals', async () => {
    const { wrapper } = await mountBoard({ state: board(), locale: 'ru' })
    expect(wrapper.get('[data-test="board-team"]').attributes('aria-label')).toBe(
      'Команда: 2 человека',
    )
  })
})
