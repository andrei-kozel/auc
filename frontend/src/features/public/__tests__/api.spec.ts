import { afterEach, describe, expect, it, vi } from 'vitest'
import { json, mockFetch } from '@/__tests__/fetchMock'
import { ApiError } from '@/shared/api/http'
import { publicApi, publicFetch, publicUrl } from '../api'
import { publicAuctionList, publicLive } from '../__fixtures__/public'
import type { PublicLive } from '@/shared/api/generated/dto'

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('publicUrl (canonical query, m5-design §3.1)', () => {
  it('keeps the listed order whatever the object order, and skips empty values', () => {
    const names = ['type', 'from', 'to', 'nickname', 'cursor']
    expect(
      publicUrl('carlic_live', '/auctions', names, {
        cursor: 'c2',
        nickname: '',
        to: '2026-11-30',
        type: 'games',
        from: undefined,
      }),
    ).toBe('/api/public/s/carlic_live/auctions?type=games&to=2026-11-30&cursor=c2')
  })

  it('encodes values with %20, never +, so one query has one spelling', () => {
    expect(publicUrl('h_1', '/auctions', ['nickname'], { nickname: 'Kira M&Co' })).toBe(
      '/api/public/s/h_1/auctions?nickname=Kira%20M%26Co',
    )
  })

  it('has no "?" without parameters', () => {
    expect(publicUrl('abc', '/live')).toBe('/api/public/s/abc/live')
    expect(publicUrl('abc')).toBe('/api/public/s/abc')
  })
})

describe('publicFetch', () => {
  it('sends no cookies and passes If-None-Match; Age and ETag come back', async () => {
    const { requests } = mockFetch(() => json(200, publicLive(), { ETag: '"a-41-1"', Age: '1' }))
    const result = await publicFetch<PublicLive>(publicApi.liveUrl('abc'), { etag: '"a-40-1"' })
    expect(requests[0]?.credentials).toBe('omit')
    expect(requests[0]?.headers['if-none-match']).toBe('"a-40-1"')
    expect(result.etag).toBe('"a-41-1"')
    expect(result.ageSeconds).toBe(1)
    expect(result.data?.state).toBe('live')
  })

  it('answers 304 with no data and keeps the ETag', async () => {
    mockFetch(() => new Response(null, { status: 304 }))
    const result = await publicFetch(publicApi.liveUrl('abc'), { etag: '"x"' })
    expect(result.data).toBeNull()
    expect(result.etag).toBe('"x"')
  })

  it('turns error bodies into ApiError with the server code', async () => {
    mockFetch(() => json(404, { code: 'private', message: 'private' }))
    await expect(publicApi.streamer('abc')).rejects.toMatchObject({
      status: 404,
      code: 'private',
    })
  })

  it('reports a failed connection as a network error', async () => {
    mockFetch(() => Promise.reject(new TypeError('Failed to fetch')))
    const error = await publicApi.auctions('abc').catch((e: unknown) => e)
    expect(error).toBeInstanceOf(ApiError)
    expect((error as ApiError).code).toBe('network')
  })

  it('builds every endpoint under /api/public', async () => {
    const { requests } = mockFetch(() => json(200, publicAuctionList()))
    await publicApi.auctions('abc', { type: 'games', nickname: 'kira' })
    await publicApi.auction('abc', 'a 1')
    await publicApi.participants('abc', 'movies')
    await publicApi.lots('abc', 'games')
    await publicApi.config()
    expect(requests.map((r) => r.url)).toEqual([
      '/api/public/s/abc/auctions?type=games&nickname=kira',
      '/api/public/s/abc/auctions/a%201',
      '/api/public/s/abc/participants?type=movies',
      '/api/public/s/abc/lots?type=games',
      '/api/public/config',
    ])
  })
})
