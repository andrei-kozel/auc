import { afterEach, describe, expect, it, vi } from 'vitest'
import { ApiError, CodeNetwork, api, isApiError, parseRetryAfter } from '../http'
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

  it('parses Retry-After as seconds or an HTTP date', () => {
    const now = Date.parse('2026-11-21T10:00:00Z')
    expect(parseRetryAfter('12', now)).toBe(12)
    expect(parseRetryAfter('Sat, 21 Nov 2026 10:00:30 GMT', now)).toBe(30)
    expect(parseRetryAfter('Sat, 21 Nov 2026 09:00:00 GMT', now)).toBe(0)
    expect(parseRetryAfter(null)).toBeUndefined()
    expect(parseRetryAfter('soon')).toBeUndefined()
  })
})
