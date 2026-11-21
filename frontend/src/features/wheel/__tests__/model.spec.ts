import { describe, expect, it } from 'vitest'
import { bid, lot, spin as buildSpin } from '@/features/auction/__fixtures__/builders'
import { colourOf, itemsModel, lotsModel, percentOf, spinModel } from '../model'

const lots = [
  lot('l1', 1, 'A', [bid('b1', 100)]),
  lot('l2', 2, 'B', []),
  lot('l3', 7, 'C', [bid('b3', 300)]),
]

describe('wheel model', () => {
  it('puts lots with points on the wheel, coloured by lot number', () => {
    const model = lotsModel(lots, 1)
    expect(model.slots.map((s) => [s.key, s.weight, s.colour])).toEqual([
      ['l1', 100, colourOf(0)],
      ['l3', 300, colourOf(6)],
    ])
    expect(model.total).toBe(400)
    expect(percentOf(300, model.total)).toBe(75)
  })

  it('names auction spin slots from the current lots (slots carry no names); deleted → ""', () => {
    const spun = buildSpin(lots, 0)
    const slots = spun.slots.map((s) => ({ ...s, name: '' }))
    const renamed = { ...lots[0]!, name: 'A renamed' }
    const byId = (id: string) => (id === 'l1' ? renamed : undefined)
    const model = spinModel({ ...spun, slots }, byId)
    expect(model.slots.map((s) => s.name)).toEqual(['A renamed', ''])
    expect(model.segments).toBe(spun.segments)
  })

  it('changes its signature when a name changes, not when nothing drawn changes', () => {
    const a = itemsModel([{ name: 'x', amount: 1 }], 1)
    expect(itemsModel([{ name: 'x', amount: 1 }], 1).signature).toBe(a.signature)
    expect(itemsModel([{ name: 'y', amount: 1 }], 1).signature).not.toBe(a.signature)
  })
})
