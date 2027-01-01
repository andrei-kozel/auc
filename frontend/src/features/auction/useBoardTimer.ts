/**
 * The auction timer as the board shows it, in the panel of the wide layout and the strip on a
 * phone. The server owns the timer; this displays it against the server clock (offset from
 * `hello`) and sends timer commands. At 0 it says "time's up" and waits for the server's
 * TimerEnded.
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatDuration } from '@/shared/ui'
import { MaxTimerMs, type Timer } from '@/shared/api/contract'
import { parseDuration } from '@/shared/lib/amount'
import { useCommand } from './useCommand'
import { remainingMs, totalRunMs, useServerClock } from './useServerClock'

export interface BoardTimerProps {
  timer: Timer
  stepMs: number
  initialMs: number
  showTotalTime: boolean
  readonly: boolean
}

/** Stopped at 0 after having run; a reset restores the initial time. */
export const ranOut = (timer: Timer) =>
  timer.state === 'stopped' && timer.remainingMs <= 0 && timer.runMs > 0

export function useBoardTimer(props: Readonly<BoardTimerProps>) {
  const { t } = useI18n()
  const now = useServerClock(250)
  const { run, busy } = useCommand()

  const remaining = computed(() => remainingMs(props.timer, now.value))
  const seconds = computed(() => Math.ceil(remaining.value / 1000))
  const running = computed(() => props.timer.state === 'running')
  /**
   * Time's up: running at 0, or stopped at 0 after having run — TimerEnded arrives within
   * milliseconds, so the stopped state must show it too (QA BUG-05). A reset restores the
   * initial time, so it is never taken for expiry.
   */
  const timesUp = computed(() => (running.value && remaining.value <= 0) || ranOut(props.timer))
  const shown = computed(() => formatDuration(seconds.value))
  const total = computed(() =>
    formatDuration(Math.floor(totalRunMs(props.timer, now.value) / 1000)),
  )
  const progress = computed(() => {
    const max = Math.max(props.initialMs, remaining.value, 1)
    return Math.round((remaining.value / max) * 100)
  })
  const status = computed(() => {
    if (timesUp.value) return { pill: 'error' as const, text: t('timer.timesUp') }
    if (running.value) return { pill: 'active' as const, text: t('timer.running') }
    if (props.timer.state === 'paused')
      return { pill: 'reconnecting' as const, text: t('timer.paused') }
    return { pill: 'idle' as const, text: t('timer.stopped') }
  })
  const toggleText = computed(() =>
    running.value
      ? t('timer.pause')
      : props.timer.state === 'paused'
        ? t('timer.resume')
        : t('timer.start'),
  )
  const step = computed(() => formatDuration(props.stepMs / 1000))
  const doubleStep = computed(() => formatDuration((props.stepMs * 2) / 1000))

  function toggle() {
    if (props.readonly || busy.value) return
    void run(running.value ? 'timer.pause' : 'timer.start', {})
  }
  function reset() {
    if (props.readonly || busy.value) return
    void run('timer.reset', {})
  }
  function add(steps: number) {
    if (props.readonly || busy.value) return
    void run('timer.add', { deltaMs: props.stepMs * steps })
  }

  /** The typed time in ms, undefined when it is no time or more than a day. */
  function typed(text: string): number | undefined {
    const ms = parseDuration(text)
    return ms === undefined || ms > MaxTimerMs ? undefined : ms
  }
  /** Sets a typed time; false when it was refused. */
  async function set(text: string): Promise<boolean> {
    const ms = typed(text)
    return ms !== undefined && Boolean(await run('timer.set', { remainingMs: ms }))
  }

  return {
    seconds,
    running,
    timesUp,
    shown,
    total,
    progress,
    status,
    toggleText,
    step,
    doubleStep,
    busy,
    toggle,
    reset,
    add,
    typed,
    set,
  }
}
