import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, ref, shallowRef } from 'vue'
import type { Spin } from '@/shared/api/contract'
import { spin as buildSpin, lot, bid } from '@/features/auction/__fixtures__/builders'
import { endDegOf, rotationAt, startDegOf } from '../geometry'
import { useSpinPlayback, type PlaybackFrame } from '../useSpinPlayback'

const lots = [lot('l1', 1, 'A', [bid('b1', 100)]), lot('l2', 2, 'B', [bid('b2', 300)])]
const START = 1_000_000

function sample(overrides: Partial<Spin> = {}): Spin {
  return buildSpin(lots, 250, { startAtMs: START, durationMs: 4000, ...overrides })
}

function harness(initial: Spin | null, reduced = false) {
  let clock = START - 500
  const frames: PlaybackFrame[] = []
  const callbacks: (() => void)[] = []
  const revealed: Spin[] = []
  const spin = shallowRef<Spin | null>(initial)
  const reducedMotion = ref(reduced)
  const scope = effectScope()
  const playback = scope.run(() =>
    useSpinPlayback(spin, {
      now: () => clock,
      onFrame: (frame) => frames.push(frame),
      onReveal: (s) => revealed.push(s),
      reducedMotion,
      requestFrame: (callback) => callbacks.push(callback),
      cancelFrame: () => {
        callbacks.length = 0
      },
    }),
  )!
  return {
    spin,
    reducedMotion,
    frames,
    revealed,
    playback,
    scope,
    setClock(ms: number) {
      clock = ms
    },
    /** Advances the clock and runs one animation frame. */
    step(ms: number) {
      clock += ms
      vi.advanceTimersByTime(ms)
      const pending = callbacks.splice(0)
      for (const callback of pending) callback()
    },
    last: () => frames[frames.length - 1],
  }
}

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
})

