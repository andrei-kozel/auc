import { describe, expect, it } from 'vitest'
import {
  evenPercents,
  evenSplit,
  findLot,
  largestRemainder,
  parsePercent,
  parseSplit,
  splitProblem,
  toPercents,
} from '../split'

const lots = [
  { id: 'a', number: 1, name: 'Game A' },
  { id: 'b', number: 2, name: 'Game B' },
  { id: 'c', number: 15, name: 'Hades II' },
  { id: 'd', number: 3, name: 'Fate/stay night' },
  { id: 'e', number: 4, name: 'Dune: Part Two' },
  { id: 'f', number: 5, name: 'Бэтмен' },
  { id: 'g', number: 6, name: 'Дюна' },
  { id: 'h', number: 7, name: 'Баллада' },
]

const brief = (message: string, amount: number) =>
  parseSplit(message, amount, lots).map((r) => [r.lotId ?? `?${r.target}`, r.amount])

describe('parseSplit', () => {
  it.each([
    [
      '30 Game A, 70 Game B',
      100,
      [
        ['a', 30],
        ['b', 70],
      ],
    ],
    [
      '30 game a; 70 GAME B',
      100,
      [
        ['a', 30],
        ['b', 70],
      ],
    ],
    [
      '30 Game A\n70 Game B',
      100,
      [
        ['a', 30],
        ['b', 70],
      ],
    ],
    [
      '25% Game A, 75% Game B',
      100,
      [
        ['a', 25],
        ['b', 75],
      ],
    ],
    [
      '33.33% Game A, 33.33% Game B, 33.34% Hades II',
      100,
      [
        ['a', 33],
        ['b', 33],
        ['c', 34],
      ],
    ],
    [
      '50% Game A, 50% Game B',
      101,
      [
        ['a', 51],
        ['b', 50],
      ],
    ],
    [
      'Game A / Game B',
      101,
      [
        ['a', 51],
        ['b', 50],
      ],
    ],
    [
      'Game A / Game B / Hades II',
      100,
      [
        ['a', 34],
        ['b', 33],
        ['c', 33],
      ],
    ],
    [
      '50 #15, 50 #1',
      100,
      [
        ['c', 50],
        ['a', 50],
      ],
    ],
    ['50 #15', 50, [['c', 50]]],
    [
      '600 on Game A, 400 Game B, rest to Hades II',
      1200,
      [
        ['a', 600],
        ['b', 400],
        ['c', 200],
      ],
    ],
    [
      '1 000 Game A, 500 Game B',
      1500,
      [
        ['a', 1000],
        ['b', 500],
      ],
    ],
    [
      '30 pts Game A, 70 Game B',
      100,
      [
        ['a', 30],
        ['b', 70],
      ],
    ],
  ])('%s (of %d)', (message, amount, expected) => {
    expect(brief(message, amount)).toEqual(expected)
  })

  it.each([
    [
      '100 Бэтмен, 200 Дюна',
      300,
      [
        ['f', 100],
        ['g', 200],
      ],
    ],
    [
      '300 баллов Бэтмен, 100 балла Дюна',
      400,
      [
        ['f', 300],
        ['g', 100],
      ],
    ],
    [
      '1 балл Бэтмен, 2 б. Дюна',
      3,
      [
        ['f', 1],
        ['g', 2],
      ],
    ],
    [
      '50 Баллада, 50 Бэтмен',
      100,
      [
        ['h', 50],
        ['f', 50],
      ],
    ],
    [
      '600 на Бэтмен, остальное Дюна',
      1000,
      [
        ['f', 600],
        ['g', 400],
      ],
    ],
    [
      '600 в Бэтмен; остаток на Дюна',
      1000,
      [
        ['f', 600],
        ['g', 400],
      ],
    ],
    [
      'Бэтмен / Дюна',
      5,
      [
        ['f', 3],
        ['g', 2],
      ],
    ],
  ])('Cyrillic: %s (of %d)', (message, amount, expected) => {
    expect(brief(message, amount)).toEqual(expected)
  })

  it.each([
    [
      '1,000 Game A, 500 Game B',
      1500,
      [
        ['a', 1000],
        ['b', 500],
      ],
    ],
    [
      '25,5% Game A, 74,5% Game B',
      200,
      [
        ['a', 51],
        ['b', 149],
      ],
    ],
    [
      '30 Game A,70 Game B',
      100,
      [
        ['a', 30],
        ['b', 70],
      ],
    ],
  ])('commas inside numbers: %s (of %d)', (message, amount, expected) => {
    expect(brief(message, amount)).toEqual(expected)
  })

  it('keeps unknown names as rows without a lot', () => {
    expect(brief('30 Silksong, 70 Game B', 100)).toEqual([
      ['?Silksong', 30],
      ['b', 70],
    ])
  })

  it('does not split a lot name that contains a slash', () => {
    expect(brief('Fate/stay night, Game A', 10)).toEqual([
      ['d', 5],
      ['a', 5],
    ])
  })

  it('handles names with a colon and numbers in them', () => {
    expect(brief('40 Dune: Part Two, 60 Game A', 100)).toEqual([
      ['e', 40],
      ['a', 60],
    ])
  })

  it('returns nothing for an empty message', () => {
    expect(parseSplit('', 100, lots)).toEqual([])
    expect(parseSplit('  ,, ;', 100, lots)).toEqual([])
  })

  it('reads a number glued to a word as part of the name (L34)', () => {
    const withDigits = [...lots, { id: 'p', number: 8, name: '3D Pinball' }]
    const rows = parseSplit('3D Pinball / 2D Fighter', 10, withDigits)
    expect(rows.map((r) => [r.lotId ?? `?${r.target}`, r.amount])).toEqual([
      ['p', 5],
      ['?2D Fighter', 5],
    ])
  })

  it('matches a lot whose whole name is a number before reading an amount (L34)', () => {
    const numbered = [...lots, { id: 'n', number: 9, name: '1917' }]
    expect(
      parseSplit('1917, Game A', 10, numbered).map((r) => [r.lotId ?? `?${r.target}`, r.amount]),
    ).toEqual([
      ['n', 5],
      ['a', 5],
    ])
  })

  it('does not turn a very long number into Infinity (L34)', () => {
    const rows = parseSplit(`${'9'.repeat(400)} Game A, Game B`, 10, lots)
    expect(rows.every((r) => Number.isSafeInteger(r.amount))).toBe(true)
  })

  it('marks rows whose points were written', () => {
    expect(parseSplit('30 Game A, rest Game B', 100, lots).map((r) => r.pointsWritten)).toEqual([
      true,
      undefined,
    ])
  })

  it('records the percentage on percent rows', () => {
    expect(parseSplit('25% Game A, 75% Game B', 200, lots)[0]).toMatchObject({
      percent: 25,
      amount: 50,
    })
  })
})

