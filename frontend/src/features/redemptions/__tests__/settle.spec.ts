import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { deferred, json, lastOf, mockApi, type Handler } from '@/__tests__/fetchMock'
import { disposeStores } from '@/__tests__/pinia'
import { reloadThrottle } from '@/shared/lib/reloader'
import { emitRedemptions, setRealtimeClient } from '@/shared/api/ws'
import { createAppI18n } from '@/shared/i18n'
import type { SettlePreview } from '@/shared/api/contract'
import { defaultSettings, useSettingsStore } from '@/features/settings/store'
import {
  createFakeRealtime,
  type FakeRealtimeClient,
} from '@/features/auction/__fixtures__/fakeRealtime'
import SettleRedemptionsDialog from '../components/SettleRedemptionsDialog.vue'
import { modeTotals, useSettleStore } from '../settle'

function preview(overrides: Partial<SettlePreview> = {}): SettlePreview {
  return {
    auctionId: 'auc-1',
    count: 6,
    limit: 9999,
    hasWinner: true,
    groups: [
      { group: 'winner', count: 2, amount: 1500, topNickname: 'kira_m', topAmount: 1000 },
      { group: 'first', count: 1, amount: 500, topNickname: 'viewer_one', topAmount: 500 },
      { group: 'other', count: 3, amount: 700, topNickname: 'pixel_pete', topAmount: 400 },
    ],
    // As the server computes them (exact, from the settle flags).
    modes: [
      { mode: 'acceptAll', accepted: 6, acceptedAmount: 2700, refunded: 0, refundedAmount: 0 },
      { mode: 'refundAll', accepted: 0, acceptedAmount: 0, refunded: 6, refundedAmount: 2700 },
      {
        mode: 'refundAllExceptWinner',
        accepted: 2,
        acceptedAmount: 1500,
        refunded: 4,
        refundedAmount: 1200,
      },
      {
        mode: 'refundAllExceptFirst',
        accepted: 3,
        acceptedAmount: 2000,
        refunded: 3,
        refundedAmount: 700,
      },
    ],
    ...overrides,
  }
}

const page = () => new DOMWrapper(document.body)
let fake: FakeRealtimeClient

