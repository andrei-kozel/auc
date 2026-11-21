import { getCurrentScope, onScopeDispose, readonly, ref, type Ref } from 'vue'
import { getRealtimeClient } from '@/shared/api/ws'

/**
 * The server's clock (Unix ms), ticking every `tickMs` (M1 design §7.2). Uses the offset the
 * realtime client measured from `hello`, so every tab shows the same timer.
 */
export function useServerClock(tickMs = 250): Readonly<Ref<number>> {
  const client = getRealtimeClient()
  const now = ref(client.serverNow())
  const timer = setInterval(() => {
    now.value = client.serverNow()
  }, tickMs)
  if (getCurrentScope()) onScopeDispose(() => clearInterval(timer))
  return readonly(now)
}

/** Remaining ms of a timer at `serverNow` (running: from the deadline; else the stored value). */
export function remainingMs(
  timer: { state: string; endsAtMs?: number; remainingMs: number },
  serverNow: number,
): number {
  if (timer.state === 'running' && timer.endsAtMs !== undefined)
    return Math.max(0, timer.endsAtMs - serverNow)
  return Math.max(0, timer.remainingMs)
}

/** Total time the timer has run (ms) at `serverNow`. */
export function totalRunMs(
  timer: { state: string; runMs: number; runningSinceMs?: number },
  serverNow: number,
): number {
  const running =
    timer.state === 'running' && timer.runningSinceMs !== undefined
      ? Math.max(0, serverNow - timer.runningSinceMs)
      : 0
  return timer.runMs + running
}