describe('helpers', () => {
  it('largestRemainder sums to the total', () => {
    expect(largestRemainder([1, 1, 1], 100)).toEqual([34, 33, 33])
    expect(largestRemainder([25, 75], 3)).toEqual([1, 2])
    expect(largestRemainder([0, 0], 10)).toEqual([0, 0])
  })

  it('parsePercent accepts a trailing % and a decimal comma (M30)', () => {
    expect(parsePercent('50%')).toBe(50)
    expect(parsePercent(' 25,5 % ')).toBe(25.5)
    expect(parsePercent('')).toBeUndefined()
    expect(parsePercent('-5')).toBeUndefined()
    expect(parsePercent('abc')).toBeUndefined()
  })

  it('toPercents keeps a complete split at exactly 100 (M30)', () => {
    expect(toPercents([100, 100, 100], 300)).toEqual([33.34, 33.33, 33.33])
    expect(toPercents([1, 1, 1], 3)).toEqual([33.34, 33.33, 33.33])
    expect(largestRemainder([33.34, 33.33, 33.33], 3)).toEqual([1, 1, 1])
    expect(toPercents([10, undefined], 100)).toEqual([10, undefined])
    expect(evenPercents(3)).toEqual([33.34, 33.33, 33.33])
    expect(evenPercents(2, 40)).toEqual([20, 20])
  })

  it('evenSplit gives the remainder to the first rows', () => {
    expect(evenSplit(10, 3)).toEqual([4, 3, 3])
    expect(evenSplit(-5, 2)).toEqual([0, 0])
    expect(evenSplit(5, 0)).toEqual([])
  })

  it('findLot by #number or exact name', () => {
    expect(findLot('#15', lots)?.id).toBe('c')
    expect(findLot('# 2', lots)?.id).toBe('b')
    expect(findLot('hades ii', lots)?.id).toBe('c')
    expect(findLot('hades', lots)).toBeUndefined()
    expect(findLot('#99', lots)).toBeUndefined()
  })

  it('splitProblem: ≥ 2 rows, every row a distinct lot, amounts ≥ 1, Σ = bid', () => {
    expect(splitProblem([{ lotId: 'a', amount: 100 }], 100)).toBe('rows')
    expect(splitProblem([{ lotId: 'a', amount: 50 }, { amount: 50 }], 100)).toBe('lot')
    expect(
      splitProblem(
        [
          { lotId: 'a', amount: 50 },
          { lotId: 'a', amount: 50 },
        ],
        100,
      ),
    ).toBe('duplicate')
    expect(
      splitProblem(
        [
          { lotId: 'a', amount: 100 },
          { lotId: 'b', amount: 0 },
        ],
        100,
      ),
    ).toBe('amount')
    expect(
      splitProblem(
        [
          { lotId: 'a', amount: 40 },
          { lotId: 'b', amount: 50 },
        ],
        100,
      ),
    ).toBe('sum')
    expect(
      splitProblem(
        [
          { lotId: 'a', amount: 30 },
          { lotId: 'b', amount: 70 },
        ],
        100,
      ),
    ).toBeUndefined()
  })
})
