/**
 * One reloadable resource fed by realtime messages (M3 review M2, L1, L2):
 *
 * - `load()` never joins a request already running blindly: a call during a request marks the
 *   data stale, and one more request runs after the current one. Every caller's promise settles
 *   after a request that started after its call.
 * - `invalidate()` drops the answer of a request in flight (a write just stored newer data).
 * - `schedule()` is for messages: throttled (leading and trailing), so a burst of messages (a
 *   large settle sends one per apply round) costs a few requests, not hundreds.
 */
export const reloadThrottle = { ms: 500 }

export interface Reloader {
  load(): Promise<void>
  schedule(): void
  invalidate(): void
  dispose(): void
}

export function createReloader<T>(
  fetch: () => Promise<T>,
  apply: (value: T) => void,
  onError?: (error: unknown) => void,
): Reloader {
  let running: Promise<void> | null = null
  let again = false
  let generation = 0
  let lastStart = -Infinity
  let timer: ReturnType<typeof setTimeout> | undefined
  let disposed = false

  async function run(): Promise<void> {
    let failure: unknown
    let failed = false
    do {
      again = false
      failed = false
      const mine = ++generation
      lastStart = Date.now()
      try {
        const value = await fetch()
        if (mine === generation && !disposed) apply(value)
      } catch (error) {
        failed = true
        failure = error
      }
    } while (again && !disposed)
    if (failed) {
      onError?.(failure)
      throw failure
    }
  }

  function load(): Promise<void> {
    if (running) {
      again = true
      return running
    }
    running = run().finally(() => {
      running = null
    })
    return running
  }

  function schedule(): void {
    if (disposed || timer !== undefined) return
    // A request is out: it runs once more when it ends (that covers any number of messages).
    if (running) {
      again = true
      return
    }
    const wait = lastStart + reloadThrottle.ms - Date.now()
    if (wait <= 0) {
      void load().catch(() => {})
      return
    }
    timer = setTimeout(
      () => {
        timer = undefined
        void load().catch(() => {})
      },
      Math.max(0, wait),
    )
  }

  return {
    load,
    schedule,
    invalidate: () => {
      generation += 1
    },
    dispose: () => {
      disposed = true
      clearTimeout(timer)
      timer = undefined
    },
  }
}
