import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { getActivePinia } from 'pinia'
import { deferred, json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { disposeStores } from '@/__tests__/pinia'
import { setRealtimeClient } from '@/shared/api/ws'
import { useToast } from '@/shared/ui'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import { useIntegrationsStore } from '@/features/integrations/store'
import { twitchItem } from '@/features/integrations/__fixtures__/integrations'
import AppShell from '../AppShell.vue'

const wrappers: VueWrapper[] = []

/** Only the clock is faked: the throttle reads Date.now(); promises and fetch stay real. */
function later(ms: number) {
  vi.setSystemTime(Date.now() + ms)
}

async function mountShell(path = '/history') {
  const mounted = await mountView(AppShell, path)
  wrappers.push(mounted.wrapper)
  await flushPromises()
  return mounted
}

const reauth = () => twitchItem({ status: 'needs_reauth', errorCode: 'token_revoked' })
const banner = (wrapper: VueWrapper) => wrapper.find('[data-test="reauth-banner"]')
const gets = (requests: { method: string; url: string }[]) =>
  requests.filter((r) => r.method === 'GET' && r.url === '/api/v1/integrations').length

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  for (const wrapper of wrappers.splice(0)) wrapper.unmount()
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  vi.useRealTimers()
  useToast().clearAll()
})

describe('AppShell refetches the Twitch status on navigation (M3 review M27, option c)', () => {
  it('a page change shows a revoked connection without a socket, and quietly', async () => {
    let answer: Promise<Response> | Response = json(200, { items: [twitchItem()] })
    const { requests } = mockApi({ 'GET /api/v1/integrations': () => answer })
    const { wrapper, router } = await mountShell()
    const store = useIntegrationsStore()
    expect(gets(requests)).toBe(1) // the banner's first load only
    expect(banner(wrapper).exists()).toBe(false)

    // The token is revoked while this page holds no socket.
    later(2001)
    const slow = deferred<Response>()
    answer = slow.promise
    await router.push('/account')
    await flushPromises()
    expect(gets(requests)).toBe(2)
    expect(store.status).toBe('ready') // no loading state on the way
    slow.resolve(json(200, { items: [reauth()] }))
    await flushPromises()
    expect(banner(wrapper).exists()).toBe(true)
  })

  it('a newly mounted shell (another view) refetches too', async () => {
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
    })
    const { router, i18n } = await mountShell()
    later(2001)
    const next = mount(AppShell, { global: { plugins: [getActivePinia()!, i18n, router] } })
    wrappers.push(next)
    await flushPromises()
    expect(gets(requests)).toBe(2)
  })

  it('at most one refetch per 2 s after the last answer, none while one is out', async () => {
    let answer: Promise<Response> | Response = json(200, { items: [twitchItem()] })
    const { requests } = mockApi({ 'GET /api/v1/integrations': () => answer })
    const { router } = await mountShell()
    expect(gets(requests)).toBe(1)

    await router.push('/account') // right after the first answer
    await flushPromises()
    expect(gets(requests)).toBe(1)

    later(2001)
    const slow = deferred<Response>()
    answer = slow.promise
    await router.push('/settings')
    await flushPromises()
    expect(gets(requests)).toBe(2)
    later(5000)
    await router.push('/redemptions') // the request is still out: skipped, not queued
    await flushPromises()
    expect(gets(requests)).toBe(2)
    answer = json(200, { items: [twitchItem()] })
    slow.resolve(json(200, { items: [twitchItem()] }))
    await flushPromises()
    expect(gets(requests)).toBe(2)

    later(1000) // counted from the answer, not from the request
    await router.push('/history')
    await flushPromises()
    expect(gets(requests)).toBe(2)
    later(1001)
    await router.push('/account')
    await flushPromises()
    expect(gets(requests)).toBe(3)
  })

  it('a failed refetch changes nothing on screen', async () => {
    let answer = json(200, { items: [reauth()] })
    mockApi({ 'GET /api/v1/integrations': () => answer })
    const { wrapper, router } = await mountShell()
    const store = useIntegrationsStore()
    expect(banner(wrapper).exists()).toBe(true)

    later(2001)
    answer = json(503, { code: 'unavailable', message: 'x' })
    await router.push('/account')
    await flushPromises()
    expect(store.status).toBe('ready')
    expect(banner(wrapper).exists()).toBe(true)
    expect(useToast().toasts).toHaveLength(0)
  })

  it('does nothing before the first load and after sign-out', async () => {
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
    })
    const { router } = await mountShell()
    useIntegrationsStore().reset() // sign-out
    later(2001)
    await router.push('/account')
    await flushPromises()
    expect(gets(requests)).toBe(1)
  })
})
