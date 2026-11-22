/**
 * One reloadable resource fed by realtime messages (M3 review M2, L1, L2; M3 review M16):
 *
 * - `load()` is immediate and never joins a request already running blindly: a call during a
 *   request marks the data stale, and one more request runs right after the current one. Every
 *   caller's promise settles after a request that started after its call (or after `cancel()`).
 * - `schedule()` is for messages: throttled (leading and trailing), so a burst of messages (a
 *   large settle sends one per apply round) costs a few requests, not hundreds. The throttle
 *   counts from the end of the last request, so a slow server cannot turn a burst into
 *   back-to-back requests.
 * - `invalidate()` drops the answer of a request in flight (a write just stored newer data); its
 *   failure is dropped too, so neither `onError` nor the caller sees it.
 * - `cancel()` invalidates and also drops the pending scheduled and queued requests: logout, a
 *   store reset. Later `load()`/`schedule()` calls work as usual.
 * - `dispose()` cancels for good (an unmounted owner): nothing runs, applies or reports after it.
 */
export const reloadThrottle = { ms: 500 }

export interface Reloader {
  load(): Promise<void>
  schedule(): void
  invalidate(): void
  cancel(): void
  dispose(): void
}

export function createReloader<T>(
  fetch: () => Promise<T>,
  apply: (value: T) => void,
  onError?: (error: unknown) => void,
): Reloader {
  let running: Promise<void> | null = null
  /** A `load()` came during the request: one more runs right after it. */
  let again = false
  /** A `schedule()` came during the request: one more runs after it, throttled. */
  let trailing = false
  let generation = 0
  /** When the last request ended: the throttle counts from there (follow-up 14). */
  let lastEnd = -Infinity
  let timer: ReturnType<typeof setTimeout> | undefined
  let disposed = false

  function clearTimer(): void {
    if (timer !== undefined) clearTimeout(timer)
    timer = undefined
  }

  async function run(): Promise<void> {
    let failure: unknown
    let failed = false
    let mine: number
    do {
      again = false
      failed = false
      mine = ++generation
      try {
        const value = await fetch()
        if (mine === generation && !disposed) apply(value)
      } catch (error) {
        failed = true
        failure = error
      } finally {
        lastEnd = Date.now()
      }
    } while (again && !disposed)
    // An invalidated or disposed request's failure is as irrelevant as its answer.
    if (failed && mine === generation && !disposed) {
      onError?.(failure)
      throw failure
    }
  }

  function load(): Promise<void> {
    if (disposed) return Promise.resolve()
    // This request covers a scheduled one.
    clearTimer()
    trailing = false
    if (running) {
      again = true
      return running
    }
    running = run().finally(() => {
      running = null
      if (trailing) {
        trailing = false
        schedule()
      }
    })
    return running
  }

  function schedule(): void {
    if (disposed || timer !== undefined) return
    if (running) {
      trailing = true
      return
    }
    // From the end, not the start: a request slower than the throttle would otherwise be
    // followed at once by the next one, and a burst on a slow server would run back to back.
    const wait = lastEnd + reloadThrottle.ms - Date.now()
    if (wait <= 0) {
      void load().catch(() => {})
      return
    }
    timer = setTimeout(() => {
      timer = undefined
      void load().catch(() => {})
    }, wait)
  }

  function cancel(): void {
    generation += 1
    again = false
    trailing = false
    clearTimer()
  }

  return {
    load,
    schedule,
    invalidate: () => {
      generation += 1
    },
    cancel,
    dispose: () => {
      disposed = true
      cancel()
    },
  }
}