describe('useSpinPlayback', () => {
  it('rests at 0 without a spin', () => {
    const h = harness(null)
    expect(h.playback.phase.value).toBe('idle')
    expect(h.last()).toEqual({ p: 0, rotation: 0, elapsedMs: 0 })
  })

  it('animates on the server clock and reveals once at EndsAt', () => {
    const s = sample()
    const h = harness(s)
    expect(h.playback.phase.value).toBe('spinning')
    // Before startAt (the 500 ms lead) the wheel waits at its start angle.
    expect(h.last()?.p).toBe(0)
    expect(h.last()?.rotation).toBe(startDegOf(s))
    h.step(500 + 1000) // 25 %
    expect(h.last()?.p).toBe(0.25)
    expect(h.last()?.rotation).toBeCloseTo(rotationAt(s, 0.25), 9)
    expect(h.last()?.elapsedMs).toBe(1000)
    h.step(3000)
    expect(h.playback.phase.value).toBe('done')
    expect(h.last()).toMatchObject({ p: 1, rotation: endDegOf(s) })
    expect(h.revealed).toEqual([s])
    h.step(1000)
    expect(h.revealed).toHaveLength(1)
  })

  it('joins a spin in progress at the current progress', () => {
    vi.setSystemTime(0)
    const s = sample()
    const h = harness(null)
    h.setClock(START + 3000)
    h.spin.value = s
    return nextTick().then(() => {
      expect(h.last()?.p).toBe(0.75)
      expect(h.last()?.rotation).toBeCloseTo(rotationAt(s, 0.75), 9)
    })
  })

  it('shows the rest position at once after EndsAt, without a reveal event', async () => {
    const h = harness(null)
    h.setClock(START + 10_000)
    const s = sample()
    h.spin.value = s
    await nextTick()
    expect(h.playback.phase.value).toBe('done')
    expect(h.last()?.rotation).toBe(endDegOf(s))
    expect(h.revealed).toEqual([])
  })

  it('reveals at EndsAt even without animation frames (hidden tab)', () => {
    const h = harness(sample())
    h.setClock(START + 4000)
    vi.advanceTimersByTime(4500)
    expect(h.playback.phase.value).toBe('done')
    expect(h.revealed).toHaveLength(1)
  })

  it('reduced motion: no rotation, a countdown, the result at the same moment', () => {
    const s = sample()
    const h = harness(s, true)
    expect(h.last()?.rotation).toBe(startDegOf(s))
    expect(h.playback.secondsLeft.value).toBe(5)
    h.setClock(START + 1500)
    vi.advanceTimersByTime(2000)
    expect(h.playback.secondsLeft.value).toBe(3)
    expect(h.frames.every((f) => f.rotation === startDegOf(s))).toBe(true)
    h.setClock(START + 4000)
    vi.advanceTimersByTime(2500)
    expect(h.playback.phase.value).toBe('done')
    expect(h.last()?.rotation).toBe(endDegOf(s))
    expect(h.revealed).toHaveLength(1)
  })

  it('restarts for a new spin, not for a changed `current` flag', async () => {
    const s = sample()
    const h = harness(s)
    h.step(1500)
    const count = h.frames.length
    h.spin.value = { ...s, current: false }
    await nextTick()
    expect(h.frames.length).toBe(count)
    h.spin.value = sample({ id: 'next', prevStopPos: s.stopPos, prevTotal: s.total })
    await nextTick()
    expect(h.frames.length).toBe(count + 1)
  })

  it('stops when its scope ends', () => {
    const h = harness(sample())
    h.scope.stop()
    vi.advanceTimersByTime(10_000)
    expect(h.revealed).toEqual([])
  })

  it('does not reveal early when the clock offset arrives after play (review M1)', () => {
    // Before `hello` the tab thinks the server is 3 s ahead of where it is.
    let local = 1_000_000
    let offset = 0
    const listeners: (() => void)[] = []
    const reveals: number[] = []
    const spin = shallowRef<Spin | null>(
      sample({ startAtMs: 1_000_000 - 5000, durationMs: 10_000 }),
    )
    const scope = effectScope()
    scope.run(() =>
      useSpinPlayback(spin, {
        now: () => local + offset,
        onFrame: () => {},
        onReveal: () => reveals.push(local + offset),
        requestFrame: () => 0,
        cancelFrame: () => {},
        reducedMotion: ref(true),
        onClockChange: (listener) => {
          listeners.push(listener)
          return () => {}
        },
      }),
    )
    offset = -3000 // hello: server time = local − 3 s
    local += 5000
    vi.advanceTimersByTime(5000)
    expect(reveals).toEqual([]) // server now 1_002_000, EndsAt 1_005_000
    local += 3000
    vi.advanceTimersByTime(3000)
    expect(reveals).toEqual([1_005_000])
    // A clock change that replays a finished spin does not reveal it again.
    for (const listener of listeners) listener()
    expect(reveals).toHaveLength(1)
    scope.stop()
  })

  it('replays on a clock change and reveals once the corrected EndsAt passes', () => {
    const local = 1_000_000
    let offset = 0
    let changed: (() => void) | undefined
    const reveals: string[] = []
    const frames: PlaybackFrame[] = []
    const spin = shallowRef<Spin | null>(sample({ startAtMs: 1_000_000, durationMs: 4000 }))
    const scope = effectScope()
    const playback = scope.run(() =>
      useSpinPlayback(spin, {
        now: () => local + offset,
        onFrame: (f) => frames.push(f),
        onReveal: (s) => reveals.push(s.id),
        requestFrame: () => 0,
        cancelFrame: () => {},
        onClockChange: (listener) => {
          changed = listener
          return () => {}
        },
      }),
    )!
    expect(playback.phase.value).toBe('spinning')
    offset = 10_000 // the server is far ahead: the spin is already over
    changed?.()
    expect(playback.phase.value).toBe('done')
    expect(reveals).toHaveLength(1)
    expect(frames[frames.length - 1]?.p).toBe(1)
    scope.stop()
  })
})
