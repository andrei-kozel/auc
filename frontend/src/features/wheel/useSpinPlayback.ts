/**
 * Plays a server spin on the server clock (m2-design §8.2). Every tab computes the same
 * rotation from `startAtMs`, `durationMs` and the stop position, so a tab that opens or
 * reconnects mid-spin continues from the current angle, and after `EndsAt` it shows the rest
 * position at once.
 *
 * Per animation frame only `onFrame` is called (the canvas sets a CSS transform): nothing
 * reactive changes while the wheel turns. `phase` changes twice per spin and `secondsLeft`
 * once a second (reduced-motion countdown).
 *
 * Reduced motion: the wheel does not turn. It stays at its rest position with a countdown and
 * jumps to the result at `EndsAt`, the same moment the other tabs reveal it.
 */
import { getCurrentScope, onScopeDispose, readonly, ref, watch, type Ref } from 'vue'
import type { Spin } from '@/shared/api/contract'
import { getRealtimeClient, onServerClockChange } from '@/shared/api/ws'
import { cancelFrame, requestFrame } from './frame'
import { endDegOf, progressAt, rotationAt, spinEndsAt, startDegOf } from './geometry'

export type PlaybackPhase = 'idle' | 'spinning' | 'done'

export interface PlaybackFrame {
  /** Progress 0..1. */
  p: number
  /** Degrees, clockwise. */
  rotation: number
  /** serverNow − startAtMs (ms); 0 without a spin. */
  elapsedMs: number
}

export interface SpinPlaybackOptions {
  /** Called with the wheel's angle on every animation frame and whenever it comes to rest. */
  onFrame: (frame: PlaybackFrame) => void
  /** A spin finished in this tab (spinning → done), once per spin. */
  onReveal?: (spin: Spin) => void
  reducedMotion?: Readonly<Ref<boolean>>
  /** Server time (Unix ms). Default: the realtime client's clock. */
  now?: () => number
  requestFrame?: (callback: () => void) => number
  cancelFrame?: (handle: number) => void
  /**
   * Subscribes to server-clock changes (a late `hello`); the playback re-arms on each.
   * Default: the realtime client's.
   */
  onClockChange?: (listener: () => void) => () => void
}

export function useSpinPlayback(spin: Readonly<Ref<Spin | null>>, options: SpinPlaybackOptions) {
  const now = options.now ?? (() => getRealtimeClient().serverNow())
  const request = options.requestFrame ?? requestFrame
  const cancel = options.cancelFrame ?? cancelFrame

  const phase = ref<PlaybackPhase>('idle')
  const secondsLeft = ref(0)
  /**
   * The spin that has come to rest here. Whatever belongs to a spin's result (a game's state
   * after its round) must wait until this names it: `phase` still speaks of the previous spin
   * for a moment after a new one arrives.
   */
  const restedId = ref<string>()
  let frameHandle: number | undefined
  let revealTimer: ReturnType<typeof setTimeout> | undefined
  let countdownTimer: ReturnType<typeof setInterval> | undefined
  let playing: Spin | null = null
  /** Spins already revealed in this tab: a replay (clock change) never reveals twice. */
  const revealed = new Set<string>()

  function stop() {
    if (frameHandle !== undefined) cancel(frameHandle)
    frameHandle = undefined
    clearTimeout(revealTimer)
    revealTimer = undefined
    clearInterval(countdownTimer)
    countdownTimer = undefined
  }

  function rest(current: Spin) {
    stop()
    const wasSpinning = phase.value === 'spinning'
    phase.value = 'done'
    restedId.value = current.id
    secondsLeft.value = 0
    options.onFrame({ p: 1, rotation: endDegOf(current), elapsedMs: now() - current.startAtMs })
    if (wasSpinning && !revealed.has(current.id)) {
      revealed.add(current.id)
      options.onReveal?.(current)
    }
  }

  /**
   * Fires at EndsAt on the server clock. The timeout was computed with the offset known then;
   * if the offset moved since (a late `hello`), check again and wait the rest.
   */
  function armReveal(current: Spin) {
    clearTimeout(revealTimer)
    const wait = spinEndsAt(current) - now()
    revealTimer = setTimeout(
      () => {
        if (playing !== current) return
        if (now() < spinEndsAt(current)) armReveal(current)
        else rest(current)
      },
      Math.max(0, wait),
    )
  }

  function frame() {
    frameHandle = undefined
    const current = playing
    if (!current) return
    const t = now()
    if (t >= spinEndsAt(current)) {
      rest(current)
      return
    }
    const p = progressAt(current, t)
    options.onFrame({ p, rotation: rotationAt(current, p), elapsedMs: t - current.startAtMs })
    frameHandle = request(frame)
  }

  function tick() {
    const current = playing
    if (!current) return
    secondsLeft.value = Math.max(0, Math.ceil((spinEndsAt(current) - now()) / 1000))
  }

  function play(next: Spin | null) {
    stop()
    // The same spin played again (clock change) keeps its phase, so it can still reveal.
    const replaying = !!next && playing?.id === next.id && phase.value === 'spinning'
    playing = next
    if (!next) {
      phase.value = 'idle'
      restedId.value = undefined
      secondsLeft.value = 0
      options.onFrame({ p: 0, rotation: 0, elapsedMs: 0 })
      return
    }
    const t = now()
    const endsAt = spinEndsAt(next)
    if (t >= endsAt) {
      if (!replaying) phase.value = 'idle' // joined after the end: no reveal event
      rest(next)
      return
    }
    phase.value = 'spinning'
    restedId.value = undefined
    // The reveal fires at EndsAt even while the tab is hidden (no animation frames then).
    armReveal(next)
    if (options.reducedMotion?.value) {
      options.onFrame({ p: 0, rotation: startDegOf(next), elapsedMs: t - next.startAtMs })
      tick()
      countdownTimer = setInterval(tick, 250)
      return
    }
    frame()
  }

  // Sources compared one by one: a spin whose `current` flag flips is the same spin.
  watch(
    [() => spin.value?.id, () => spin.value?.startAtMs, () => options.reducedMotion?.value],
    () => play(spin.value),
    { immediate: true },
  )

  // A late `hello` changes the clock: replay from the corrected progress.
  const subscribeClock = options.onClockChange ?? (options.now ? undefined : onServerClockChange)
  const stopClock = subscribeClock?.(() => {
    if (playing) play(playing)
  })

  if (getCurrentScope())
    onScopeDispose(() => {
      stop()
      stopClock?.()
    })

  return {
    phase: readonly(phase),
    restedId: readonly(restedId),
    /** Reduced motion: whole seconds until the result. */
    secondsLeft: readonly(secondsLeft),
    /** Restarts the playback of the current spin (e.g. after the canvas remounted). */
    replay: () => play(spin.value),
  }
}
