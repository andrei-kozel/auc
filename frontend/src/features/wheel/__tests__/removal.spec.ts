import { describe, expect, it } from 'vitest'
import { itemsModel, lotsModel } from '../model'
import { easeOutBack, removalOf } from '../removal'
import { lot, bid } from '@/features/auction/__fixtures__/builders'

const items = (...names: string[]) => names.map((name, i) => ({ name, amount: i + 1 }))

describe('removalOf', () => {
  it('finds the removed item and maps the others to their old slices', () => {
    const before = itemsModel(items('A', 'B', 'C'), 1)
    const after = itemsModel(
      [
        { name: 'A', amount: 1 },
        { name: 'C', amount: 3 },
      ],
      1,
    )
    expect(removalOf(before, after)).toEqual({ removed: [1], from: [0, 2] })
  })

  it('finds a removed lot by its id, even when the others changed amounts', () => {
    const lots = [
      lot('l1', 1, 'One', [bid('b1', 100)]),
      lot('l2', 2, 'Two', [bid('b2', 200)]),
      lot('l3', 3, 'Three', [bid('b3', 300)]),
    ]
    const merged = [lots[0]!, lot('l3', 3, 'Three', [bid('b3', 300), bid('b2', 200)])]
    expect(removalOf(lotsModel(lots, 1), lotsModel(merged, 1))).toEqual({
      removed: [1],
      from: [0, 2],
    })
  })

  it('removing the last slice leaves nothing to grow', () => {
    expect(removalOf(itemsModel(items('A'), 1), itemsModel([], 1))).toEqual({
      removed: [0],
      from: [],
    })
  })

  it('is not a removal when something was added, renamed or nothing left', () => {
    const before = itemsModel(items('A', 'B'), 1)
    expect(removalOf(before, itemsModel(items('A', 'B', 'C'), 1))).toBeUndefined()
    expect(removalOf(before, itemsModel([{ name: 'X', amount: 1 }], 1))).toBeUndefined()
    expect(removalOf(itemsModel([], 1), itemsModel([], 1))).toBeUndefined()
  })

  it('shatters without growing when the survivors were reordered', () => {
    const before = itemsModel(items('A', 'B', 'C'), 1)
    const after = itemsModel(
      [
        { name: 'C', amount: 3 },
        { name: 'A', amount: 1 },
      ],
      1,
    )
    expect(removalOf(before, after)).toEqual({ removed: [1] })
  })
})

describe('easeOutBack', () => {
  it('starts at 0, overshoots, ends at 1', () => {
    expect(easeOutBack(0)).toBeCloseTo(0)
    expect(easeOutBack(1)).toBeCloseTo(1)
    expect(Math.max(...[0.6, 0.7, 0.8].map(easeOutBack))).toBeGreaterThan(1)
  })
})
