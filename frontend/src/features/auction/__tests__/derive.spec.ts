import { describe, expect, it } from 'vitest'
import {
  chanceOf,
  exactLotMatch,
  leaderOf,
  matchesSearch,
  sortedPending,
  sumEffective,
  tableOf,
  topLots,
  visibleLots,
} from '../derive'
import { bid, lot } from '../__fixtures__/builders'

const a = lot('a', 1, 'Elden Ring', [bid('b1', 100)])
const b = lot('b', 2, 'Hades II', [bid('b2', 300)], { pinned: true })
const c = lot('c', 12, 'Celeste', [bid('b3', 100)])

describe('derive', () => {
  it('leader is unique and > 0; ties make no leader', () => {
    expect(leaderOf([a, b, c])).toBe('b')
    expect(leaderOf([a, c])).toBe('')
    expect(leaderOf([lot('z', 1, 'Z')])).toBe('')
    expect(topLots([a, c]).map((l) => l.id)).toEqual(['a', 'c'])
    expect(topLots([lot('z', 1, 'Z')])).toEqual([])
  })

  it('chance = effective / Σeffective × 100; null when Σ = 0', () => {
    const sum = sumEffective([a, b, c])
    expect(chanceOf(b, sum)).toBe(60)
    expect(chanceOf(a, 0)).toBeNull()
  })

  it('search: by name substring or #number', () => {
    expect(matchesSearch(a, 'elden')).toBe(true)
    expect(matchesSearch(c, '#12')).toBe(true)
    expect(matchesSearch(a, '#12')).toBe(false)
    expect(matchesSearch(c, '12')).toBe(true)
    expect(matchesSearch(a, '  ')).toBe(true)
  })

  it('sorts by effective (ties by number) or number, pinned first when pinning', () => {
    expect(visibleLots([a, b, c], { lotSort: 'amount', pinning: true }).map((l) => l.id)).toEqual([
      'b',
      'a',
      'c',
    ])
    expect(visibleLots([c, b, a], { lotSort: 'number', pinning: true }).map((l) => l.id)).toEqual([
      'b',
      'a',
      'c',
    ])
    expect(visibleLots([c, b, a], { lotSort: 'number', pinning: false }).map((l) => l.id)).toEqual([
      'a',
      'b',
      'c',
    ])
    expect(visibleLots([a, b, c], { search: 'e', pinning: false }).map((l) => l.id)).toEqual([
      'b',
      'a',
      'c',
    ])
  })

  it('queue sort: oldest, newest, lowest, highest (stable)', () => {
    const q = [bid('1', 50), bid('2', 10), bid('3', 50), bid('4', 30)]
    const ids = (sort: string) => sortedPending(q, sort).map((x) => x.id)
    expect(ids('oldest')).toEqual(['1', '2', '3', '4'])
    expect(ids('newest')).toEqual(['4', '3', '2', '1'])
    expect(ids('lowest')).toEqual(['2', '4', '1', '3'])
    expect(ids('highest')).toEqual(['1', '3', '4', '2'])
  })

  it('exact name match ignores case and surrounding space', () => {
    expect(exactLotMatch([a, b], '  hades ii ')?.id).toBe('b')
    expect(exactLotMatch([a, b], 'hades')).toBeUndefined()
    expect(exactLotMatch([a, b], undefined)).toBeUndefined()
  })

  it('tableOf keeps totals, pins and locks only', () => {
    const locked = lot('d', 3, 'D', [bid('b4', 5)], { lockedBp: 2550 })
    expect(tableOf([a, b, locked])).toEqual([
      { name: 'Elden Ring', amount: 100, type: 'games' },
      { name: 'Hades II', amount: 300, type: 'games', pinned: true },
      { name: 'D', amount: 5, type: 'games', lockedBp: 2550 },
    ])
  })
})
