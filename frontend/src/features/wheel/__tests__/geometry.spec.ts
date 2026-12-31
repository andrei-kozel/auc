import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import type { Spin, WheelSegment } from '@/shared/api/contract'
import {
  ease,
  endDegOf,
  labelRoom,
  layoutSegments,
  piecesOf,
  progressAt,
  rotationAt,
  segmentUnder,
  slotOfTicket,
  startDegOf,
  stopDeg,
  stopPosOf,
  turnsOf,
} from '../geometry'

/**
 * Reference vectors written by the domain (m2-design §2.4) with `go test -update`:
 * `{spin, segments, stopPos, samples: [{p, rotationDeg}]}`. Vitest's root is frontend/.
 */
const vectorDir = resolve(process.cwd(), '../backend/internal/auction/testdata/wheel')

interface Vector {
  name: string
  description: string
  /** The domain's Spin (auction.Spin): the drawn ticket, `startAt` as RFC 3339, no segments. */
  spin: Pick<
    Spin,
    'slots' | 'total' | 'winnerIndex' | 'dividing' | 'prevStopPos' | 'prevTotal' | 'durationMs'
  > & { ticket: number; startAt: string }
  startAtMs: number
  segments: WheelSegment[]
  stopPos: number
  startDeg: number
  endDeg: number
  turns: number
  deltaDeg: number
  samples: { p: number; rotationDeg: number }[]
}

/** Eased samples against the Go reference (degrees). */
const SAMPLE_TOLERANCE_DEG = 1e-9

/** Angles: same IEEE operations as the Go reference, so ~1e-12 relative. */
function expectClose(actual: number, expected: number) {
  expect(Math.abs(actual - expected)).toBeLessThanOrEqual(1e-12 * Math.max(1, Math.abs(expected)))
}

function mod360(value: number): number {
  const m = value % 360
  return m < 0 ? m + 360 : m
}

function vectors(): Vector[] {
  if (!existsSync(vectorDir)) return []
  return readdirSync(vectorDir)
    .filter((file) => file.endsWith('.json'))
    .sort()
    .map((file) => ({
      ...(JSON.parse(readFileSync(`${vectorDir}/${file}`, 'utf8')) as Vector),
      name: file,
    }))
}

const golden = vectors()
const weightsOf = (spin: Pick<Spin, 'slots'>) => spin.slots.map((s) => s.weight)

function expectTiling(weights: number[], segments: WheelSegment[]) {
  const total = weights.reduce((a, b) => a + b, 0)
  let from = 0
  const perSlot = new Map<number, number>()
  for (const segment of segments) {
    expect(segment.from).toBe(from)
    expect(segment.len).toBeGreaterThan(0)
    from += segment.len
    perSlot.set(segment.slot, (perSlot.get(segment.slot) ?? 0) + segment.len)
  }
  expect(from).toBe(total)
  weights.forEach((w, i) => expect(perSlot.get(i)).toBe(w))
}

