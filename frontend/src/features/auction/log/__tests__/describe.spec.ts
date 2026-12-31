import { describe, expect, it } from 'vitest'
import type { LogEntry } from '@/shared/api/generated/dto'
import { i18n } from '@/shared/i18n'
import { actorName, describeEntry, groupEntries, type DescribeContext } from '../describe'

function ctx(overrides: Partial<DescribeContext> = {}): DescribeContext {
  const t = i18n.global.t as (k: string, v?: Record<string, unknown>, n?: number) => string
  return {
    t: (key, values, plural) =>
      plural === undefined ? t(key, values ?? {}) : t(key, values ?? {}, plural),
    num: (n) => String(n),
    pct: (p) => p.toFixed(2),
    people: { 'u-1': 'Alice', 'p-1': 'viewer_one' },
    lots: { 'lot-1': { number: 1, name: 'Hades' } },
    amountsHidden: false,
    displayHidden: false,
    ...overrides,
  }
}

function entry(changes: LogEntry['changes'], extra: Partial<LogEntry> = {}): LogEntry {
  return {
    seq: 5,
    cmdSeq: 5,
    type: 'BidQueued',
    category: 'queue',
    at: '2026-12-09T19:00:00Z',
    actor: { kind: 'streamer', id: 'u-1' },
    changes,
    undoable: true,
    ...extra,
  }
}

const queued = entry([
  {
    entity: 'bid',
    id: 'b-1',
    field: 'added',
    to: { lot: null, participant: 'p-1', source: 'manual' },
  },
  { entity: 'bid', id: 'b-1', field: 'amount', to: 700 },
])

