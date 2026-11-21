import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { browser, useAuthStore } from '../store'
import { getRealtimeClient, peekRealtimeClient } from '@/shared/api/ws'
import type { Me } from '@/shared/api/generated/dto'
import { ApiError } from '@/shared/api/http'
import { deferred, json, lastOf, mockApi, noContent } from '@/__tests__/fetchMock'

const me: Me = {
  user: { id: 'u1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic' },
}

beforeEach(() => {
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('auth store', () => {
  it('fetchMe: authenticated on 200', async () => {
    mockApi({ 'GET /api/v1/me': () => json(200, me) })
    const auth = useAuthStore()
    expect(auth.status).toBe('idle')
    const pending = auth.fetchMe()
    expect(auth.status).toBe('loading')
    await expect(pending).resolves.toEqual(me)
    expect(auth.status).toBe('authenticated')
    expect(auth.me).toEqual(me)
    expect(auth.isAuthenticated).toBe(true)
    expect(auth.hasHandle).toBe(true)
  })

  it('fetchMe: anonymous on 401', async () => {
    mockApi({ 'GET /api/v1/me': () => json(401, { code: 'unauthorized', message: 'no' }) })
    const auth = useAuthStore()
    await expect(auth.fetchMe()).resolves.toBeNull()
    expect(auth.status).toBe('anonymous')
    expect(auth.me).toBeNull()
  })

  it('fetchMe: concurrent calls share one request', async () => {
    const response = deferred<Response>()
    let calls = 0
    const { fn } = mockApi({
      'GET /api/v1/me': () => (++calls === 1 ? response.promise : json(200, me)),
    })
    const auth = useAuthStore()
    const first = auth.fetchMe()
    const second = auth.fetchMe()
    response.resolve(json(200, { ...me, streamer: null }))
    const [a, b] = await Promise.all([first, second])
    expect(a).toEqual(b)
    expect(fn).toHaveBeenCalledTimes(1)
    expect(auth.hasHandle).toBe(false)

    await auth.ensureLoaded()
    expect(fn).toHaveBeenCalledTimes(1)
    await auth.fetchMe()
    expect(fn).toHaveBeenCalledTimes(2)
  })

  it('fetchMe: other failures reject and keep the previous state', async () => {
    mockApi({ 'GET /api/v1/me': () => json(503, { code: 'unavailable', message: 'later' }) })
    const auth = useAuthStore()
    await expect(auth.fetchMe()).rejects.toBeInstanceOf(ApiError)
    expect(auth.status).toBe('idle')
    expect(auth.loadError?.code).toBe('unavailable')
  })

  it('login: navigates the whole page to Twitch with a sanitised returnTo', () => {
    const assign = vi.spyOn(browser, 'assign').mockImplementation(() => {})
    const auth = useAuthStore()
    auth.login('/settings?tab=a')
    auth.login('//evil.example')
    auth.login()
    expect(assign.mock.calls.map(([url]) => url)).toEqual([
      '/api/v1/auth/twitch/login?returnTo=%2Fsettings%3Ftab%3Da',
      '/api/v1/auth/twitch/login?returnTo=%2F',
      '/api/v1/auth/twitch/login?returnTo=%2F',
    ])
  })

  it('logout and logoutAll POST {} as JSON and clear the user', async () => {
    const { requests } = mockApi({
      'GET /api/v1/me': () => json(200, me),
      'POST /api/v1/auth/logout': () => noContent(),
      'POST /api/v1/auth/logout-all': () => noContent(),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    await auth.logout()
    expect(auth.status).toBe('anonymous')
    expect(auth.me).toBeNull()

    await auth.fetchMe()
    await auth.logoutAll()
    expect(auth.status).toBe('anonymous')

    const posts = requests.filter((r) => r.method === 'POST')
    expect(posts.map((r) => r.url)).toEqual(['/api/v1/auth/logout', '/api/v1/auth/logout-all'])
    for (const post of posts) {
      expect(post.body).toEqual({})
      expect(post.headers['content-type']).toBe('application/json')
    }
  })

  it('logout: a 401 counts as logged out; other errors keep the session', async () => {
    let logoutStatus = 401
    mockApi({
      'GET /api/v1/me': () => json(200, me),
      'POST /api/v1/auth/logout': () => json(logoutStatus, { code: 'x', message: 'x' }),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    await expect(auth.logout()).resolves.toBeUndefined()
    expect(auth.status).toBe('anonymous')

    await auth.fetchMe()
    logoutStatus = 500
    await expect(auth.logout()).rejects.toBeInstanceOf(ApiError)
    expect(auth.status).toBe('authenticated')
    expect(auth.me).toEqual(me)
  })

  it('claimHandle: stores the returned user', async () => {
    const { requests } = mockApi({
      'GET /api/v1/me': () => json(200, { ...me, streamer: null, suggestedHandle: 'carlic' }),
      'POST /api/v1/me/handle': () => json(201, me),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    await expect(auth.claimHandle('carlic')).resolves.toEqual(me)
    expect(auth.me?.streamer?.handle).toBe('carlic')
    expect(lastOf(requests)?.body).toEqual({ handle: 'carlic' })
  })

  it('fetchMe: stays authenticated while a refetch runs', async () => {
    const second = deferred<Response>()
    let calls = 0
    mockApi({ 'GET /api/v1/me': () => (++calls === 1 ? json(200, me) : second.promise) })
    const auth = useAuthStore()
    await auth.fetchMe()
    const refetch = auth.fetchMe()
    expect(auth.isAuthenticated).toBe(true)
    expect(auth.status).toBe('authenticated')
    second.resolve(json(200, { ...me, streamer: null }))
    await refetch
    expect(auth.hasHandle).toBe(false)
  })

  it('fetchMe: an answer that arrives after logout is ignored', async () => {
    const late = deferred<Response>()
    let calls = 0
    const { fn } = mockApi({
      'GET /api/v1/me': () => (++calls === 1 ? json(200, me) : late.promise),
      'POST /api/v1/auth/logout': () => noContent(),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    const stale = auth.fetchMe()
    await auth.logout()
    late.resolve(json(200, me))
    await stale
    expect(auth.status).toBe('anonymous')
    expect(auth.me).toBeNull()

    // The stale request is not shared with later callers either.
    const getsBefore = fn.mock.calls.length
    void auth.fetchMe().catch(() => undefined)
    expect(fn.mock.calls.length).toBe(getsBefore + 1)
  })

  it('fetchMe: a failure that arrives after logout does not set loadError', async () => {
    const late = deferred<Response>()
    let calls = 0
    mockApi({
      'GET /api/v1/me': () => (++calls === 1 ? json(200, me) : late.promise),
      'POST /api/v1/auth/logout': () => noContent(),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    const stale = auth.fetchMe()
    await auth.logout()
    late.resolve(json(503, { code: 'unavailable', message: 'down' }))
    await expect(stale).rejects.toBeInstanceOf(ApiError)
    expect(auth.status).toBe('anonymous')
    expect(auth.loadError).toBeNull()
  })

  it('fetchMe: an answer that arrives after claimHandle is ignored', async () => {
    const late = deferred<Response>()
    let calls = 0
    mockApi({
      'GET /api/v1/me': () => (++calls === 1 ? json(200, { ...me, streamer: null }) : late.promise),
      'POST /api/v1/me/handle': () => json(201, me),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    const stale = auth.fetchMe()
    await auth.claimHandle('carlic')
    late.resolve(json(200, { ...me, streamer: null }))
    await stale
    expect(auth.hasHandle).toBe(true)
    expect(auth.me?.streamer?.handle).toBe('carlic')
  })

  it('logout and claimHandle clear a previous loadError', async () => {
    let meStatus = 200
    mockApi({
      'GET /api/v1/me': () =>
        meStatus === 200 ? json(200, me) : json(503, { code: 'unavailable', message: 'down' }),
      'POST /api/v1/auth/logout': () => noContent(),
      'POST /api/v1/me/handle': () => json(201, me),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    meStatus = 503
    await expect(auth.fetchMe()).rejects.toBeInstanceOf(ApiError)
    expect(auth.loadError?.code).toBe('unavailable')
    expect(auth.isAuthenticated).toBe(true)
    await auth.logout()
    expect(auth.loadError).toBeNull()

    await expect(auth.fetchMe()).rejects.toBeInstanceOf(ApiError)
    expect(auth.loadError?.code).toBe('unavailable')
    await auth.claimHandle('carlic')
    expect(auth.loadError).toBeNull()
  })

  it('logout closes the realtime client only if it exists', async () => {
    mockApi({ 'POST /api/v1/auth/logout': () => noContent() })
    const auth = useAuthStore()
    expect(peekRealtimeClient()).toBeUndefined()
    await auth.logout()
    expect(peekRealtimeClient()).toBeUndefined()

    const close = vi.spyOn(getRealtimeClient(), 'close')
    await auth.logout()
    expect(close).toHaveBeenCalledTimes(1)
  })

  it('a failed logout keeps the realtime connection', async () => {
    mockApi({ 'POST /api/v1/auth/logout': () => json(500, { code: 'internal', message: 'x' }) })
    const auth = useAuthStore()
    const close = vi.spyOn(getRealtimeClient(), 'close')
    await expect(auth.logout()).rejects.toBeInstanceOf(ApiError)
    expect(close).not.toHaveBeenCalled()
  })

  it('claimHandle: rejects with the API error code', async () => {
    mockApi({
      'POST /api/v1/me/handle': () => json(409, { code: 'handle_taken', message: 'taken' }),
    })
    const auth = useAuthStore()
    await expect(auth.claimHandle('carlic')).rejects.toMatchObject({ code: 'handle_taken' })
  })

  it('claimHandle answering after logout does not sign back in (L28)', async () => {
    const claimed = deferred<Response>()
    mockApi({
      'GET /api/v1/me': () => json(200, { ...me, streamer: null }),
      'POST /api/v1/me/handle': () => claimed.promise,
      'POST /api/v1/auth/logout': () => noContent(),
    })
    const auth = useAuthStore()
    await auth.fetchMe()
    const claiming = auth.claimHandle('carlic')
    await auth.logout()
    claimed.resolve(json(200, me))
    await claiming
    expect(auth.status).toBe('anonymous')
    expect(auth.me).toBeNull()
  })
})