describe('layoutSegments (§2.3)', () => {
  it('keeps slot order without dividing', () => {
    expect(layoutSegments([100, 200, 700], 1)).toEqual([
      { slot: 0, piece: 0, from: 0, len: 100 },
      { slot: 1, piece: 0, from: 100, len: 200 },
      { slot: 2, piece: 0, from: 300, len: 700 },
    ])
  })

  it('divides slots of at least 10 % and spreads them by round', () => {
    // 50 is 5 % (whole, rank 0 → round 0); 300 and 650 are cut in 3.
    expect(layoutSegments([50, 300, 650], 3)).toEqual([
      { slot: 0, piece: 0, from: 0, len: 50 },
      { slot: 1, piece: 0, from: 50, len: 100 },
      { slot: 2, piece: 0, from: 150, len: 216 },
      { slot: 1, piece: 1, from: 366, len: 100 },
      { slot: 2, piece: 1, from: 466, len: 217 },
      { slot: 1, piece: 2, from: 683, len: 100 },
      { slot: 2, piece: 2, from: 783, len: 217 },
    ])
  })

  it('spreads undivided slots over the rounds by their rank', () => {
    // 700 is divided in 4; the three small ones get rounds 0, 1, 2.
    const segments = layoutSegments([10, 700, 20, 30], 4)
    expect(segments.map((s) => [s.slot, s.piece])).toEqual([
      [0, 0],
      [1, 0],
      [1, 1],
      [2, 0],
      [1, 2],
      [3, 0],
      [1, 3],
    ])
    expectTiling([10, 700, 20, 30], segments)
  })

  it('counts exactly 10 % as dividable, and never cuts a slot below its weight', () => {
    expect(piecesOf([100, 900], 4)).toEqual([4, 4])
    expect(piecesOf([99, 901], 4)).toEqual([1, 4])
    expect(piecesOf([3, 1], 4)).toEqual([1, 1])
    expect(piecesOf([100, 900], 1)).toEqual([1, 1])
  })

  it('is exact for totals beyond 2^53 / 10000', () => {
    const big = 2 ** 52
    const weights = [big, big - 1, 1]
    expect(piecesOf(weights, 2)).toEqual([2, 2, 1])
    expectTiling(weights, layoutSegments(weights, 2))
  })

  it.each([
    [[1], 8],
    [[1, 1, 1], 2],
    [[5, 5, 90], 8],
    [[1, 999_999_999], 5],
    [[100, 200, 300, 400, 500, 600, 700, 800, 900, 1000, 975], 4],
  ])('tiles [0, T) and gives each slot its weight: %j d=%i', (weights, d) => {
    const segments = layoutSegments(weights, d)
    expect(segments.length).toBeGreaterThan(0)
    expectTiling(weights, segments)
  })

  it('maps every ticket to a stop inside a piece of the winning slot', () => {
    for (const weights of [
      [1, 2, 3],
      [7, 13, 250, 1],
      [40, 60],
    ]) {
      const total = weights.reduce((a, b) => a + b, 0)
      for (let d = 1; d <= 8; d++) {
        const segments = layoutSegments(weights, d)
        const wins = weights.map(() => 0)
        for (let ticket = 0; ticket < total; ticket++) {
          const { slot } = slotOfTicket(weights, ticket)
          wins[slot] = (wins[slot] ?? 0) + 1
          const pos = stopPosOf(weights, segments, d, ticket)
          const at = segments.find((s) => pos >= s.from && pos < s.from + s.len)
          expect(at?.slot).toBe(slot)
        }
        expect(wins).toEqual(weights)
      }
    }
  })

  it('finds the stop position of a ticket', () => {
    const weights = [50, 300, 650]
    // Ticket 400 → slot 2 offset 50 → piece 0 (from 150) → 200.
    expect(stopPosOf(weights, layoutSegments(weights, 3), 3, 400)).toBe(200)
  })
})

describe('rotation (§2.4)', () => {
  const spin = {
    prevStopPos: 0,
    prevTotal: 0,
    stopPos: 200,
    total: 1000,
    durationMs: 12_000,
  }

  it('computes rest angles and turns', () => {
    expect(stopDeg(0, 0)).toBe(0)
    expect(stopDeg(0, 4)).toBeCloseTo(315, 9)
    expect(stopDeg(3, 4)).toBeCloseTo(45, 9)
    expect(startDegOf(spin)).toBe(0)
    expect(endDegOf(spin)).toBeCloseTo(287.82, 9)
    expect(turnsOf(1000)).toBe(2)
    expect(turnsOf(3750)).toBe(3)
    expect(turnsOf(12_000)).toBe(8)
    expect(turnsOf(60_000)).toBe(40)
  })

  it('eases from the start angle to the end angle plus whole turns', () => {
    expect(rotationAt(spin, 0)).toBe(0)
    expect(rotationAt(spin, 0.5)).toBeCloseTo(3167.82 * 0.875, 6)
    expect(rotationAt(spin, 1)).toBeCloseTo(2880 + 287.82, 6)
    expect(rotationAt(spin, 1) % 360).toBeCloseTo(endDegOf(spin), 6)
    expect(rotationAt(spin, 2)).toBe(rotationAt(spin, 1))
    expect(ease(0.25)).toBeCloseTo(1 - 0.75 ** 3, 12)
  })

  it('starts where the previous spin stopped', () => {
    const next = { ...spin, prevStopPos: 200, prevTotal: 1000, stopPos: 900, durationMs: 3000 }
    expect(rotationAt(next, 0)).toBeCloseTo(287.82, 9)
    const end = rotationAt(next, 1)
    expect(end - rotationAt(next, 0)).toBeGreaterThanOrEqual(720)
    expect(end % 360).toBeCloseTo(endDegOf(next), 6)
  })

  it('puts the stop position under the pointer', () => {
    // Wheel angle of the stop position's centre + rotation ≡ 0 (12 o'clock).
    const centre = ((spin.stopPos + 0.5) / spin.total) * 360
    expect((centre + rotationAt(spin, 1)) % 360).toBeCloseTo(0, 6)
  })

  it('derives progress from the server clock', () => {
    const timing = { startAtMs: 10_000, durationMs: 4_000 }
    expect(progressAt(timing, 9_000)).toBe(0)
    expect(progressAt(timing, 11_000)).toBe(0.25)
    expect(progressAt(timing, 20_000)).toBe(1)
  })
})

