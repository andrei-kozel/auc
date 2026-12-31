/**
 * Wheel geometry and playback maths (m2-design §2.3, §2.4). Pure functions: the layout of the
 * slices (dividing), the stop position of a ticket and the rotation of a spin at progress p.
 * The server computes the same layout and stop position; the client draws the segments it is
 * sent and animates `rotationAt` exactly (checked against the domain's reference vectors).
 *
 * Angles are degrees, clockwise, 0 = 12 o'clock (where the pointer is). A segment starting at
 * position `from` is drawn from `from / total · 360°`. Rotating the wheel by `r` puts wheel angle
 * `θ` under screen angle `θ + r`.
 */
import { DivideMinShareBP, MaxDividing, type Spin, type WheelSegment } from '@/shared/api/contract'

export type Segment = WheelSegment

/** Pieces per slot (step 1): `d` for slots of at least 10 % (and weight ≥ d), else 1. */
export function piecesOf(weights: readonly number[], dividing: number): number[] {
  const d = Math.min(Math.max(1, Math.trunc(dividing)), MaxDividing)
  const total = weights.reduce((sum, w) => sum + BigInt(w), 0n)
  return weights.map((w) =>
    d > 1 && BigInt(w) * 10_000n >= BigInt(DivideMinShareBP) * total && w >= d ? d : 1,
  )
}

/** Slot-local start of piece `j` of a slot of weight `w` cut into `k` pieces: ⌊j·w/k⌋ (exact). */
export function pieceStart(w: number, k: number, j: number): number {
  if (k === 1) return j === 0 ? 0 : w
  return Number((BigInt(j) * BigInt(w)) / BigInt(k))
}

/**
 * The segments of a wheel (§2.3 steps 1–4): each slot's pieces, spread round the wheel when
 * dividing is on. Segments tile [0, Σw) and every slot owns exactly its weight.
 */
export function layoutSegments(weights: readonly number[], dividing: number): Segment[] {
  const pieces = piecesOf(weights, dividing)
  const divided = pieces.some((k) => k > 1)
  const d = Math.min(Math.max(1, Math.trunc(dividing)), MaxDividing)
  type Piece = { round: number; slot: number; piece: number; len: number }
  const list: Piece[] = []
  let undividedRank = 0
  weights.forEach((w, slot) => {
    const k = pieces[slot] ?? 1
    if (k === 1) {
      list.push({ round: divided ? undividedRank % d : 0, slot, piece: 0, len: w })
      undividedRank += 1
      return
    }
    for (let j = 0; j < k; j++) {
      const len = pieceStart(w, k, j + 1) - pieceStart(w, k, j)
      list.push({ round: j, slot, piece: j, len })
    }
  })
  if (divided) list.sort((a, b) => a.round - b.round || a.slot - b.slot || a.piece - b.piece)
  const segments: Segment[] = []
  let from = 0
  for (const p of list) {
    segments.push({ slot: p.slot, piece: p.piece, from, len: p.len })
    from += p.len
  }
  return segments
}

/** The slot a ticket picks (PickWinner: cumulative weights) and its offset inside it. */
export function slotOfTicket(
  weights: readonly number[],
  ticket: number,
): { slot: number; offset: number } {
  let start = 0
  for (let i = 0; i < weights.length; i++) {
    const w = weights[i] ?? 0
    if (ticket < start + w) return { slot: i, offset: ticket - start }
    start += w
  }
  throw new RangeError(`ticket ${ticket} outside [0, ${start})`)
}

/** Where the wheel stops for a ticket (§2.3 step 5): a position inside the winner's piece. */
export function stopPosOf(
  weights: readonly number[],
  segments: readonly Segment[],
  dividing: number,
  ticket: number,
): number {
  const { slot, offset } = slotOfTicket(weights, ticket)
  const w = weights[slot] ?? 0
  const k = piecesOf(weights, dividing)[slot] ?? 1
  let piece = 0
  while (piece + 1 < k && pieceStart(w, k, piece + 1) <= offset) piece += 1
  const segment = segments.find((s) => s.slot === slot && s.piece === piece)
  if (!segment) throw new RangeError(`no segment for slot ${slot} piece ${piece}`)
  return segment.from + (offset - pieceStart(w, k, piece))
}

