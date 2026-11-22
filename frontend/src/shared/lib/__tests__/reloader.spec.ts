import { afterEach, describe, expect, it, vi } from 'vitest'
import { deferred } from '@/__tests__/fetchMock'
import { createReloader, reloadThrottle } from '../reloader'

afterEach(() => {
  vi.useRealTimers()
  reloadThrottle.ms = 500
})

describe('createReloader (M3 review M2, L1, L2)', () => {
  it('a load during a request runs once more after it, and every caller waits for that one', async () => {
    const answers = [deferred<number>(), deferred<number>()]
    let calls = 0
    const applied: number[] = []
    const loader = createReloader(
      () => answers[calls++]!.promise,
      (value) => applied.push(value),
    )
    const first = loader.load()
    const second = loader.load() // a message arrived meanwhile
    const third = loader.load()
    answers[0]!.resolve(1)
    await Promise.resolve()
    await Promise.resolve()
    expect(calls).toBe(2) // one more, not one per call
    answers[1]!.resolve(2)
    await Promise.all([first, second, third])
    expect(applied).toEqual([1, 2])
  })

  it('invalidate() drops the answer of a request in flight', async () => {
    const answer = deferred<string>()
    const applied: string[] = []
    const loader = createReloader(
      () => answer.promise,
      (value) => applied.push(value),
    )
    const load = loader.load()
    loader.invalidate() // a write stored newer data
    answer.resolve('old')
    await load
    expect(applied).toEqual([])
  })

  it('throttles a burst of scheduled refetches (one per apply round of a large settle)', async () => {
    vi.useFakeTimers()
    let calls = 0
    const loader = createReloader(
      async () => ++calls,
      () => {},
    )
    for (let i = 0; i < 200; i++) {
      loader.schedule()
      await vi.advanceTimersByTimeAsync(10) // 200 messages over 2 s
    }
    await vi.advanceTimersByTimeAsync(1000)
    expect(calls).toBeGreaterThanOrEqual(4)
    expect(calls).toBeLessThanOrEqual(6) // leading + about one per 500 ms + trailing
    loader.dispose()
  })

  it('reports a failure of the last request to the caller and onError', async () => {
    const onError = vi.fn<(error: unknown) => void>()
    const loader = createReloader(
      () => Promise.reject(new Error('down')),
      () => {},
      onError,
    )
    await expect(loader.load()).rejects.toThrow('down')
    expect(onError).toHaveBeenCalledTimes(1)
  })

  describe('M3 review M16', () => {
    it('a burst during slow requests waits out the throttle instead of running back to back', async () => {
      vi.useFakeTimers()
      const starts: number[] = []
      const t0 = Date.now()
      const loader = createReloader(
        () => {
          starts.push(Date.now() - t0)
          return new Promise<number>((resolve) => setTimeout(() => resolve(1), 100))
        },
        () => {},
      )
      for (let i = 0; i < 200; i++) {
        loader.schedule()
        await vi.advanceTimersByTimeAsync(10) // 200 messages over 2 s, each request takes 100 ms
      }
      await vi.advanceTimersByTimeAsync(1000)
      for (let i = 1; i < starts.length; i++)
        expect(starts[i]! - starts[i - 1]!).toBeGreaterThanOrEqual(500)
      expect(starts.length).toBeGreaterThanOrEqual(4)
      expect(starts.length).toBeLessThanOrEqual(6)
      loader.dispose()
    })

    it('the throttle counts from the end of a request slower than the throttle (follow-up 14)', async () => {
      vi.useFakeTimers()
      const starts: number[] = []
      const ends: number[] = []
      const t0 = Date.now()
      const loader = createReloader(
        () => {
          starts.push(Date.now() - t0)
          return new Promise<number>((resolve) =>
            setTimeout(() => {
              ends.push(Date.now() - t0)
              resolve(1)
            }, 800),
          )
        },
        () => {},
      )
      for (let i = 0; i < 400; i++) {
        loader.schedule()
        await vi.advanceTimersByTimeAsync(10) // 400 messages over 4 s, each request takes 800 ms
      }
      await vi.advanceTimersByTimeAsync(3000)
      expect(starts.length).toBeGreaterThanOrEqual(3)
      // A pause of at least the throttle between one answer and the next request.
      for (let i = 1; i < starts.length; i++)
        expect(starts[i]! - ends[i - 1]!).toBeGreaterThanOrEqual(500)
      // The last message (at about 4 s) is still covered by a request that started after it.
      expect(starts[starts.length - 1]!).toBeGreaterThanOrEqual(3990)
      loader.dispose()
    })

    it('a message soon after a slow answer waits out the throttle from that answer', async () => {
      vi.useFakeTimers()
      let calls = 0
      const loader = createReloader(
        () => {
          calls++
          return new Promise<number>((resolve) => setTimeout(() => resolve(1), 800))
        },
        () => {},
      )
      loader.schedule() // leading, at once
      await vi.advanceTimersByTimeAsync(900) // answered at 800 ms
      loader.schedule()
      await vi.advanceTimersByTimeAsync(0)
      expect(calls).toBe(1) // not back to back with the answer
      await vi.advanceTimersByTimeAsync(400) // 500 ms after the answer
      expect(calls).toBe(2)
      loader.dispose()
    })

    it('an explicit load during a request still runs right after it (not throttled)', async () => {
      const answers = [deferred<number>(), deferred<number>()]
      let calls = 0
      const loader = createReloader(
        () => answers[calls++]!.promise,
        () => {},
      )
      const first = loader.load()
      loader.schedule()
      const second = loader.load()
      answers[0]!.resolve(1)
      await Promise.resolve()
      await Promise.resolve()
      expect(calls).toBe(2)
      answers[1]!.resolve(2)
      await Promise.all([first, second])
    })

    it('neither onError nor the caller sees the failure of an invalidated request', async () => {
      const answer = deferred<number>()
      const onError = vi.fn<(error: unknown) => void>()
      const loader = createReloader(
        () => answer.promise,
        () => {},
        onError,
      )
      const load = loader.load()
      loader.invalidate()
      answer.reject(new Error('401'))
      await expect(load).resolves.toBeUndefined()
      expect(onError).not.toHaveBeenCalled()
    })

    it('nothing applies or reports after dispose(), and load() then does nothing', async () => {
      const answer = deferred<number>()
      const apply = vi.fn<(value: number) => void>()
      const onError = vi.fn<(error: unknown) => void>()
      let calls = 0
      const loader = createReloader(
        () => {
          calls++
          return answer.promise
        },
        apply,
        onError,
      )
      const load = loader.load()
      loader.dispose()
      answer.reject(new Error('gone'))
      await expect(load).resolves.toBeUndefined()
      expect(onError).not.toHaveBeenCalled()
      await loader.load()
      loader.schedule()
      expect(calls).toBe(1)
      expect(apply).not.toHaveBeenCalled()
    })

    it('cancel() drops a pending throttled request (logout) and the queued rerun', async () => {
      vi.useFakeTimers()
      let calls = 0
      const loader = createReloader(
        async () => ++calls,
        () => {},
      )
      loader.schedule() // leading
      await vi.advanceTimersByTimeAsync(0)
      loader.schedule() // trailing, in 500 ms
      expect(calls).toBe(1)
      loader.cancel()
      await vi.advanceTimersByTimeAsync(1000)
      expect(calls).toBe(1)
      // Still usable afterwards (the next account).
      await loader.load()
      expect(calls).toBe(2)
    })

    it('cancel() during a request drops its answer and the reruns queued behind it', async () => {
      const answer = deferred<number>()
      const apply = vi.fn<(value: number) => void>()
      let calls = 0
      const loader = createReloader(() => {
        calls++
        return answer.promise
      }, apply)
      const load = loader.load()
      void loader.load() // queues a rerun
      loader.schedule()
      loader.cancel()
      answer.resolve(1)
      await load
      expect(calls).toBe(1)
      expect(apply).not.toHaveBeenCalled()
    })

    it('load() replaces a pending scheduled request', async () => {
      vi.useFakeTimers()
      let calls = 0
      const loader = createReloader(
        async () => ++calls,
        () => {},
      )
      loader.schedule()
      await vi.advanceTimersByTimeAsync(0)
      loader.schedule() // timer
      await loader.load()
      expect(calls).toBe(2)
      await vi.advanceTimersByTimeAsync(1000)
      expect(calls).toBe(2)
      loader.dispose()
    })
  })
})
