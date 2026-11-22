import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, mockApi, type Handler } from '@/__tests__/fetchMock'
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

beforeEach(() => {
  reloadThrottle.ms = 0
  fake = createFakeRealtime()
  setRealtimeClient(fake)
})

afterEach(() => {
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
  await flushPromises()
  return { ...mounted, api }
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
    expect(rows[0]?.get('[data-test="redemption-state"]').text()).toBe('Went to the auction')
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
    const recent = page().findAll('[role="tabpanel"]')[1]
    const rows = recent?.findAll('[data-test="redemption-row"]') ?? []
    expect(rows[0]?.get('[data-test="redemption-state"]').text()).toBe(
      'Refunded at once — no live auction',
    )
    expect(rows[0]?.get('[data-test="redemption-twitch"]').text()).toBe('Refunded')
    expect(rows[1]?.get('[data-test="redemption-error"]').text()).toBe('Already accepted on Twitch')
    expect(rows[2]?.get('[data-test="redemption-error"]').text()).toBe('Twitch reported a problem')
    expect(page().get('[data-test="redemptions-empty"]').text()).toContain('Nothing to settle.')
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
    const recent = page().findAll('[role="tabpanel"]')[1]
    expect(recent?.get('[data-test="redemption-state"]').text()).toBe(
      'Refunded at once — the auction refused it',
    )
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
    await mountView(RedemptionsView, '/redemptions?tab=recent', { me, attach: true })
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
})
