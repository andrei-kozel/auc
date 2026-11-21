/**
 * The wheel's pointer as a flapper on a hinge (design "3 · Wheel"): it rests still and only
 * moves when a slice edge passes under it. Each edge flicks it in the direction the wheel turns;
 * a damped spring brings it back with a small overshoot. Fast spins make it flutter, the last
 * slow edges give single, readable ticks. Pure functions; the component runs the frame loop.
 *
 * Angles are CSS degrees: positive turns the pointer clockwise, which swings its tip (below the
 * hinge) to the left. A wheel turning clockwise drags the tip to the right, so its kicks are
 * negative.
 */
import type { WheelModel } from './model'

/** Spring: ~4.5 Hz, lightly damped, so a kick settles in about a third of a second. */
const natural = 2 * Math.PI * 4.5
const stiffness = natural * natural
const damping = 2 * 0.28 * natural
/** Peak swing of one kick (degrees): small for a slow edge, larger for a fast one. */
export const MinKickDeg = 9
export const MaxKickDeg = 22
/** How far the pointer can be pushed or overshoot, however many kicks stack up. */
const pushedLimit = -26
const overshootLimit = 12
/** Longest physics step (s); longer frames are split. */
const maxStep = 1 / 240

export interface PointerState {
  /** Degrees. */
  angle: number
  /** Degrees per second. */
  velocity: number
}

export function restingPointer(): PointerState {
  return { angle: 0, velocity: 0 }
}

/** Slice edges in wheel degrees (clockwise from the top), sorted, 0 stored as 360. */
export function edgeAngles(model: Pick<WheelModel, 'segments' | 'total'>): number[] {
  const { segments, total } = model
  if (total <= 0 || segments.length < 2) return []
  const edges = segments.map((segment) => {
    const deg = ((segment.from / total) * 360) % 360
    return deg <= 0 ? 360 : deg
  })
  return [...new Set(edges)].sort((a, b) => a - b)
}

/**
 * How many edges have passed under the pointer between rotation 0 and `rotation` (degrees,
 * clockwise); the difference between two frames is the number of edges crossed. The wheel
 * point under the pointer at rotation R is at wheel angle 360 − (R mod 360).
 */
export function edgesPassed(edges: readonly number[], rotation: number): number {
  const n = edges.length
  if (n === 0) return 0
  const turns = Math.floor(rotation / 360)
  const under = 360 - (rotation - turns * 360)
  // Edges strictly above `under` were passed in this turn (binary search: first edge > under).
  let low = 0
  let high = n
  while (low < high) {
    const mid = (low + high) >> 1
    if (edges[mid]! > under) high = mid
    else low = mid + 1
  }
  return turns * n + (n - low)
}

/**
 * An edge hits the pointer. `speed` is the wheel's speed (degrees per second); `direction` is
 * +1 when the wheel turns clockwise. An impulse rather than a jump, so even the hardest flick
 * takes a few frames to rise.
 */
export function kick(state: PointerState, speed: number, direction: 1 | -1): void {
  const peak = Math.min(MaxKickDeg, MinKickDeg + Math.abs(speed) * 0.012)
  // A spring starting at rest with velocity v peaks near v / ω (a bit less with damping).
  const impulse = peak * natural * 1.25
  state.velocity -= direction * impulse
}

/** Advances the spring by `dt` seconds. */
export function step(state: PointerState, dt: number): void {
  let left = Math.max(0, dt)
  while (left > 0) {
    const h = Math.min(maxStep, left)
    left -= h
    state.velocity += (-stiffness * state.angle - damping * state.velocity) * h
    state.angle += state.velocity * h
    if (state.angle < pushedLimit) {
      state.angle = pushedLimit
      state.velocity = Math.max(0, state.velocity)
    } else if (state.angle > overshootLimit) {
      state.angle = overshootLimit
      state.velocity = Math.min(0, state.velocity)
    }
  }
}

/** Close enough to still that the loop can stop. */
export function atRest(state: PointerState): boolean {
  return Math.abs(state.angle) < 0.05 && Math.abs(state.velocity) < 1
}
