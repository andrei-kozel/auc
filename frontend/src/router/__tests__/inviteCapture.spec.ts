import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { createPinia } from 'pinia'
import { createApp, h, type App } from 'vue'
import { RouterView, type Router } from 'vue-router'
import { createAppI18n } from '@/shared/i18n'
import { json, mockApi, type RecordedRequest } from '@/__tests__/fetchMock'

const token = 'Tq3_-' + 'x'.repeat(38)
const newToken = 'N3w_-' + 'y'.repeat(38)

let app: App | null = null

beforeEach(() => {
  sessionStorage.clear()
  vi.resetModules()
})
afterEach(() => {
  app?.unmount()
  app = null
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const me = { id: 'u1', name: 'Mod', streamer: null }
const preview = (streamerName: string) => ({
  streamerHandle: streamerName.toLowerCase(),
  streamerName,
  preset: 'helper',
  permissions: ['placeBids', 'editLots', 'groupLots'],
  expiresAt: '2026-12-16T10:00:00Z',
})

/** The real router module: its createWebHistory() records the starting URL when imported. */
async function startApp(): Promise<{ router: Router; seen: string[]; root: HTMLElement }> {
  const { default: router } = await import('../index')
  const seen: string[] = []
  // Installed after the app's own guards, like any guard added later.
  router.beforeEach((to) => {
    seen.push(to.fullPath)
  })
  const root = document.createElement('div')
  document.body.appendChild(root)
  app = createApp({ render: () => h(RouterView) })
    .use(createPinia())
    .use(createAppI18n('en'))
    .use(router)
  app.mount(root)
  await router.isReady()
  await flushPromises()
  return { router, seen, root }
}

function expectClean(router: Router, seen: string[], secret: string): void {
  expect(seen.filter((path) => path.includes(secret))).toEqual([])
  expect(router.currentRoute.value.path).toBe('/invite')
  expect(router.currentRoute.value.hash).toBe('')
  expect(router.currentRoute.value.fullPath).not.toContain(secret)
  expect(window.location.hash).toBe('')
  expect(window.location.href).not.toContain(secret)
  expect(JSON.stringify(window.history.state)).not.toContain(secret)
}

/** A signed-in visitor. The preview answers by token: the new one works, others only if live. */
function mockInviteApi(oldIsLive = false): RecordedRequest[] {
  const { requests } = mockApi({
    'GET /api/v1/me': () => json(200, me),
    'POST /api/v1/invites/preview': (request) => {
      const sent = (request.body as { token: string }).token
      if (sent === newToken) return json(200, preview('Fresh'))
      if (oldIsLive) return json(200, preview('Stale'))
      return json(404, { code: 'invite_invalid', message: 'gone' })
    },
  })
  return requests
}

const previewTokens = (requests: RecordedRequest[]) =>
  requests
    .filter((request) => request.url === '/api/v1/invites/preview')
    .map((request) => (request.body as { token: string }).token)

describe('invite token and the real router', () => {
  it('never lets the fragment token reach a guard, the route, the URL or history.state', async () => {
    mockInviteApi(true)
    window.history.replaceState(null, '', `/invite#t=${token}`)

    const { router, seen } = await startApp()

    expect(seen.length).toBeGreaterThan(0)
    expectClean(router, seen, token)
    expect(sessionStorage.getItem('auc.invite')).toBe(token)
  })

  it('picks up a second link pasted into a tab already on /invite (hash-only change)', async () => {
    const requests = mockInviteApi()
    window.history.replaceState(null, '', `/invite#t=${token}`)
    const { router, seen, root } = await startApp()
    await vi.waitFor(() => expect(root.textContent).toContain('not valid'))

    // A real fragment navigation: jsdom, like a browser, adds an entry without state and fires
    // popstate. vue-router answers by writing that URL, token included, into history.state.
    const before = seen.length
    window.location.hash = `#t=${newToken}`
    await vi.waitFor(() => expect(seen.length).toBeGreaterThan(before))
    await flushPromises()

    expectClean(router, seen, newToken)
    await vi.waitFor(() => expect(root.textContent).toContain('Fresh'))
    expect(root.textContent).not.toContain('not valid')
    expect(previewTokens(requests)).toEqual([token, newToken])
    expect(sessionStorage.getItem('auc.invite')).toBe(newToken)
  })

  it('picks up an invite link pushed while the app runs', async () => {
    const requests = mockInviteApi()
    window.history.replaceState(null, '', `/invite#t=${token}`)
    const { router, seen, root } = await startApp()
    await vi.waitFor(() => expect(root.textContent).toContain('not valid'))

    await router.push(`/invite#t=${newToken}`)
    await flushPromises()

    expectClean(router, seen, newToken)
    await vi.waitFor(() => expect(root.textContent).toContain('Fresh'))
    expect(previewTokens(requests)).toEqual([token, newToken])
    expect(sessionStorage.getItem('auc.invite')).toBe(newToken)
  })
})
