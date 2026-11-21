import { describe, expect, it } from 'vitest'
import {
  MaxKickDeg,
  atRest,
  edgeAngles,
  edgesPassed,
  kick,
  restingPointer,
  step,
} from '../pointerPhysics'

const model = (lens: number[]) => {
  let from = 0
  const segments = lens.map((len, slot) => {
    const segment = { slot, piece: 0, from, len }
    from += len
    return segment
  })
  return { segments, total: from }
}

/** Runs the spring for `seconds` in 60 fps frames; returns the lowest and highest angle seen. */
function run(state = restingPointer(), seconds = 1) {
  let min = state.angle
  let max = state.angle
  for (let t = 0; t < seconds; t += 1 / 60) {
    step(state, 1 / 60)
    min = Math.min(min, state.angle)
    max = Math.max(max, state.angle)
  }
  return { min, max, state }
}

describe('pointer edges', () => {
  it('lists slice edges clockwise from the top, the top one as 360', () => {
    expect(edgeAngles(model([1, 1, 2]))).toEqual([90, 180, 360])
    // One slice has no edge to tick on.
    expect(edgeAngles(model([5]))).toEqual([])
  })

  it('counts every edge once per turn, in either direction', () => {
    const edges = edgeAngles(model([1, 1, 2]))
    expect(edgesPassed(edges, 0)).toBe(0)
    // Turning clockwise brings wheel angle 360 − R under the pointer: the 360 edge first.
    expect(edgesPassed(edges, 1)).toBe(1)
    expect(edgesPassed(edges, 179)).toBe(1)
    expect(edgesPassed(edges, 181)).toBe(2)
    expect(edgesPassed(edges, 271)).toBe(3)
    expect(edgesPassed(edges, 360)).toBe(3)
    expect(edgesPassed(edges, 3600 + 1)).toBe(31)
    // Turning back over the top edge undoes it.
    expect(edgesPassed(edges, -1) - edgesPassed(edges, 1)).toBe(-1)
  })

  it('never goes backwards while the wheel turns forward', () => {
    const edges = edgeAngles(model([3, 1, 4, 1, 5, 9, 2, 6]))
    let last = -Infinity
    for (let r = -720; r <= 2160; r += 0.7) {
      const passed = edgesPassed(edges, r)
      expect(passed).toBeGreaterThanOrEqual(last)
      last = passed
    }
    expect(edgesPassed(edges, 2160) - edgesPassed(edges, -720)).toBe(8 * 8)
  })
})

describe('pointer spring', () => {
  it('stays still until an edge kicks it', () => {
    const { min, max, state } = run()
    expect([min, max]).toEqual([0, 0])
    expect(atRest(state)).toBe(true)
  })

  it('a clockwise wheel swings the tip to the right (negative), then it settles with a small overshoot', () => {
    const state = restingPointer()
    kick(state, 2000, 1)
    const { min, max } = run(state, 1.5)
    expect(min).toBeLessThan(-MaxKickDeg * 0.7)
    expect(min).toBeGreaterThanOrEqual(-26)
    expect(max).toBeGreaterThan(0)
    expect(max).toBeLessThan(12)
    expect(atRest(state)).toBe(true)
  })

  it('kicks harder for a fast wheel than a slow one', () => {
    const fast = restingPointer()
    kick(fast, 2000, 1)
    const slow = restingPointer()
    kick(slow, 60, 1)
    expect(run(fast).min).toBeLessThan(run(slow).min)
  })

  it('stacked kicks stay within the limits', () => {
    const state = restingPointer()
    let min = 0
    for (let i = 0; i < 60; i += 1) {
      kick(state, 3000, 1)
      step(state, 1 / 60)
      min = Math.min(min, state.angle)
    }
    expect(min).toBeGreaterThanOrEqual(-26)
  })
})