describe('event log text (M4-04)', () => {
  it('names the bidder, the amount and the place', () => {
    expect(describeEntry(queued, ctx())).toEqual(['viewer_one: 700 → the queue'])
  })

  it('leaves the amount out when amounts are hidden or masked', () => {
    expect(describeEntry(queued, ctx({ amountsHidden: true }))).toEqual([
      'viewer_one: bid → the queue',
    ])
    const masked = entry([queued.changes[0]!])
    expect(describeEntry(masked, ctx())).toEqual(['viewer_one: bid → the queue'])
  })

  it('hides locked percentages only when Hide amounts is on, not for masked moderators', () => {
    const locked = entry([{ entity: 'lot', id: 'lot-1', field: 'lock', from: null, to: 2550 }])
    expect(describeEntry(locked, ctx({ amountsHidden: true, displayHidden: false }))).toEqual([
      'Locked lot #1 Hades at 25.50%',
    ])
    expect(describeEntry(locked, ctx({ amountsHidden: true, displayHidden: true }))).toEqual([
      'Locked lot #1 Hades',
    ])
  })

  it('describes lots, moves, the timer and undo', () => {
    const lines = describeEntry(
      entry([
        { entity: 'lot', id: 'lot-1', field: 'name', from: 'Hades', to: 'Hades II' },
        { entity: 'bid', id: 'b-1', field: 'place', from: null, to: 'lot-1' },
        { entity: 'lot', id: 'lot-1', field: 'lock', from: null, to: 2550 },
        { entity: 'timer', field: 'reason', to: 'start' },
        {
          entity: 'timer',
          field: 'state',
          from: { state: 'stopped', remainingMs: 600_000 },
          to: { state: 'running', remainingMs: 600_000 },
        },
        { entity: 'event', field: 'undone', to: [3, 4] },
        { entity: 'event', field: 'more', to: 1 },
      ]),
      ctx(),
    )
    expect(lines).toEqual([
      'Renamed lot “Hades” → “Hades II”',
      'Moved a bid: the queue → lot #1 Hades',
      'Locked lot #1 Hades at 25.50%',
      'Started the timer',
      'Timer: 10:00 stopped → 10:00 running',
      'Undid 2 events',
      'and 1 more change',
    ])
  })

  it('describes AI checks, a person’s score and an automatic refund', () => {
    const check = (to: unknown) => entry([{ entity: 'bid', id: 'in-1', field: 'check', to }])
    const line = (to: unknown) => describeEntry(check(to), ctx())
    expect(line({ state: 'checking' })).toEqual(['AI check started'])
    expect(line({ state: 'checking', title: 'Hades' })).toEqual(['AI check started for “Hades”'])
    expect(line({ state: 'unavailable', reason: 'timeout' })).toEqual(['AI check gave no result'])
    expect(line({ state: 'done', route: 'review' })).toEqual([
      'AI could not tell which title it is',
    ])
    expect(line({ state: 'done', route: 'links', title: 'Hades' })).toEqual([
      'AI recognised “Hades”',
    ])
    const scored = { state: 'done', route: 'review', score: 6, title: 'Hades' }
    expect(line(scored)).toEqual(['AI score 6 of 10: “Hades”'])
    expect(line({ ...scored, score: 9, person: true })).toEqual(['Score set to 9 of 10: “Hades”'])
    expect(line(undefined)).toEqual(['AI check removed'])
    const refund = entry([{ entity: 'bid', field: 'autoRefund', to: true }])
    expect(describeEntry(refund, ctx())).toEqual([
      'Points refunded automatically, by your AI settings',
    ])
    expect(actorName({ kind: 'ai' }, ctx())).toBe('AI')
  })

  it('falls back for people and lots it cannot name', () => {
    expect(actorName({ kind: 'moderator', id: 'gone' }, ctx())).toBe('Deleted user')
    expect(actorName({ kind: 'integration', id: 'c' }, ctx())).toBe('Twitch')
    expect(actorName({ kind: 'system' }, ctx())).toBe('System')
    const lines = describeEntry(
      entry([{ entity: 'bid', id: 'x', field: 'place', from: 'lot-9', to: null }]),
      ctx(),
    )
    expect(lines).toEqual(['Moved a bid: a deleted lot → the queue'])
  })

  it('describes a rollback, its paid carve-outs and its undo (M4-06)', () => {
    const rolledBack = entry(
      [
        { entity: 'event', field: 'rolledBack', to: 12 },
        { entity: 'bid', field: 'requeued', to: 2 },
        { entity: 'bid', field: 'keptRemoved', to: 1 },
        { entity: 'lot', id: 'lot-1', field: 'name', from: 'Hades II', to: 'Hades' },
      ],
      { type: 'RolledBack', category: 'rollback' },
    )
    expect(describeEntry(rolledBack, ctx())).toEqual([
      'Rolled the auction back to right after #12',
      '2 Twitch bids went back to the queue',
      '1 removed Twitch bid stayed removed',
      'Renamed lot “Hades II” → “Hades”',
    ])
    const reverted = entry([{ entity: 'event', field: 'rolledBack', from: 12 }], {
      type: 'RollbackReverted',
      category: 'rollback',
    })
    expect(describeEntry(reverted, ctx())).toEqual(['Undid the rollback to #12'])
  })

  it('groups consecutive entries of one command', () => {
    const groups = groupEntries([
      entry([], { seq: 9, cmdSeq: 8 }),
      entry([], { seq: 8, cmdSeq: 8 }),
      entry([], { seq: 7, cmdSeq: 7 }),
    ])
    expect(groups.map((g) => [g.cmdSeq, g.entries.map((e) => e.seq)])).toEqual([
      [8, [9, 8]],
      [7, [7]],
    ])
  })
})

describe('wheel games (M7)', () => {
  const wheel = (field: string, change: Partial<LogEntry['changes'][number]>) =>
    describeEntry(
      entry([{ entity: 'wheel', field, ...change } as LogEntry['changes'][number]]),
      ctx(),
    )

  it('tells starts, rounds, giving up, lots off the wheel and seals', () => {
    expect(wheel('game', { to: 'dropoutClassic' })).toEqual([
      'Started a wheel game: Dropout, classic',
    ])
    expect(wheel('game', { from: 'battle' })).toEqual(['Gave up the wheel game: Battle Royale'])
    expect(wheel('knockedOut', { to: 'lot-1' })[0]).toMatch(/^Dropped out: .*Hades/)
    expect(wheel('duel', { to: 'lot-1' })[0]).toMatch(/^Won a duel: .*Hades/)
    expect(wheel('onWheel', { id: 'lot-1', to: false })[0]).toMatch(/^Took .*Hades.* off the wheel/)
    expect(wheel('onWheel', { id: 'lot-1', to: true })[0]).toMatch(
      /^Put .*Hades.* back on the wheel/,
    )
    expect(wheel('seal', {})).toEqual(['Prepared the number of the next verifiable spin'])
  })
})
