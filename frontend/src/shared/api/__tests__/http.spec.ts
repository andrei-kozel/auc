import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  ApiError,
  CodeNetwork,
  api,
  isApiError,
  isUnauthorized,
  parseRetryAfter,
  requestTimeout,
} from '../http'
import { CodeInternal } from '../generated/dto'
import { json, mockFetch, noContent } from '@/__tests__/fetchMock'

afterEach(() => {
  vi.unstubAllGlobals()
})

async function failure(promise: Promise<unknown>): Promise<ApiError> {
  try {
    await promise
  } catch (error) {
    if (error instanceof ApiError) return error
    throw error
  }
  throw new Error('expected the request to fail')
}

describe('http', () => {
  it('GETs same-origin JSON without a body or Content-Type', async () => {
    const { requests } = mockFetch(() => json(200, { ok: true }))
    await expect(api.get('/api/v1/me')).resolves.toEqual({ ok: true })
    expect(requests[0]).toMatchObject({
      method: 'GET',
      url: '/api/v1/me',
      credentials: 'same-origin',
      body: undefined,
    })
    expect(requests[0]?.headers['accept']).toBe('application/json')
    expect(requests[0]?.headers['content-type']).toBeUndefined()
  })

  it('POSTs a JSON body ({} by default) with Content-Type', async () => {
    const { requests } = mockFetch(() => noContent())
    await expect(api.post('/api/v1/auth/logout')).resolves.toBeUndefined()
    await api.post('/api/v1/me/handle', { handle: 'abc' })
    expect(requests[0]?.body).toEqual({})
    expect(requests[0]?.headers['content-type']).toBe('application/json')
    expect(requests[1]?.body).toEqual({ handle: 'abc' })
  })

  it('turns an ErrorBody into an ApiError', async () => {
    mockFetch(() => json(409, { code: 'handle_taken', message: 'taken' }))
    const error = await failure(api.post('/api/v1/me/handle', { handle: 'abc' }))
    expect(error).toMatchObject({ status: 409, code: 'handle_taken', message: 'taken' })
    expect(isApiError(error, 'handle_taken')).toBe(true)
    expect(isApiError(error, 'has_handle')).toBe(false)
  })

  it('keeps the optional ErrorBody fields (seq, seqs, auctionId, limit)', async () => {
    mockFetch(() => json(409, { code: 'conflict', message: 'stale', seq: 42 }))
    expect(await failure(api.post('/x'))).toMatchObject({ code: 'conflict', seq: 42 })
    mockFetch(() => json(409, { code: 'dependents', message: 'd', seqs: [3, 4] }))
    expect(await failure(api.post('/x'))).toMatchObject({ seqs: [3, 4] })
    mockFetch(() => json(409, { code: 'live_auction_exists', message: 'l', auctionId: 'a1' }))
    expect(await failure(api.post('/x'))).toMatchObject({ auctionId: 'a1' })
    mockFetch(() => json(409, { code: 'limit', message: 'l', limit: 'bids' }))
    const limit = await failure(api.post('/x'))
    expect(limit).toMatchObject({ code: 'limit', limit: 'bids' })
    expect(limit.seq).toBeUndefined()
  })

  it('keeps the split of an unsettled_redemptions count (review M22)', async () => {
    mockFetch(() =>
      json(409, {
        code: 'unsettled_redemptions',
        message: 'u',
        count: 6,
        ended: 3,
        live: 2,
        inProgress: 1,
      }),
    )
    expect(await failure(api.post('/x'))).toMatchObject({
      count: 6,
      ended: 3,
      live: 2,
      inProgress: 1,
    })
    mockFetch(() => json(409, { code: 'unsettled_redemptions', message: 'u', count: 6, live: '2' }))
    const old = await failure(api.post('/x'))
    expect(old.ended).toBeUndefined()
    expect(old.live).toBeUndefined()
  })

  it('reads Retry-After on 429', async () => {
    mockFetch(() =>
      json(429, { code: 'rate_limited', message: 'slow down' }, { 'Retry-After': '7' }),
    )
    const error = await failure(api.get('/api/v1/handles/abc'))
    expect(error).toMatchObject({ status: 429, code: 'rate_limited', retryAfter: 7 })
  })

  it('derives a code from the status when the body is not an ErrorBody', async () => {
    mockFetch(() => new Response('<html>Bad gateway</html>', { status: 503 }))
    expect(await failure(api.get('/x'))).toMatchObject({ status: 503, code: 'unavailable' })
    mockFetch(() => new Response('', { status: 401 }))
    expect(await failure(api.get('/x'))).toMatchObject({ status: 401, code: 'unauthorized' })
    mockFetch(() => new Response('oops', { status: 500 }))
    expect(await failure(api.get('/x'))).toMatchObject({ status: 500, code: 'internal' })
  })

  it('reports a network failure as status 0, code network', async () => {
    mockFetch(() => Promise.reject(new TypeError('Failed to fetch')))
    expect(await failure(api.get('/x'))).toMatchObject({ status: 0, code: CodeNetwork })
  })

  it('passes aborts through untouched', async () => {
    mockFetch(() => Promise.reject(new DOMException('aborted', 'AbortError')))
    await expect(api.get('/x', { signal: new AbortController().signal })).rejects.toMatchObject({
      name: 'AbortError',
    })
  })

  it('passes a custom abort reason through instead of calling it a network failure', async () => {
    const controller = new AbortController()
    const reason = new Error('navigated away')
    controller.abort(reason)
    mockFetch(() => Promise.reject(reason))
    await expect(api.get('/x', { signal: controller.signal })).rejects.toBe(reason)
  })

  it('still reports a timeout as a network failure', async () => {
    const controller = new AbortController()
    const reason = new DOMException('timed out', 'TimeoutError')
    controller.abort(reason)
    mockFetch(() => Promise.reject(reason))
    expect(await failure(api.get('/x', { signal: controller.signal }))).toMatchObject({
      status: 0,
      code: CodeNetwork,
    })
  })

  it('gives up on a request that never answers (default timeout, nit)', async () => {
    vi.useFakeTimers()
    vi.stubGlobal(
      'fetch',
      vi.fn(
        (_input: unknown, init: RequestInit = {}) =>
          new Promise((_resolve, reject) => {
            init.signal?.addEventListener('abort', () => reject(init.signal?.reason))
          }),
      ),
    )
    const pending = failure(api.get('/x'))
    await vi.advanceTimersByTimeAsync(requestTimeout.ms)
    expect(await pending).toMatchObject({ status: 0, code: CodeNetwork })
    vi.useRealTimers()
  })

  it('still lets the caller abort before the timeout', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(
        (_input: unknown, init: RequestInit = {}) =>
          new Promise((_resolve, reject) => {
            init.signal?.addEventListener('abort', () => reject(init.signal?.reason))
          }),
      ),
    )
    const controller = new AbortController()
    const reason = new Error('navigated away')
    const pending = api.get('/x', { signal: controller.signal })
    controller.abort(reason)
    await expect(pending).rejects.toBe(reason)
  })

  it('rejects a 2xx body that is not JSON as internal instead of resolving undefined', async () => {
    mockFetch(() => new Response('<html>app shell</html>', { status: 200 }))
    expect(await failure(api.get('/api/v1/me'))).toMatchObject({ status: 200, code: CodeInternal })
    mockFetch(() => new Response('{"user":', { status: 200 })) // truncated
    expect(await failure(api.get('/api/v1/me'))).toMatchObject({ status: 200, code: CodeInternal })
  })

  it('resolves an empty 2xx body (not only 204) as undefined', async () => {
    mockFetch(() => new Response('', { status: 200 }))
    await expect(api.get('/x')).resolves.toBeUndefined()
  })

  it('reports a body that fails mid-read as a network failure', async () => {
    mockFetch(() => {
      const response = new Response('{}', { status: 200 })
      vi.spyOn(response, 'text').mockRejectedValue(new TypeError('network error'))
      return response
    })
    expect(await failure(api.get('/x'))).toMatchObject({ status: 0, code: CodeNetwork })
  })

  it('passes an abort during the body read through untouched', async () => {
    mockFetch(() => {
      const response = new Response('{}', { status: 200 })
      vi.spyOn(response, 'text').mockRejectedValue(new DOMException('aborted', 'AbortError'))
      return response
    })
    await expect(api.get('/x')).rejects.toMatchObject({ name: 'AbortError' })
  })

  it('keeps the status of an error response whose body cannot be read', async () => {
    mockFetch(() => {
      const response = new Response('', { status: 401 })
      vi.spyOn(response, 'text').mockRejectedValue(new TypeError('network error'))
      return response
    })
    const error = await failure(api.get('/x'))
    expect(error).toMatchObject({ status: 401, code: 'unauthorized' })
    expect(isUnauthorized(error)).toBe(true)
  })

  it('parses Retry-After as seconds or an HTTP date', () => {
    const now = Date.parse('2026-11-21T10:00:00Z')
    expect(parseRetryAfter('12', now)).toBe(12)
    expect(parseRetryAfter('Sat, 21 Nov 2026 10:00:30 GMT', now)).toBe(30)
    expect(parseRetryAfter(null)).toBeUndefined()
    expect(parseRetryAfter('soon')).toBeUndefined()
  })

  it('ignores a Retry-After of zero, in the past, or too large to be finite', () => {
    const now = Date.parse('2026-11-21T10:00:00Z')
    expect(parseRetryAfter('0', now)).toBeUndefined()
    expect(parseRetryAfter('Sat, 21 Nov 2026 09:00:00 GMT', now)).toBeUndefined()
    expect(parseRetryAfter('9'.repeat(400), now)).toBeUndefined()
  })
})