beforeEach(() => {
  reloadThrottle.ms = 0
  setActivePinia(createPinia())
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

describe('settle modes (m3-design §6.6)', () => {
  it('takes each mode’s totals from the server’s preview', () => {
    expect(modeTotals(preview(), 'refundAllExceptFirst')).toEqual({
      mode: 'refundAllExceptFirst',
      accepted: 3,
      acceptedAmount: 2000,
      refunded: 3,
      refundedAmount: 700,
    })
    expect(modeTotals(preview({ modes: [] }), 'acceptAll')).toBeUndefined()
  })
})

async function mountDialog(routes: Record<string, Handler>, hideAmounts = false) {
  const api = mockApi({
    'GET /api/v1/settings': () =>
      json(200, {
        ...defaultSettings(),
        display: { ...defaultSettings().display, hideAmounts },
      }),
    ...routes,
  })
  await useSettingsStore().load()
  const wrapper = mount(SettleRedemptionsDialog, {
    attachTo: document.body.appendChild(document.createElement('div')),
    global: { plugins: [createAppI18n('en')] },
  })
  return { wrapper, api }
}

describe('SettleRedemptionsDialog (M3-05)', () => {
  it('opens after an end only when redemptions are open', async () => {
    let count = 0
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview({ count, groups: [] })),
    })
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    expect(store.open).toBe(false)
    count = 6
    await store.offer({ auctionId: 'auc-1' })
    expect(store.open).toBe(true)
  })

  it('preselects "Accept all", shows the four modes, groups and top contributors', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview()),
    })
    await useSettleStore().offer({ auctionId: 'auc-1' })
    await flushPromises()
    const checked = page().get<HTMLInputElement>('[data-test="settle-mode-acceptAll"] input')
    expect(checked.element.checked).toBe(true)
    expect(
      page()
        .findAll('[data-test="settle-counts"]')
        .map((c) => c.text()),
    ).toEqual([
      'Accept 6 (2,700 pts) · refund 0 (0 pts)',
      'Accept 0 (0 pts) · refund 6 (2,700 pts)',
      'Accept 2 (1,500 pts) · refund 4 (1,200 pts)',
      'Accept 3 (2,000 pts) · refund 3 (700 pts)',
    ])
    expect(page().get('[data-test="settle-group-winner"]').text()).toBe(
      'Winning lot2 redemptions · 1,500 ptsBiggest: kira_m (1,000 pts)',
    )
    expect(page().get('[data-test="settle-description"]').text()).toBe(
      '6 channel-point redemptions are still open. Choose what happens to them.',
    )
  })

  it('without a winner, "refund all except the winner" cannot be chosen', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        json(
          200,
          preview({ hasWinner: false, groups: [{ group: 'other', count: 2, amount: 300 }] }),
        ),
    })
    await useSettleStore().offer({ auctionId: 'auc-1' })
    await flushPromises()
    const input = page().get<HTMLInputElement>(
      '[data-test="settle-mode-refundAllExceptWinner"] input',
    )
    expect(input.element.disabled).toBe(true)
    expect(page().get('[data-test="settle-mode-refundAllExceptWinner"]').text()).toContain(
      'This auction ended without a winner.',
    )
  })

  it('settles with the chosen mode; with more remaining it stays open and refreshes', async () => {
    let remaining = 2
    const { api } = await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview({ count: remaining || 0 })),
      'POST /api/v1/auctions/auc-1/redemptions/settle': () => {
        const answer = { accepted: 1, refunded: 3, remaining }
        remaining = 0
        return json(200, answer)
      },
    })
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    await flushPromises()
    await page().get('[data-test="settle-mode-refundAllExceptFirst"] input').setValue(true)
    await page().get('[data-test="settle-submit"]').trigger('submit')
    await flushPromises()
    expect(api.requests.find((r) => r.method === 'POST')?.body).toEqual({
      mode: 'refundAllExceptFirst',
    })
    expect(lastOf(useToast().toasts)?.message).toBe(
      'Accepted 1, refunded 3. 2 still open: settle again.',
    )
    expect(store.open).toBe(true)

    await page().get('[data-test="settle-submit"]').trigger('submit')
    await flushPromises()
    expect(store.open).toBe(false)
  })

  it('Later dismisses; masks points with Hide amounts', async () => {
    await mountDialog(
      { 'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview()) },
      true,
    )
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    await flushPromises()
    const text = page().get('[data-test="settle-dialog"]').text()
    expect(text).toContain('Accept 6 · refund 0')
    expect(text).toContain('Biggest: kira_m')
    expect(text).not.toMatch(/1,500|2,700|1,000/)
    await page().get('[data-test="settle-later"]').trigger('click')
    expect(store.open).toBe(false)
  })

  it('an unknown group from a newer server reads as "Other lots" (review N4)', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        json(200, preview({ groups: [{ group: 'bonus', count: 1, amount: 50 }] })),
    })
    await useSettleStore().offer({ auctionId: 'auc-1' })
    await flushPromises()
    expect(page().get('[data-test="settle-group-bonus"]').text()).toContain('Other lots')
  })

  it('a refresh answering after the settle finished does not reopen or repaint it', async () => {
    let gets = 0
    const slow = deferred<Response>()
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        ++gets === 1 ? json(200, preview()) : slow.promise,
      'POST /api/v1/auctions/auc-1/redemptions/settle': () =>
        json(200, { accepted: 6, refunded: 0, remaining: 0 }),
    })
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    emitRedemptions() // a refresh goes out…
    await store.settle('acceptAll') // …and the settle finishes first
    slow.resolve(json(200, preview({ count: 6 })))
    await flushPromises()
    expect(store.open).toBe(false)
  })

  it('a failed refresh keeps the preview already shown', async () => {
    let gets = 0
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        ++gets === 1 ? json(200, preview()) : json(503, { code: 'unavailable', message: 'x' }),
    })
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    emitRedemptions()
    await flushPromises()
    expect(store.status).toBe('ready')
    expect(store.preview?.count).toBe(6)
  })

  it('waits for another open dialog (the wheel winner) and then takes focus (QA-7)', async () => {
    await mountDialog({ 'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview()) })
    const winner = document.createElement('div')
    winner.setAttribute('role', 'dialog')
    winner.setAttribute('aria-modal', 'true')
    document.body.appendChild(winner)

    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    await flushPromises()
    expect(store.open).toBe(true)
    expect(page().find('[data-test="settle-dialog"]').exists()).toBe(false)

    winner.remove() // the winner dialog closes
    await flushPromises()
    await flushPromises()
    const panel = page().get('[data-test="settle-dialog"]').element.closest('[role="dialog"]')
    expect(panel?.contains(document.activeElement)).toBe(true)
  })

  it('show() with nothing open does not open the dialog (review M4)', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview({ count: 0 })),
    })
    const store = useSettleStore()
    expect(await store.show({ auctionId: 'auc-1' })).toBe(false)
    expect(store.open).toBe(false)
  })

  it('refreshes on `redemptions` and closes when everything was settled elsewhere', async () => {
    let count = 6
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview({ count })),
    })
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    count = 0
    emitRedemptions()
    await flushPromises()
    expect(store.open).toBe(false)
  })

  it('holds the socket while open, on any page (review M27)', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview()),
    })
    const store = useSettleStore()
    expect(fake.holds).toBe(0)
    await store.offer({ auctionId: 'auc-1' })
    expect(fake.holds).toBe(1)
    await store.show({ auctionId: 'auc-1' }) // reopening does not hold twice
    expect(fake.holds).toBe(1)
    store.dismiss()
    expect(fake.holds).toBe(0)
    await store.offer({ auctionId: 'auc-1' })
    store.reset()
    expect(fake.holds).toBe(0)
  })

  it('Retry shows loading while it asks, then the preview (review L29)', async () => {
    const second = deferred<Response>()
    let gets = 0
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        ++gets === 1 ? json(503, { code: 'unavailable', message: 'x' }) : second.promise,
    })
    const store = useSettleStore()
    await store.show({ auctionId: 'auc-1' })
    await flushPromises()
    expect(store.status).toBe('error')
    await page().get('[data-test="settle-retry"]').trigger('click')
    await flushPromises()
    expect(store.status).toBe('loading')
    expect(page().find('[aria-busy="true"]').exists()).toBe(true)
    second.resolve(json(200, preview()))
    await flushPromises()
    expect(store.status).toBe('ready')
    expect(page().get('[data-test="settle-description"]').text()).toContain('6')
  })

  it('a failed Retry goes back to the error', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        json(503, { code: 'unavailable', message: 'x' }),
    })
    const store = useSettleStore()
    await store.show({ auctionId: 'auc-1' })
    await store.retry()
    expect(store.status).toBe('error')
  })

  it('over the limit, a failed refresh after settling shows the error, not old counts (L29)', async () => {
    let gets = 0
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        ++gets === 1
          ? json(200, preview({ count: 12000 }))
          : json(503, { code: 'unavailable', message: 'x' }),
      'POST /api/v1/auctions/auc-1/redemptions/settle': () =>
        json(200, { accepted: 9999, refunded: 0, remaining: 2001 }),
    })
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    await flushPromises()
    await page().get('[data-test="settle-submit"]').trigger('submit')
    await flushPromises()
    expect(store.open).toBe(true)
    expect(store.status).toBe('error')
    expect(page().find('[data-test="settle-description"]').exists()).toBe(false)
    expect(page().find('[data-test="settle-retry"]').exists()).toBe(true)
  })

  it('the mode goes back to "Accept all" when the open dialog switches auction (L29)', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview()),
      'GET /api/v1/auctions/auc-2/redemptions': () => json(200, preview({ auctionId: 'auc-2' })),
    })
    const store = useSettleStore()
    await store.offer({ auctionId: 'auc-1' })
    await flushPromises()
    await page().get('[data-test="settle-mode-refundAll"] input').setValue(true)
    await store.offer({ auctionId: 'auc-2' })
    await flushPromises()
    const checked = page().get<HTMLInputElement>('[data-test="settle-mode-acceptAll"] input')
    expect(checked.element.checked).toBe(true)
  })
})
