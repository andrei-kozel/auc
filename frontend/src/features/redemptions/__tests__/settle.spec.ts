import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { DOMWrapper, flushPromises, mount } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi, type Handler } from '@/__tests__/fetchMock'
import { disposeStores } from '@/__tests__/pinia'
import { emitRedemptions, setRealtimeClient } from '@/shared/api/ws'
import { createAppI18n } from '@/shared/i18n'
import type { SettlePreview } from '@/shared/api/contract'
import { defaultSettings, useSettingsStore } from '@/features/settings/store'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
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
    ...overrides,
  }
}

const page = () => new DOMWrapper(document.body)

beforeEach(() => {
  setActivePinia(createPinia())
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

describe('settle modes (m3-design §6.6)', () => {
  it('derives accept/refund totals from the groups', () => {
    const p = preview()
    expect(modeTotals(p, 'acceptAll')).toEqual({
      accepted: 6,
      acceptedAmount: 2700,
      refunded: 0,
      refundedAmount: 0,
      approx: false,
    })
    expect(modeTotals(p, 'refundAll')).toMatchObject({ accepted: 0, refunded: 6 })
    expect(modeTotals(p, 'refundAllExceptWinner')).toMatchObject({
      accepted: 2,
      acceptedAmount: 1500,
      refunded: 4,
      refundedAmount: 1200,
    })
  })

  it('"except first" counts the winner as first after a top-bid end, else marks it approximate', () => {
    expect(modeTotals(preview(), 'refundAllExceptFirst', 'topBid')).toMatchObject({
      accepted: 3,
      refunded: 3,
      approx: false,
    })
    expect(modeTotals(preview(), 'refundAllExceptFirst', 'wheel')).toMatchObject({
      accepted: 1,
      refunded: 5,
      approx: true,
    })
  })

  it('uses exact per-mode totals when the server sends them', () => {
    const p = preview({
      modes: [
        {
          mode: 'refundAllExceptFirst',
          accepted: 2,
          acceptedAmount: 900,
          refunded: 4,
          refundedAmount: 1800,
        },
      ],
    })
    expect(modeTotals(p, 'refundAllExceptFirst', 'wheel')).toEqual({
      accepted: 2,
      acceptedAmount: 900,
      refunded: 4,
      refundedAmount: 1800,
      approx: false,
    })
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
    await store.offer({ auctionId: 'auc-1', winnerMethod: 'topBid' })
    expect(store.open).toBe(false)
    count = 6
    await store.offer({ auctionId: 'auc-1', winnerMethod: 'topBid' })
    expect(store.open).toBe(true)
  })

  it('preselects "Accept all", shows the four modes, groups and top contributors', async () => {
    await mountDialog({
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview()),
    })
    await useSettleStore().offer({ auctionId: 'auc-1', winnerMethod: 'topBid' })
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
    await useSettleStore().offer({ auctionId: 'auc-1', winnerMethod: 'none' })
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
    await store.offer({ auctionId: 'auc-1', winnerMethod: 'topBid' })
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
})
