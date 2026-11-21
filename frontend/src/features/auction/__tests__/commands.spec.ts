import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { json, mockFetch } from '@/__tests__/fetchMock'
import { retry, sendCommand } from '../commands'

const sleeps: number[] = []
const realSleep = retry.sleep

beforeEach(() => {
  sleeps.length = 0
  retry.sleep = async (ms: number) => {
    sleeps.push(ms)
  }
})

afterEach(() => {
  retry.sleep = realSleep
  vi.unstubAllGlobals()
})

describe('sendCommand', () => {
  it('posts {clientCmdId, type, payload, expectSeq} and resolves the result', async () => {
    const { requests } = mockFetch(() => json(200, { seq: 9, firstSeq: 8 }))
    await expect(
      sendCommand('a 1', 'lot.rename', { lotId: 'l1', name: 'X' }, { expectSeq: 7 }),
    ).resolves.toEqual({ seq: 9, firstSeq: 8 })
    expect(requests[0]?.url).toBe('/api/v1/auctions/a%201/commands')
    expect(requests[0]?.body).toMatchObject({
      type: 'lot.rename',
      payload: { lotId: 'l1', name: 'X' },
      expectSeq: 7,
    })
    const sent = requests[0]?.body as { clientCmdId: string } | undefined
    expect(sent?.clientCmdId).toMatch(/^[A-Za-z0-9_-]{1,64}$/)
  })

  it('retries network errors and 503 busy/unavailable with the same clientCmdId', async () => {
    let calls = 0
    const { requests } = mockFetch(() => {
      calls += 1
      if (calls === 1) return Promise.reject(new TypeError('Failed to fetch'))
      if (calls === 2) return json(503, { code: 'busy', message: 'b' }, { 'Retry-After': '1' })
      if (calls === 3) return json(503, { code: 'unavailable', message: 'u' })
      return json(200, { seq: 2, firstSeq: 2 })
    })
    await expect(sendCommand('a', 'timer.start', {})).resolves.toEqual({ seq: 2, firstSeq: 2 })
    const ids = requests.map((r) => (r.body as { clientCmdId: string }).clientCmdId)
    expect(new Set(ids).size).toBe(1)
    expect(sleeps).toEqual([500, 1000, 2000])
  })

  it('gives up after three retries', async () => {
    const { requests } = mockFetch(() => json(503, { code: 'unavailable', message: 'u' }))
    await expect(sendCommand('a', 'timer.start', {})).rejects.toMatchObject({ code: 'unavailable' })
    expect(requests).toHaveLength(4)
  })

  it('does not retry domain errors', async () => {
    const { requests } = mockFetch(() =>
      json(409, { code: 'limit', message: 'too many', limit: 'bids' }),
    )
    await expect(
      sendCommand('a', 'queue.add', { nickname: 'x', message: '', amount: 1 }),
    ).rejects.toMatchObject({
      code: 'limit',
      limit: 'bids',
    })
    expect(requests).toHaveLength(1)
  })

  it('does not retry 429 rate_limited (lots.clear / lots.replace / undo are rate-limited)', async () => {
    const { requests } = mockFetch(() =>
      json(429, { code: 'rate_limited', message: 'slow down' }, { 'Retry-After': '3' }),
    )
    await expect(sendCommand('a', 'lots.clear', {})).rejects.toMatchObject({
      code: 'rate_limited',
      retryAfter: 3,
    })
    expect(requests).toHaveLength(1)
    expect(sleeps).toEqual([])
  })

  it('retries 502/504 (proxy could not reach the server) with the same id and reports retries', async () => {
    let calls = 0
    const { requests } = mockFetch(() => {
      calls += 1
      return calls < 3
        ? new Response('bad gateway', { status: calls === 1 ? 502 : 504 })
        : json(200, { seq: 1, firstSeq: 1 })
    })
    const retries: number[] = []
    await sendCommand('a', 'timer.start', {}, { onRetry: (_e, attempt) => retries.push(attempt) })
    expect(requests).toHaveLength(3)
    expect(retries).toEqual([1, 2])
  })
})

describe('retry.sleep (M29)', () => {
  it('rejects at once when the signal is already aborted', async () => {
    const controller = new AbortController()
    controller.abort(new DOMException('gone', 'AbortError'))
    const started = Date.now()
    await expect(realSleep(10_000, controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    expect(Date.now() - started).toBeLessThan(1000)
  })

  it('rejects when aborted while waiting', async () => {
    vi.useFakeTimers()
    const controller = new AbortController()
    const sleeping = realSleep(10_000, controller.signal)
    controller.abort(new DOMException('gone', 'AbortError'))
    await expect(sleeping).rejects.toMatchObject({ name: 'AbortError' })
    vi.useRealTimers()
  })

  it('removes its abort listener once it resolved', async () => {
    vi.useFakeTimers()
    const controller = new AbortController()
    const remove = vi.spyOn(controller.signal, 'removeEventListener')
    const sleeping = realSleep(100, controller.signal)
    await vi.advanceTimersByTimeAsync(100)
    await expect(sleeping).resolves.toBeUndefined()
    expect(remove).toHaveBeenCalledWith('abort', expect.any(Function))
    controller.abort()
    vi.useRealTimers()
  })
})
