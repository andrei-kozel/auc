/**
 * Which slices left the wheel between two layouts, for the elimination animation. A change only
 * counts when it removes slots and adds none: every slot of the new wheel must be one of the old
 * ones (a lot by its id, an own-list item by its name and amount). Edits, a new spin's layout or
 * a switch to the other wheel are not removals.
 */
import type { WheelModel, WheelSlotView } from './model'

export interface Removal {
  /** Old segment indexes that leave the wheel. */
  removed: number[]
  /**
   * For each new segment, the old segment it grows out of. Missing when the survivors were
   * reordered or cut differently (dividing): then they cannot grow into the gap smoothly.
   */
  from?: number[]
}

function identityOf(slot: WheelSlotView): string {
  return slot.key ? `lot\u0000${slot.key}` : `item\u0000${slot.name}\u0000${slot.weight}`
}

export function removalOf(before: WheelModel, after: WheelModel): Removal | undefined {
  if (before.segments.length === 0 || after.slots.length >= before.slots.length) return undefined

  // Old slots by identity, in order: equal own-list items are matched first to first.
  const unclaimed = new Map<string, number[]>()
  before.slots.forEach((slot, index) => {
    const id = identityOf(slot)
    const list = unclaimed.get(id)
    if (list) list.push(index)
    else unclaimed.set(id, [index])
  })
  const oldSlotOf: number[] = []
  for (const slot of after.slots) {
    const index = unclaimed.get(identityOf(slot))?.shift()
    if (index === undefined) return undefined
    oldSlotOf.push(index)
  }

  const kept = new Set(oldSlotOf)
  const removed: number[] = []
  before.segments.forEach((segment, index) => {
    if (!kept.has(segment.slot)) removed.push(index)
  })
  if (removed.length === 0) return undefined

  const oldSegment = new Map(before.segments.map((s, i) => [`${s.slot}:${s.piece}`, i]))
  const from: number[] = []
  let last = -1
  for (const segment of after.segments) {
    const index = oldSegment.get(`${oldSlotOf[segment.slot]}:${segment.piece}`)
    if (index === undefined || index <= last) return { removed }
    from.push(index)
    last = index
  }
  return { removed, from }
}

/** Ease-out with a small overshoot, for slices growing into the gap. */
export function easeOutBack(t: number): number {
  const c1 = 1.70158
  const c3 = c1 + 1
  return 1 + c3 * (t - 1) ** 3 + c1 * (t - 1) ** 2
}
