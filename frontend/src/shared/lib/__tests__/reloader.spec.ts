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
})