describe('domain reference vectors', () => {
  it('finds them (a missing directory must fail, not skip)', () => {
    expect(golden.length).toBeGreaterThanOrEqual(13)
  })

  it.each(golden.map((v) => [v.name, v] as const))('%s', (_name, vector) => {
    const { spin } = vector
    const weights = weightsOf(spin)
    expect(Date.parse(spin.startAt)).toBe(vector.startAtMs)
    const segments = layoutSegments(weights, spin.dividing)
    expect(segments).toEqual(vector.segments)
    expect(slotOfTicket(weights, spin.ticket).slot).toBe(spin.winnerIndex)
    expect(stopPosOf(weights, segments, spin.dividing, spin.ticket)).toBe(vector.stopPos)
    const angles = { ...spin, stopPos: vector.stopPos }
    // The angles use the same IEEE operations as Go: equal to ~1e-12 relative (in practice
    // bit for bit), so a stop one position off or a dropped +0.5 cannot hide in a tolerance.
    expectClose(startDegOf(angles), vector.startDeg)
    expectClose(endDegOf(angles), vector.endDeg)
    expect(turnsOf(spin.durationMs)).toBe(vector.turns)
    expectClose(rotationAt(angles, 1) - rotationAt(angles, 0), vector.deltaDeg)
    // The pointer (12 o'clock) sits on the stop position at rest.
    const atPointer = Math.floor((mod360(360 - endDegOf(angles)) / 360) * spin.total)
    expect(atPointer).toBe(vector.stopPos)
    expect(vector.samples.length).toBeGreaterThanOrEqual(8)
    for (const sample of vector.samples)
      expect(Math.abs(rotationAt(angles, sample.p) - sample.rotationDeg)).toBeLessThanOrEqual(
        SAMPLE_TOLERANCE_DEG,
      )
  })
})

describe('the lot under the pointer (WH-01, WH-04)', () => {
  it('is the winner when the wheel has stopped, for every reference spin', () => {
    const list = vectors()
    expect(list.length).toBeGreaterThan(0)
    const missed = list.filter(
      (v) => segmentUnder(v.segments, v.spin.total, v.endDeg)?.slot !== v.spin.winnerIndex,
    )
    expect(missed.map((v) => v.name)).toEqual([])
  })

  it('is the slice drawn at twelve o’clock while the wheel turns', () => {
    const segments = layoutSegments([10, 20, 70], 1)
    const slot = (deg: number) => segmentUnder(segments, 100, deg)?.slot
    // Clockwise: the last slice passes the pointer first.
    expect([0, 1, 251, 253, 323, 325, 359, 360, 361].map(slot)).toEqual([0, 2, 2, 1, 1, 0, 0, 0, 2])
    expect(segmentUnder([], 0, 10)).toBeUndefined()
  })
})

describe('room for a name in a slice (WH-08)', () => {
  it('is none in a thin slice, more in a wide one, and never reaches the hub', () => {
    // A phone: a wheel of 369 px.
    const phone = (deg: number) => labelRoom(deg, 180, 43, 12)
    expect(phone(5)).toBe(0)
    expect(phone(7)).toBeGreaterThan(48)
    expect(phone(12)).toBeGreaterThan(phone(7))
    expect(phone(90)).toBeCloseTo(180 - 43 - 18)
    expect(phone(360)).toBe(phone(90))
    // A big wheel has room in thinner slices.
    expect(labelRoom(5, 330, 79, 15)).toBeGreaterThan(60)
  })
})