function mod360(value: number): number {
  const m = value % 360
  return m < 0 ? m + 360 : m
}

/** The rotation that puts position `pos` (its centre) under the pointer; 0 when total is 0. */
export function stopDeg(pos: number, total: number): number {
  if (total <= 0) return 0
  return mod360(360 - ((pos + 0.5) / total) * 360)
}

/** Rest angle before the spin: where the previous spin stopped (0 for the first). */
export function startDegOf(spin: Pick<Spin, 'prevStopPos' | 'prevTotal'>): number {
  return stopDeg(spin.prevStopPos, spin.prevTotal)
}

/** Rest angle after the spin. */
export function endDegOf(spin: Pick<Spin, 'stopPos' | 'total'>): number {
  return stopDeg(spin.stopPos, spin.total)
}

/** Whole turns before stopping: max(2, round(duration / 1.5 s)). */
export function turnsOf(durationMs: number): number {
  return Math.max(2, Math.round(durationMs / 1500))
}

/** Ease-out cubic: fast start, slow stop. */
export function ease(p: number): number {
  return 1 - (1 - p) ** 3
}

export function clamp01(value: number): number {
  if (!(value > 0)) return 0
  return value > 1 ? 1 : value
}

/** Progress of a spin at a server time (Unix ms), 0..1. */
export function progressAt(spin: Pick<Spin, 'startAtMs' | 'durationMs'>, serverNow: number) {
  if (spin.durationMs <= 0) return 1
  return clamp01((serverNow - spin.startAtMs) / spin.durationMs)
}

export type SpinAngles = Pick<
  Spin,
  'prevStopPos' | 'prevTotal' | 'stopPos' | 'total' | 'durationMs'
>

/** Rotation (degrees, clockwise, not normalised) at progress p (§2.4). */
export function rotationAt(spin: SpinAngles, p: number): number {
  const start = startDegOf(spin)
  const end = endDegOf(spin)
  const delta = 360 * turnsOf(spin.durationMs) + mod360(end - start)
  return start + delta * ease(clamp01(p))
}

export function spinEndsAt(spin: Pick<Spin, 'startAtMs' | 'durationMs'>): number {
  return spin.startAtMs + spin.durationMs
}

/** Angular size of a segment in degrees. */
export function segmentDeg(segment: Pick<Segment, 'len'>, total: number): number {
  return total > 0 ? (segment.len / total) * 360 : 0
}

/** Above this many segments no labels are drawn (§8.2). */
export const MaxLabelledSegments = 300

/**
 * Room for a name along the middle of a slice of `deg` degrees (px): from the rim to where the
 * slice is no longer as wide as a line of text, or to the hub. 0 when only a stump of a name would
 * fit, so names never run into each other (WH-08): from about 6° on a phone, 4° on a big wheel.
 */
export function labelRoom(deg: number, radius: number, hub: number, fontSize: number): number {
  const narrow =
    deg >= 180 ? 0 : (fontSize * 1.15) / (2 * Math.tan((Math.max(deg, 0.01) * Math.PI) / 360))
  const room = radius - fontSize * 0.8 - Math.max(hub + fontSize * 0.7, narrow)
  return room >= fontSize * 4 ? room : 0
}

/** The segment that is drawn under the pointer when the wheel is turned by `rotation` degrees. */
export function segmentUnder(
  segments: readonly Segment[],
  total: number,
  rotation: number,
): Segment | undefined {
  if (total <= 0) return undefined
  const pos = (mod360(-rotation) / 360) * total
  let low = 0
  let high = segments.length - 1
  while (low < high) {
    const mid = (low + high + 1) >> 1
    if ((segments[mid]?.from ?? 0) <= pos) low = mid
    else high = mid - 1
  }
  return segments[low]
}
