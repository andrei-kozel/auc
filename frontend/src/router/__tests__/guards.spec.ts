import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter, type RouteRecordRaw } from 'vue-router'
import { installAuthGuards } from '../guards'
import type { Me } from '@/shared/api/generated/dto'
import { json, mockApi } from '@/__tests__/fetchMock'

const view = { template: '<div />' }
const routes: RouteRecordRaw[] = [
  { path: '/', component: view, meta: { requiresStreamer: true } },
  { path: '/settings', component: view, meta: { requiresAuth: true } },
  { path: '/login', component: view, meta: { guestOnly: true } },
  { path: '/onboarding/handle', component: view, meta: { onboarding: true } },
  { path: '/public', component: view },
]

const withHandle: Me = {
  user: { id: 'u1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic' },
}
const withoutHandle: Me = { ...withHandle, streamer: null, suggestedHandle: 'carlic' }

function setupRouter(meResponse: () => Response) {
  const api = mockApi({ 'GET /api/v1/me': meResponse })
  const router = createRouter({ history: createMemoryHistory(), routes })
  installAuthGuards(router)
  return { router, api }
}

async function land(router: ReturnType<typeof setupRouter>['router'], path: string) {
  await router.push(path)
  return router.currentRoute.value.fullPath
}

const anonymous = () => json(401, { code: 'unauthorized', message: 'no session' })

beforeEach(() => {
  setActivePinia(createPinia())
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('auth guards', () => {
  it('sends anonymous users from protected routes to /login with returnTo', async () => {
    const { router } = setupRouter(anonymous)
    expect(await land(router, '/')).toBe('/login?returnTo=/')
    expect(await land(router, '/settings?tab=a')).toBe('/login?returnTo=/settings?tab=a')
    expect(router.currentRoute.value.query.returnTo).toBe('/settings?tab=a')
    expect(await land(router, '/onboarding/handle')).toBe('/login?returnTo=/onboarding/handle')
  })

  it('lets anonymous users see public routes without asking the API, and /login after one check', async () => {
    const { router, api } = setupRouter(anonymous)
    expect(await land(router, '/public')).toBe('/public')
    expect(api.fn).not.toHaveBeenCalled()
    expect(await land(router, '/login')).toBe('/login')
    expect(api.fn).toHaveBeenCalledTimes(1)
  })

  it('sends signed-in users without a handle to onboarding from streamer routes only', async () => {
    const { router } = setupRouter(() => json(200, withoutHandle))
    expect(await land(router, '/')).toBe('/onboarding/handle?returnTo=/')
    expect(await land(router, '/settings')).toBe('/settings')
    expect(await land(router, '/onboarding/handle?returnTo=/settings')).toBe(
      '/onboarding/handle?returnTo=/settings',
    )
  })

  it('lets streamers in and keeps them out of onboarding', async () => {
    const { router } = setupRouter(() => json(200, withHandle))
    expect(await land(router, '/')).toBe('/')
    expect(await land(router, '/onboarding/handle')).toBe('/')
    expect(await land(router, '/onboarding/handle?returnTo=/settings')).toBe('/settings')
    expect(await land(router, '/onboarding/handle?returnTo=//evil.example')).toBe('/')
  })

  it('sends signed-in users away from /login, to a safe returnTo or /', async () => {
    const { router } = setupRouter(() => json(200, withHandle))
    expect(await land(router, '/login')).toBe('/')
    expect(await land(router, '/login?returnTo=/settings')).toBe('/settings')
    expect(await land(router, '/login?returnTo=//evil.example')).toBe('/')
    expect(await land(router, '/login?returnTo=https://evil.example')).toBe('/')
    expect(await land(router, '/login?returnTo=/%5Cevil.example')).toBe('/')
    expect(await land(router, '/login?returnTo=/login')).toBe('/')
  })

  it('asks the API once across navigations', async () => {
    const { router, api } = setupRouter(() => json(200, withHandle))
    await land(router, '/')
    await land(router, '/settings')
    await land(router, '/login')
    expect(api.fn).toHaveBeenCalledTimes(1)
  })

  it('sends protected routes to /login when the API is unreachable; public ones still work', async () => {
    const { router, api } = setupRouter(() => json(503, { code: 'unavailable', message: 'down' }))
    expect(await land(router, '/settings')).toBe('/login?returnTo=/settings')
    // The redirect to /login does not ask a second time: the failure is already known.
    expect(api.fn).toHaveBeenCalledTimes(1)
    expect(await land(router, '/public')).toBe('/public')
    expect(api.fn).toHaveBeenCalledTimes(1)
  })

  it('asks again on the next protected navigation after the API was unreachable', async () => {
    let up = false
    const { router, api } = setupRouter(() =>
      up ? json(200, withHandle) : json(503, { code: 'unavailable', message: 'down' }),
    )
    expect(await land(router, '/settings')).toBe('/login?returnTo=/settings')
    up = true
    expect(await land(router, '/settings')).toBe('/settings')
    expect(api.fn).toHaveBeenCalledTimes(2)
  })
})

describe('moderator home (M4-08)', () => {
  const modRoutes: RouteRecordRaw[] = [
    { path: '/', component: view, meta: { requiresStreamer: true, moderatorHome: true } },
    { path: '/settings', component: view, meta: { requiresStreamer: true } },
    { path: '/mod', component: view, meta: { requiresAuth: true } },
    { path: '/mod/:handle', component: view, meta: { requiresAuth: true } },
    { path: '/login', component: view, meta: { guestOnly: true } },
    { path: '/onboarding/handle', component: view, meta: { onboarding: true } },
  ]

  function setup(me: Me, moderating: () => Response) {
    const api = mockApi({
      'GET /api/v1/me': () => json(200, me),
      'GET /api/v1/moderating': moderating,
    })
    const router = createRouter({ history: createMemoryHistory(), routes: modRoutes })
    installAuthGuards(router)
    return { router, api }
  }

  const alice = {
    streamerId: 'u-alice',
    streamerHandle: 'alice',
    streamerName: 'Alice',
    preset: 'helper',
    permissions: ['placeBids'],
    liveAuction: null,
    display: { hideAmounts: false, showChances: true, pinning: true },
  }

  it('sends a user without a handle who moderates someone from / to /mod', async () => {
    const { router } = setup(withoutHandle, () => json(200, { items: [alice] }))
    expect(await land(router, '/')).toBe('/mod')
  })

  it('only / does that: other streamer routes still ask for a handle', async () => {
    const { router } = setup(withoutHandle, () => json(200, { items: [alice] }))
    expect(await land(router, '/settings')).toBe('/onboarding/handle?returnTo=/settings')
  })

  it('keeps the handle picker for users who moderate nobody, or when the list fails', async () => {
    const none = setup(withoutHandle, () => json(200, { items: [] }))
    expect(await land(none.router, '/')).toBe('/onboarding/handle?returnTo=/')

    setActivePinia(createPinia())
    const failing = setup(withoutHandle, () => json(503, { code: 'unavailable', message: '' }))
    expect(await land(failing.router, '/')).toBe('/onboarding/handle?returnTo=/')
  })

  it('never asks for the list for streamers; /mod pages need only a session', async () => {
    const { router, api } = setup(withHandle, () => json(200, { items: [alice] }))
    expect(await land(router, '/')).toBe('/')
    expect(api.requests.some((r) => r.url === '/api/v1/moderating')).toBe(false)

    setActivePinia(createPinia())
    const other = setup(withoutHandle, () => json(200, { items: [] }))
    expect(await land(other.router, '/mod/alice')).toBe('/mod/alice')
  })
})
