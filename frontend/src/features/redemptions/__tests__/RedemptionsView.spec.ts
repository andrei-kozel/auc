import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { deferred, json, mockApi, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { reloadThrottle } from '@/shared/lib/reloader'
import { disposeStores } from '@/__tests__/pinia'
import { emitRedemptions, setRealtimeClient } from '@/shared/api/ws'
import type { Redemption } from '@/shared/api/contract'
import type { Me } from '@/shared/api/generated/dto'
import { defaultSettings } from '@/features/settings/store'
import {
  createFakeRealtime,
  type FakeRealtimeClient,
} from '@/features/auction/__fixtures__/fakeRealtime'
import RedemptionsView from '../RedemptionsView.vue'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

function row(id: string, overrides: Partial<Redemption> = {}): Redemption {
  return {
    id,
    source: 'twitch',
    nickname: `viewer_${id}`,
    message: 'Silksong',
    amount: 1000,
    receivedAt: '2026-11-22T19:00:00Z',
    state: 'delivered',
    auctionId: 'auc-1',
    auctionName: 'Friday games night',
    status: 'unfulfilled',
    ...overrides,
  }
}

const page = () => new DOMWrapper(document.body)
let fake: FakeRealtimeClient
/** Mounted pages, unmounted after each test (a leftover page would still answer messages). */
const mountedPages: { unmount(): void }[] = []

beforeEach(() => {
  reloadThrottle.ms = 0
  fake = createFakeRealtime()
  setRealtimeClient(fake)
})

afterEach(() => {
  for (const wrapper of mountedPages.splice(0)) wrapper.unmount()
  reloadThrottle.ms = 500
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

async function mountPage(routes: Record<string, Handler>, hideAmounts = false) {
  const api = mockApi({
    'GET /api/v1/settings': () =>
      json(200, { ...defaultSettings(), display: { ...defaultSettings().display, hideAmounts } }),
    'GET /api/v1/integrations': () => json(200, { items: [] }),
    'GET /api/v1/redemptions?view=recent': () => json(200, { items: [], unsettled: 0 }),
    ...routes,
  })
  const mounted = await mountView(RedemptionsView, '/redemptions', { me, attach: true })
  mountedPages.push(mounted.wrapper)
  await flushPromises()
  return { ...mounted, api }
}

/** Shows the Recent tab (its list mounts the first time it is shown, review L34). */
async function showRecent() {
  await page().findAll('[role="tab"]')[1]?.trigger('click')
  await flushPromises()
}

const unsettledRows = () =>
  page().findAll('[role="tabpanel"]')[0]?.findAll('[data-test="redemption-row"]') ?? []

describe('RedemptionsView (M3-05, M3-06)', () => {
  it('lists unsettled redemptions with their Twitch status and keeps the socket open', async () => {
    await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () =>
        json(200, { items: [row('a'), row('b', { wanted: 'canceled' })], unsettled: 2 }),
    })
    expect(fake.holds).toBe(1)
    const rows = unsettledRows()
    expect(rows).toHaveLength(2)
    // It went to the auction, like all of them: said only when it did not (DT-04).
    expect(rows[0]?.find('[data-test="redemption-state"]').exists()).toBe(false)
    expect(rows[0]?.get('[data-test="redemption-twitch"]').text()).toBe('Open')
    expect(rows[1]?.get('[data-test="redemption-twitch"]').text()).toBe('Refunding…')
    expect(page().get('[role="tab"]').text()).toContain('2')
  })

  it('explains dropped rows and Twitch-side settlements in plain words', async () => {
    await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () => json(200, { items: [], unsettled: 0 }),
      'GET /api/v1/redemptions?view=recent': () =>
        json(200, {
          items: [
            row('d', {
              state: 'dropped',
              reason: 'no_auction',
              status: 'canceled',
              auctionId: undefined,
            }),
            row('s', { status: 'fulfilled', statusError: 'settled_on_twitch' }),
            row('x', { statusError: 'something_raw_from_twitch' }),
          ],
          unsettled: 0,
        }),
    })
    await showRecent()
    const recent = page().findAll('[role="tabpanel"]')[1]
    const rows = recent?.findAll('[data-test="redemption-row"]') ?? []
    const why = rows[0]?.get('[data-test="redemption-state"]')
    expect(why?.text()).toBe('no live auction')
    expect(why?.attributes('title')).toBe('Refunded at once — no live auction')
    expect(rows[0]?.get('[data-test="redemption-twitch"]').text()).toBe('Refunded')
    expect(rows[1]?.get('[data-test="redemption-error"]').text()).toBe('Already accepted on Twitch')
    expect(rows[2]?.get('[data-test="redemption-error"]').text()).toBe('Twitch reported a problem')
    expect(page().findAll('[role="tabpanel"]')[0]?.text()).toContain('Nothing to settle')
  })

  it('refunds the selected rows after a confirm and explains skipped ones', async () => {
    let listed = [row('a'), row('b'), row('c')]
    const { api } = await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () =>
        json(200, { items: listed, unsettled: listed.length }),
      'POST /api/v1/redemptions/actions': () => {
        listed = [row('c')]
        return json(200, {
          accepted: 0,
          refunded: 1,
          skipped: [{ id: 'b', reason: 'live_auction' }],
        })
      },
    })
    const rows = unsettledRows()
    await rows[0]?.get('[data-test="redemption-select"] input').setValue(true)
    await rows[1]?.get('[data-test="redemption-select"] input').setValue(true)
    expect(page().text()).toContain('2 selected')
    await page().findAll('[data-test="redemptions-refund"]')[0]?.trigger('click')
    await flushPromises()
    expect(page().get('[data-test="redemptions-confirm"]').text()).toContain(
      'This can’t be undone — Twitch is updated now.',
    )
    expect(page().text()).toContain('Refund 2 redemptions?')
    await page().get('[data-test="redemptions-confirm-submit"]').trigger('click')
    await flushPromises()

    expect(api.requests.find((r) => r.method === 'POST')?.body).toEqual({
      action: 'refund',
      ids: ['a', 'b'],
    })
    const result = page().get('[data-test="redemptions-result"]').text()
    expect(result).toContain('Accepted 0, refunded 1.')
    expect(result).toContain(
      '1 in the live auction: refund it on the board; accepting happens at the end.',
    )
    expect(unsettledRows()).toHaveLength(1)
  })

  it('labels a redemption the auction refused (dropped, reason rejected)', async () => {
    await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () => json(200, { items: [], unsettled: 0 }),
      'GET /api/v1/redemptions?view=recent': () =>
        json(200, {
          items: [row('r', { state: 'dropped', reason: 'rejected', status: 'canceled' })],
          unsettled: 0,
        }),
    })
    await showRecent()
    const recent = page().findAll('[role="tabpanel"]')[1]
    expect(recent?.get('[data-test="redemption-state"]').text()).toBe('the auction refused it')
    expect(recent?.get('[data-test="redemption-twitch"]').text()).toBe('Refunded')
  })

  it('a refund that stopped part way shows what was done and why the rest failed', async () => {
    await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () =>
        json(200, { items: [row('a'), row('b'), row('c')], unsettled: 3 }),
      'POST /api/v1/redemptions/actions': () =>
        json(200, {
          accepted: 0,
          refunded: 1,
          skipped: [
            { id: 'b', reason: 'failed' },
            { id: 'c', reason: 'failed' },
          ],
          error: 'unavailable',
        }),
    })
    await page().findAll('[data-test="redemptions-select-all"] input')[0]?.setValue(true)
    await page().findAll('[data-test="redemptions-refund"]')[0]?.trigger('click')
    await flushPromises()
    await page().get('[data-test="redemptions-confirm-submit"]').trigger('click')
    await flushPromises()
    const result = page().get('[data-test="redemptions-result"]')
    expect(result.attributes('role')).toBe('alert')
    expect(result.text()).toContain('Accepted 0, refunded 1.')
    expect(result.text()).toContain('2 not refunded: the refund stopped part way.')
    expect(result.text()).toContain(
      'Why it stopped: The service is briefly unavailable. Try again in a moment. Select them and try again.',
    )
  })

  it('select all picks every shown row', async () => {
    await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () =>
        json(200, { items: [row('a'), row('b')], unsettled: 2 }),
    })
    await page().findAll('[data-test="redemptions-select-all"] input')[0]?.setValue(true)
    expect(page().text()).toContain('2 selected')
  })

  it('refetches when the server says redemptions changed', async () => {
    let items = [row('a')]
    await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () => json(200, { items, unsettled: items.length }),
    })
    expect(unsettledRows()).toHaveLength(1)
    items = [row('a'), row('b')]
    emitRedemptions()
    await flushPromises()
    expect(unsettledRows()).toHaveLength(2)
  })

  it('loads the next page with the cursor', async () => {
    const { api } = await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () =>
        json(200, { items: [row('a')], nextCursor: 'c1', unsettled: 2 }),
      'GET /api/v1/redemptions?view=unsettled&cursor=c1': () =>
        json(200, { items: [row('b')], unsettled: 2 }),
    })
    await page().findAll('[data-test="redemptions-more"]')[0]?.trigger('click')
    await flushPromises()
    expect(unsettledRows()).toHaveLength(2)
    expect(api.requests.map((r) => r.url)).toContain('/api/v1/redemptions?view=unsettled&cursor=c1')
  })

  it('a refetch keeps the loaded pages and the selection (review M3)', async () => {
    let first = [row('a'), row('b')]
    await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () =>
        json(200, { items: first, nextCursor: 'c1', unsettled: 4 }),
      'GET /api/v1/redemptions?view=unsettled&cursor=c1': () =>
        json(200, { items: [row('c'), row('d')], unsettled: 4 }),
    })
    await page().findAll('[data-test="redemptions-more"]')[0]?.trigger('click')
    await flushPromises()
    const rows = unsettledRows()
    await rows[3]?.get('[data-test="redemption-select"] input').setValue(true)
    await rows[0]?.get('[data-test="redemption-select"] input').setValue(true)

    first = [row('new'), row('a'), row('b')] // one more arrived
    emitRedemptions()
    await flushPromises()
    expect(unsettledRows()).toHaveLength(5)
    expect(page().text()).toContain('2 selected')
  })

  it('the confirm dialog keeps the rows it asks about while the list changes', async () => {
    let items = [row('a'), row('b')]
    const { api } = await mountPage({
      'GET /api/v1/redemptions?view=unsettled': () => json(200, { items, unsettled: items.length }),
      'POST /api/v1/redemptions/actions': () =>
        json(200, { accepted: 2, refunded: 0, skipped: [] }),
    })
    await page().findAll('[data-test="redemptions-select-all"] input')[0]?.setValue(true)
    await page().findAll('[data-test="redemptions-accept"]')[0]?.trigger('click')
    await flushPromises()
    expect(page().text()).toContain('Accept 2 redemptions?')

    items = [row('a')] // b was settled elsewhere meanwhile
    emitRedemptions()
    await flushPromises()
    expect(page().text()).toContain('Accept 2 redemptions?')
    await page().get('[data-test="redemptions-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(api.requests.find((r) => r.method === 'POST')?.body).toEqual({
      action: 'accept',
      ids: ['a', 'b'],
    })
  })

  it('?tab=recent (the refund toast’s link) opens the Recent list', async () => {
    mockApi({
      'GET /api/v1/settings': () => json(200, defaultSettings()),
      'GET /api/v1/integrations': () => json(200, { items: [] }),
      'GET /api/v1/redemptions?view=unsettled': () => json(200, { items: [], unsettled: 0 }),
      'GET /api/v1/redemptions?view=recent': () => json(200, { items: [row('a')], unsettled: 0 }),
    })
    const { wrapper } = await mountView(RedemptionsView, '/redemptions?tab=recent', {
      me,
      attach: true,
    })
    mountedPages.push(wrapper)
    await flushPromises()
    const selected = page().find('[role="tab"][aria-selected="true"]')
    expect(selected.text()).toContain('Recent')
  })

  it('masks amounts with Hide amounts', async () => {
    await mountPage(
      {
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items: [row('a', { amount: 4321 })], unsettled: 1 }),
      },
      true,
    )
    const amount = unsettledRows()[0]?.get('[data-test="redemption-amount"]').text()
    expect(amount).toBe('•••••')
  })

  describe('M3 review fixes', () => {
    it('a later chunk failing keeps what the first chunks did (M23)', async () => {
      const many = Array.from({ length: 501 }, (_, i) => row(`r${i}`))
      let listed = many
      let posts = 0
      const { api } = await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items: listed, unsettled: listed.length }),
        'POST /api/v1/redemptions/actions': () => {
          posts += 1
          if (posts === 1) {
            listed = many.slice(500)
            return json(200, { accepted: 0, refunded: 500, skipped: [] })
          }
          return json(503, { code: 'unavailable', message: 'busy' }, { 'Retry-After': '1' })
        },
      })
      await page().findAll('[data-test="redemptions-select-all"] input')[0]?.setValue(true)
      await page().findAll('[data-test="redemptions-refund"]')[0]?.trigger('click')
      await flushPromises()
      await page().get('[data-test="redemptions-confirm-submit"]').trigger('click')
      await flushPromises()

      const posted = api.requests.filter((r) => r.method === 'POST')
      expect(posted).toHaveLength(2)
      expect(posted[1]?.body).toMatchObject({ ids: ['r500'] })
      // The dialog closed; the result tells what was done and what was not.
      expect(page().find('[data-test="redemptions-confirm"]').exists()).toBe(false)
      const result = page().get('[data-test="redemptions-result"]')
      expect(result.attributes('role')).toBe('alert')
      expect(result.text()).toContain('Accepted 0, refunded 500.')
      expect(result.text()).toContain('1 not refunded: the refund stopped part way.')
      expect(result.text()).toContain('Why it stopped: The service is briefly unavailable.')
      // Selection cleared and the list refetched (the 500 refunded rows are gone).
      expect(page().text()).not.toContain('selected')
      expect(page().find('[data-test="redemptions-refund"]').exists()).toBe(false)
      expect(unsettledRows()).toHaveLength(1)
    })

    it('an accept whose later chunk fails says the rest was not accepted (M23)', async () => {
      const many = Array.from({ length: 502 }, (_, i) => row(`r${i}`))
      let listed = many
      let posts = 0
      await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items: listed, unsettled: listed.length }),
        'POST /api/v1/redemptions/actions': () => {
          posts += 1
          if (posts === 1) {
            listed = many.slice(500)
            return json(200, { accepted: 500, refunded: 0, skipped: [] })
          }
          return json(503, { code: 'unavailable', message: 'busy' }, { 'Retry-After': '1' })
        },
      })
      await page().findAll('[data-test="redemptions-select-all"] input')[0]?.setValue(true)
      await page().findAll('[data-test="redemptions-accept"]')[0]?.trigger('click')
      await flushPromises()
      await page().get('[data-test="redemptions-confirm-submit"]').trigger('click')
      await flushPromises()

      const result = page().get('[data-test="redemptions-result"]')
      expect(result.text()).toContain('Accepted 500, refunded 0.')
      expect(result.text()).toContain('2 not accepted: accepting stopped part way.')
      expect(result.text()).not.toContain('skipped')
      expect(result.text()).toContain('Why it stopped: The service is briefly unavailable.')
    })

    it('an accept whose first chunk fails keeps the dialog for a retry (M23)', async () => {
      const { api } = await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items: [row('a')], unsettled: 1 }),
        'POST /api/v1/redemptions/actions': () =>
          json(503, { code: 'unavailable', message: 'busy' }, { 'Retry-After': '1' }),
      })
      await page().findAll('[data-test="redemptions-select-all"] input')[0]?.setValue(true)
      await page().findAll('[data-test="redemptions-accept"]')[0]?.trigger('click')
      await flushPromises()
      await page().get('[data-test="redemptions-confirm-submit"]').trigger('click')
      await flushPromises()
      expect(api.requests.filter((r) => r.method === 'POST')).toHaveLength(1)
      expect(page().find('[data-test="redemptions-confirm"]').exists()).toBe(true)
      expect(page().find('[data-test="redemptions-result"]').exists()).toBe(false)
      expect(page().text()).toContain('1 selected')
    })

    it('"Load more" answering after a refetch does not append a stale page (M24)', async () => {
      let first = [row('a'), row('b')]
      const more = deferred<Response>()
      let cursorCalls = 0
      const { api } = await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items: first, nextCursor: 'c1', unsettled: 4 }),
        'GET /api/v1/redemptions?view=unsettled&cursor=c1': () => {
          cursorCalls += 1
          if (cursorCalls === 1) return more.promise
          return json(200, { items: [row('d')], unsettled: 3 })
        },
      })
      await page().findAll('[data-test="redemptions-more"]')[0]?.trigger('click')
      await flushPromises()

      first = [row('a')] // b settled elsewhere while "Load more" is out
      emitRedemptions()
      await flushPromises()
      expect(unsettledRows()).toHaveLength(1)

      // The old page still has c (settled meanwhile too): it must not show up.
      more.resolve(json(200, { items: [row('c'), row('d')], unsettled: 4 }))
      await flushPromises()
      const ids = unsettledRows().map((r) => r.attributes('data-test') && r.text())
      expect(unsettledRows()).toHaveLength(2)
      expect(ids.join(' ')).not.toContain('viewer_c')
      // Both pages were fetched again with fresh data.
      expect(api.requests.filter((r) => r.url.endsWith('cursor=c1'))).toHaveLength(2)
    })

    it('leaving the page aborts list requests and stays quiet (M24)', async () => {
      const signals: AbortSignal[] = []
      const { wrapper } = await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items: [row('a')], nextCursor: 'c1', unsettled: 2 }),
      })
      vi.stubGlobal('fetch', (_input: RequestInfo, init: RequestInit = {}) => {
        const signal = init.signal!
        signals.push(signal)
        return new Promise<Response>((_resolve, reject) => {
          signal.addEventListener('abort', () =>
            reject(new DOMException('The operation was aborted.', 'AbortError')),
          )
        })
      })
      await page().findAll('[data-test="redemptions-more"]')[0]?.trigger('click')
      await flushPromises()
      expect(signals).toHaveLength(1)
      mountedPages.splice(0)
      wrapper.unmount()
      await flushPromises()
      expect(signals[0]?.aborted).toBe(true)
      expect(useToast().toasts).toHaveLength(0)
    })

    it('cancelling the confirm drops rows that vanished meanwhile from the selection (M26)', async () => {
      let items = [row('a'), row('b')]
      const { api } = await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items, unsettled: items.length }),
        'POST /api/v1/redemptions/actions': () =>
          json(200, { accepted: 1, refunded: 0, skipped: [] }),
      })
      await page().findAll('[data-test="redemptions-select-all"] input')[0]?.setValue(true)
      await page().findAll('[data-test="redemptions-accept"]')[0]?.trigger('click')
      await flushPromises()
      items = [row('a')]
      emitRedemptions()
      await flushPromises()
      await page()
        .findAll('[data-test="redemptions-confirm"] button')
        .find((b) => b.text() === 'Cancel')
        ?.trigger('click')
      await flushPromises()
      expect(page().text()).toContain('1 selected')
      await page().findAll('[data-test="redemptions-accept"]')[0]?.trigger('click')
      await flushPromises()
      await page().get('[data-test="redemptions-confirm-submit"]').trigger('click')
      await flushPromises()
      expect(api.requests.find((r) => r.method === 'POST')?.body).toEqual({
        action: 'accept',
        ids: ['a'],
      })
    })

    it('follows ?tab= while the page is open, and the address follows the tab (L26)', async () => {
      const { router } = await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () => json(200, { items: [], unsettled: 0 }),
      })
      const selectedTab = () => page().get('[role="tab"][aria-selected="true"]').text()
      expect(selectedTab()).toContain('Unsettled')
      await router.push('/redemptions?tab=recent')
      await flushPromises()
      expect(selectedTab()).toContain('Recent')
      await page().findAll('[role="tab"]')[0]?.trigger('click')
      await flushPromises()
      expect(router.currentRoute.value.query.tab).toBeUndefined()
      // So the toast's "See result" link navigates again.
      await router.push('/redemptions?tab=recent')
      await flushPromises()
      expect(selectedTab()).toContain('Recent')
      router.back()
      await flushPromises()
      expect(selectedTab()).toContain('Unsettled')
    })

    it('a hidden list is not fetched until shown, and refetches only when shown again (L34)', async () => {
      const { api } = await mountPage({
        'GET /api/v1/redemptions?view=unsettled': () =>
          json(200, { items: [row('a')], unsettled: 1 }),
      })
      const recentGets = () =>
        api.requests.filter((r) => r.url === '/api/v1/redemptions?view=recent').length
      const unsettledGets = () =>
        api.requests.filter((r) => r.url === '/api/v1/redemptions?view=unsettled').length
      expect(recentGets()).toBe(0)

      await showRecent()
      expect(recentGets()).toBe(1)
      // Recent is shown: Unsettled (hidden) waits; the badge still updates from Recent's answer.
      emitRedemptions()
      await flushPromises()
      expect(recentGets()).toBe(2)
      expect(unsettledGets()).toBe(1)

      await page().findAll('[role="tab"]')[0]?.trigger('click')
      await flushPromises()
      expect(unsettledGets()).toBe(2)
      expect(recentGets()).toBe(2)
    })
  })
})
