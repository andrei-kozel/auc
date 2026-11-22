import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi } from '@/__tests__/fetchMock'
import { reloadThrottle } from '@/shared/lib/reloader'
import { mountView } from '@/__tests__/mountView'
import { disposeStores } from '@/__tests__/pinia'
import { emitRedemptions, setRealtimeClient } from '@/shared/api/ws'
import type { SettlePreview } from '@/shared/api/contract'
import type { Me } from '@/shared/api/generated/dto'
import { defaultSettings } from '@/features/settings/store'
import { cleanup, mountBoard } from '@/features/auction/__tests__/boardHarness'
import { bid, lot, meta, state } from '@/features/auction/__fixtures__/builders'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import AuctionResultView from '@/features/history/AuctionResultView.vue'
import { useSettleStore } from '../settle'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

const preview = (count: number): SettlePreview => ({
  auctionId: 'auc-1',
  count,
  limit: 9999,
  hasWinner: true,
  groups: [{ group: 'winner', count, amount: 100 * count }],
  modes: [],
})

afterEach(() => {
  cleanup()
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('settle entry points (M3-05)', () => {
  it('ending the auction offers to settle its open redemptions', async () => {
    const mounted = await mountBoard({
      state: state({ seq: 9, lots: [lot('a', 1, 'A', [bid('b1', 100)])] }),
      routes: { 'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview(3)) },
    })
    await mounted.wrapper.get('[data-test="top-end-auction"]').trigger('click')
    await flushPromises()
    document
      .querySelector('[data-test="end-auction-form"]')
      ?.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    const settle = useSettleStore()
    expect(settle.open).toBe(true)
    expect(settle.target).toEqual({ auctionId: 'auc-1' })
    expect(settle.preview?.count).toBe(3)
  })

  it('an end without open redemptions shows nothing', async () => {
    const mounted = await mountBoard({
      state: state({ seq: 9, lots: [lot('a', 1, 'A', [bid('b1', 100)])] }),
      routes: { 'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview(0)) },
    })
    await mounted.wrapper.get('[data-test="top-end-auction"]').trigger('click')
    await flushPromises()
    document
      .querySelector('[data-test="end-auction-form"]')
      ?.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(useSettleStore().open).toBe(false)
  })

  it('the history page says "N unsettled" and opens the settle dialog', async () => {
    setRealtimeClient(createFakeRealtime())
    mockApi({
      'GET /api/v1/settings': () => json(200, defaultSettings()),
      'GET /api/v1/integrations': () => json(200, { items: [] }),
      'GET /api/v1/auctions/auc-1': () =>
        json(
          200,
          state({
            auction: meta({
              status: 'ended',
              endedAt: '2026-11-22T21:00:00Z',
              winner: { lotId: 'l1', lotName: 'A', total: 300, effective: 300, method: 'wheel' },
            }),
            lots: [lot('l1', 1, 'A', [bid('b1', 300)])],
          }),
        ),
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview(2)),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/auc-1', {
      me,
      props: { id: 'auc-1' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-unsettled"]').text()).toContain(
      '2 channel-point redemptions of this auction are still open.',
    )
    await wrapper.get('[data-test="result-settle"]').trigger('click')
    await flushPromises()
    const settle = useSettleStore()
    expect(settle.open).toBe(true)
    expect(settle.target).toEqual({ auctionId: 'auc-1' })
    wrapper.unmount()
  })

  it('the history banner follows `redemptions` messages and settling (review M4)', async () => {
    reloadThrottle.ms = 0
    const fake = createFakeRealtime()
    setRealtimeClient(fake)
    let open = 2
    mockApi({
      'GET /api/v1/settings': () => json(200, defaultSettings()),
      'GET /api/v1/integrations': () => json(200, { items: [] }),
      'GET /api/v1/auctions/auc-1': () =>
        json(200, state({ auction: meta({ status: 'ended', endedAt: '2026-11-22T21:00:00Z' }) })),
      'GET /api/v1/auctions/auc-1/redemptions': () => json(200, preview(open)),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/auc-1', {
      me,
      props: { id: 'auc-1' },
    })
    await flushPromises()
    expect(fake.holds).toBe(1) // the socket stays open for the messages
    expect(wrapper.get('[data-test="result-unsettled"]').text()).toContain('2 channel-point')

    open = 1
    emitRedemptions()
    await flushPromises()
    expect(wrapper.get('[data-test="result-unsettled"]').text()).toContain('1 channel-point')

    // Settled elsewhere: Settle finds nothing, says so, and never opens an empty dialog.
    open = 0
    await wrapper.get('[data-test="result-settle"]').trigger('click')
    await flushPromises()
    expect(useSettleStore().open).toBe(false)
    expect(lastOf(useToast().toasts)?.message).toBe('Nothing left to settle in this auction.')
    expect(wrapper.find('[data-test="result-unsettled"]').exists()).toBe(false)
    wrapper.unmount()
    expect(fake.holds).toBe(0)
    reloadThrottle.ms = 500
  })
})
