import { afterEach, describe, it, expect, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia } from 'pinia'
import App from '../App.vue'
import { createAppI18n } from '@/shared/i18n'
import { routes } from '@/router/routes'
import { installAuthGuards } from '@/router/guards'
import { json, mockApi } from './fetchMock'
import { publicAuctionList, publicStreamer } from '@/features/public/__fixtures__/public'

describe('App', () => {
  it('renders the routed view and the toast region', async () => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/', component: { template: '<p>home</p>' } }],
    })
    await router.push('/')
    await router.isReady()
    const wrapper = mount(App, {
      global: { plugins: [router, createPinia(), createAppI18n('en')] },
    })
    expect(wrapper.text()).toContain('home')
    expect(wrapper.find('[role="status"][aria-live="polite"]').exists()).toBe(true)
    expect(wrapper.find('section[aria-label="Notifications"]').exists()).toBe(true)
  })
})

describe('App on public pages (m5-design §9.2)', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  /** The app's real routes and guards on a memory history. */
  async function mountAt(path: string) {
    const pinia = createPinia()
    const router = createRouter({ history: createMemoryHistory(), routes })
    const wrapper = mount(App, {
      global: { plugins: [router, pinia, createAppI18n('en')] },
    })
    installAuthGuards(router)
    await router.push(path)
    await router.isReady()
    await flushPromises()
    return { wrapper, router }
  }

  const publicRoutes = {
    'GET /api/public/s/carlic_live': () => json(200, publicStreamer()),
    'GET /api/public/s/carlic_live/auctions': () => json(200, publicAuctionList()),
  }

  it('/@handle requests only /api/public, without cookies, and leaves the app-wide pieces out', async () => {
    const { requests } = mockApi(publicRoutes)
    const { wrapper } = await mountAt('/@carlic_live')
    await vi.waitFor(() => expect(wrapper.text()).toContain('Friday games night'))
    expect(requests.length).toBeGreaterThan(0)
    expect(requests.every((r) => r.url.startsWith('/api/public/'))).toBe(true)
    expect(requests.every((r) => r.credentials === 'omit')).toBe(true)
    expect(wrapper.findComponent({ name: 'AppChrome' }).exists()).toBe(false)
  })

  it('sends /@Handle to the lower-case address', async () => {
    mockApi(publicRoutes)
    const { router } = await mountAt('/@Carlic_Live')
    expect(router.currentRoute.value.fullPath).toBe('/@carlic_live')
  })

  it('mounts the app-wide pieces in the signed-in app', async () => {
    mockApi({ 'GET /api/v1/me': () => json(401, { code: 'unauthorized', message: 'x' }) })
    const { wrapper } = await mountAt('/login')
    await vi.waitFor(() => expect(wrapper.findComponent({ name: 'AppChrome' }).exists()).toBe(true))
  })
})
