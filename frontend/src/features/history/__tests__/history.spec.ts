import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { deferred, json, mockApi, type Handler } from '@/__tests__/fetchMock'
import { defaultSettings } from '@/features/settings/store'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import type { AuctionSummary } from '@/shared/api/contract'
import HistoryListView from '../HistoryListView.vue'
import AuctionResultView from '../AuctionResultView.vue'
import { bid, lot, meta, state } from '@/features/auction/__fixtures__/builders'
import { emitRealtimeOpen, setRealtimeClient } from '@/shared/api/ws'
import { reloadThrottle } from '@/shared/lib/reloader'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

const ended = (id: string, name: string): AuctionSummary => ({
  id,
  name,
  type: 'custom:board-games',
  typeLabel: 'Board games',
  status: 'ended',
  createdAt: '2026-11-20T19:00:00Z',
  endedAt: '2026-11-20T21:00:00Z',
  winner: { lotId: 'l1', lotName: 'Catan', total: 900, effective: 900, method: 'topBid' },
  lotCount: 3,
  bidCount: 12,
  total: 1500,
})

// Without it the views open the real client, whose reconnect timer can outlive the test.
beforeEach(() => {
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
})

/** The history routes plus the streamer's settings (Hide amounts off unless asked). */
function historyApi(routes: Record<string, Handler>, hideAmounts = false) {
  return mockApi({
    'GET /api/v1/settings': () =>
      json(200, { ...defaultSettings(), display: { ...defaultSettings().display, hideAmounts } }),
    ...routes,
  })
}

/** How the winner of a row was picked, as its menu says it. */
async function methodOf(wrapper: VueWrapper, row: number): Promise<string | undefined> {
  const more = wrapper.findAll('[data-test="history-more-actions"]')[row]
  await more?.trigger('click')
  const text = document.querySelector('[data-test="history-method"]')?.textContent?.trim()
  await more?.trigger('click')
  return text
}

describe('history', () => {
  it('lists ended auctions with winner and loads more pages', async () => {
    const { requests } = historyApi({
      'GET /api/v1/auctions?status=ended&limit=20': () =>
        json(200, { items: [ended('a1', 'Friday')], nextCursor: 'c2' }),
      'GET /api/v1/auctions?status=ended&limit=20&cursor=c2': () =>
        json(200, {
          items: [
            { ...ended('a2', 'Thursday'), winner: { total: 0, effective: 0, method: 'none' } },
          ],
        }),
    })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    const first = wrapper.get('[data-test="history-item"]')
    expect(first.text()).toContain('Friday')
    expect(first.text()).toContain('Board games')
    expect(first.text()).toContain('Winner: Catan · 900\u00a0pts')
    expect(first.text()).toContain('3 lots · 12 bids · 1,500 pts')
    await wrapper.get('[data-test="history-more"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-test="history-item"]')[1]?.text()).toContain('No winner')
    expect(wrapper.find('[data-test="history-more"]').exists()).toBe(false)
    expect(requests.filter((r) => r.url.startsWith('/api/v1/auctions'))).toHaveLength(2)
  })

  it('shows the wheel as the method, with the chance (M2-05)', async () => {
    historyApi({
      'GET /api/v1/auctions?status=ended&limit=20': () =>
        json(200, {
          items: [
            {
              ...ended('a1', 'Friday'),
              winner: {
                lotId: 'l1',
                lotName: 'Catan',
                total: 300,
                effective: 300,
                method: 'wheel',
                poolTotal: 1200,
                atOrBelow: 500,
                spinSeq: 33,
              },
            },
            ended('a0', 'Old'),
          ],
        }),
    })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    // Behind "⋯", with everything else the line has no room for (DT-05).
    expect(await methodOf(wrapper, 0)).toBe('Picked by the wheel · Chance 25.00%')
    // Ended before M2: no pool recorded, so no chance.
    expect(await methodOf(wrapper, 1)).toBe('Top bid')
  })

  it('shows console exclusives and names former custom types', async () => {
    mockApi({
      'GET /api/v1/settings': () =>
        json(200, { ...defaultSettings(), auctionTypes: [{ id: 'type-4', name: 'Puzzles' }] }),
      'GET /api/v1/auctions/a1': () =>
        json(
          200,
          state({
            auction: meta({ status: 'ended', type: 'custom:c-2', typeLabel: 'Board games' }),
            lots: [
              lot('l1', 1, 'Bloodborne', [bid('b1', 30)], {
                type: 'custom:c-2',
                exclusive: 'playstation',
              }),
              lot('l2', 2, 'Tetris', [bid('b2', 20)], { type: 'custom:type-4' }),
              lot('l3', 3, 'Catan', [bid('b3', 10)], { type: 'custom:gone' }),
            ],
          }),
        ),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await flushPromises()
    const rows = wrapper.findAll('[data-test="result-lot"]')
    expect(rows.map((row) => row.get('.a-chip').text())).toEqual([
      'Board games',
      'Puzzles',
      'Other',
    ])
    expect(rows.map((row) => row.find('[data-test="console-logo"]').exists())).toEqual([
      true,
      false,
      false,
    ])
  })

  it('shows an empty state', async () => {
    historyApi({ 'GET /api/v1/auctions?status=ended&limit=20': () => json(200, { items: [] }) })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    expect(wrapper.find('[data-test="history-empty"]').exists()).toBe(true)
  })

  it('shows the final table of an auction, winner first', async () => {
    historyApi({
      'GET /api/v1/auctions/a1': () =>
        json(
          200,
          state({
            seq: 40,
            auction: meta({
              id: 'a1',
              name: 'Friday',
              status: 'ended',
              endedAt: '2026-11-20T21:00:00Z',
              winner: { lotId: 'l2', lotName: 'B', total: 300, effective: 300, method: 'topBid' },
            }),
            lots: [
              lot('l1', 1, 'A', [{ ...bid('b1', 100), splitGroupId: 'q1' }]),
              lot('l2', 2, 'B', [{ ...bid('b2', 200), splitGroupId: 'q1' }, bid('b3', 100)]),
            ],
          }),
        ),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-name"]').text()).toBe('Friday')
    // A split bid counts once, as in the dashboard.
    expect(wrapper.text()).toContain('2 lots · 2 bids')
    expect(wrapper.get('[data-test="result-winner"]').text()).toContain('Winner: B · 300 pts')
    const rows = wrapper.findAll('[data-test="result-lot"]').map((r) => r.text())
    expect(rows[0]).toContain('B')
    expect(rows[0]).toContain('75.00%')
    expect(wrapper.findAll('[data-test="result-rank"]').map((n) => n.text())).toEqual(['1', '2'])
  })

  it('shows both chances of a wheel winner on the result page', async () => {
    historyApi({
      'GET /api/v1/auctions/a1': () =>
        json(
          200,
          state({
            seq: 40,
            auction: meta({
              id: 'a1',
              status: 'ended',
              winner: {
                lotId: 'l1',
                lotName: 'A',
                total: 100,
                effective: 100,
                method: 'wheel',
                poolTotal: 400,
                atOrBelow: 100,
                spinSeq: 39,
              },
            }),
            lots: [lot('l1', 1, 'A', [bid('b1', 100)]), lot('l2', 2, 'B', [bid('b2', 300)])],
          }),
        ),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-method"]').text()).toBe('Picked by the wheel')
    expect(wrapper.get('[data-test="result-chance"]').text()).toBe('Chance 25.00%')
    expect(wrapper.get('[data-test="result-at-or-below"]').text()).toBe(
      'Lots at or below it: 25.00%',
    )
  })

  it('explains a missing auction', async () => {
    historyApi({
      'GET /api/v1/auctions/zz': () => json(404, { code: 'auction_not_found', message: 'x' }),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/zz', {
      me,
      props: { id: 'zz' },
    })
    await flushPromises()
    // A page of its own with a heading, not an error strip (PG-15).
    expect(wrapper.find('[data-test="result-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="result-not-found"] h1').text()).toBe(
      'This auction doesn’t exist.',
    )
    expect(wrapper.get('[data-test="result-back"]').attributes('href')).toBe('/history')
  })

  it('explains a forbidden auction', async () => {
    historyApi({ 'GET /api/v1/auctions/zz': () => json(403, { code: 'forbidden', message: 'x' }) })
    const { wrapper } = await mountView(AuctionResultView, '/history/zz', {
      me,
      props: { id: 'zz' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-error"]').text()).toBe(
      'You don’t have access to this auction.',
    )
  })

  it('says when "Load more" fails and keeps the list and the button (H14)', async () => {
    let fail = true
    historyApi({
      'GET /api/v1/auctions?status=ended&limit=20': () =>
        json(200, { items: [ended('a1', 'Friday')], nextCursor: 'c2' }),
      'GET /api/v1/auctions?status=ended&limit=20&cursor=c2': () =>
        fail
          ? json(503, { code: 'unavailable', message: 'x' })
          : json(200, { items: [ended('a2', 'Thursday')] }),
    })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    await wrapper.get('[data-test="history-more"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="history-more-error"]').text()).toContain(
      'Couldn’t load more auctions.',
    )
    expect(wrapper.findAll('[data-test="history-item"]')).toHaveLength(1)
    fail = false
    await wrapper.get('[data-test="history-more"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="history-more-error"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-test="history-item"]')).toHaveLength(2)
  })

  it('links each item to its result by route name', async () => {
    historyApi({
      'GET /api/v1/auctions?status=ended&limit=20': () =>
        json(200, { items: [ended('a/1', 'Friday')] }),
    })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    expect(wrapper.get('[data-test="history-item"] a').attributes('href')).toBe('/history/a%2F1')
  })

  it('a late answer for the previous auction never replaces the current one (H15)', async () => {
    const first = deferred<Response>()
    const result = (id: string, name: string) =>
      json(200, state({ seq: 4, auction: meta({ id, name, status: 'ended' }) }))
    historyApi({
      'GET /api/v1/auctions/a1': () => first.promise,
      'GET /api/v1/auctions/a2': () => result('a2', 'Second'),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await wrapper.setProps({ id: 'a2' })
    await flushPromises()
    expect(wrapper.get('[data-test="result-name"]').text()).toBe('Second')
    first.resolve(await result('a1', 'First'))
    await flushPromises()
    expect(wrapper.get('[data-test="result-name"]').text()).toBe('Second')
  })

  it('offers Retry after a transient error, and no export of an empty table (L30)', async () => {
    let fail = true
    historyApi({
      'GET /api/v1/auctions/a1': () =>
        fail
          ? json(503, { code: 'unavailable', message: 'x' })
          : json(200, state({ seq: 2, auction: meta({ id: 'a1', status: 'ended' }), lots: [] })),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-error"]').text()).toContain(
      'Couldn’t load this auction.',
    )
    fail = false
    await wrapper.get('[data-test="result-retry"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="result-error"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="result-export"]').attributes('disabled')).toBeDefined()
  })

  it('offers no Retry for a missing auction', async () => {
    historyApi({
      'GET /api/v1/auctions/zz': () => json(404, { code: 'auction_not_found', message: 'x' }),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/zz', {
      me,
      props: { id: 'zz' },
    })
    await flushPromises()
    expect(wrapper.find('[data-test="result-retry"]').exists()).toBe(false)
  })

  describe('with Hide amounts on (product owner: one rule everywhere)', () => {
    it('the list masks winner amounts, totals and chances', async () => {
      historyApi(
        {
          'GET /api/v1/auctions?status=ended&limit=20': () =>
            json(200, {
              items: [
                {
                  ...ended('a1', 'Friday'),
                  winner: {
                    lotId: 'l1',
                    lotName: 'Catan',
                    total: 300,
                    effective: 300,
                    method: 'wheel',
                    poolTotal: 1200,
                    atOrBelow: 500,
                    spinSeq: 33,
                  },
                },
              ],
            }),
        },
        true,
      )
      const { wrapper } = await mountView(HistoryListView, '/history', { me })
      await flushPromises()
      const item = wrapper.get('[data-test="history-item"]').text()
      expect(item).toContain('Winner: Catan')
      expect(item).toContain('3 lots · 12 bids · ••••• pts')
      expect(item).not.toMatch(/300|1,500|25\.00/)
      expect(await methodOf(wrapper, 0)).toBe('Picked by the wheel')
    })

    it('the result page masks totals, chances and the winner’s amount', async () => {
      historyApi(
        {
          'GET /api/v1/auctions/a1': () =>
            json(
              200,
              state({
                seq: 40,
                auction: meta({
                  id: 'a1',
                  status: 'ended',
                  winner: {
                    lotId: 'l1',
                    lotName: 'A',
                    total: 100,
                    effective: 100,
                    method: 'wheel',
                    poolTotal: 400,
                    atOrBelow: 100,
                    spinSeq: 39,
                  },
                }),
                lots: [lot('l1', 1, 'A', [bid('b1', 100)]), lot('l2', 2, 'B', [bid('b2', 300)])],
              }),
            ),
        },
        true,
      )
      const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
        me,
        props: { id: 'a1' },
      })
      await flushPromises()
      expect(wrapper.get('[data-test="result-winner"]').text()).toContain('Winner: A')
      expect(wrapper.find('[data-test="result-chance"]').exists()).toBe(false)
      expect(wrapper.find('[data-test="result-at-or-below"]').exists()).toBe(false)
      expect(wrapper.findAll('[data-test="result-total"]').map((n) => n.text())).toEqual([
        '•••••',
        '•••••',
      ])
      expect(wrapper.findAll('[data-test="result-chance-cell"]').map((n) => n.text())).toEqual([
        '•••••',
        '•••••',
      ])
      // The same values under the name on a phone (UX-14).
      expect(wrapper.findAll('[data-test="result-under"]').map((n) => n.text())).toEqual([
        '••••• pts•••••',
        '••••• pts•••••',
      ])
      expect(wrapper.text()).not.toMatch(/100|300|400|25\.00|75\.00/)
      // Order and rank are standings too (M3 review H8): by number, unranked.
      expect(wrapper.findAll('[data-test="result-lot"]').map((r) => r.text())).toEqual([
        expect.stringContaining('A'),
        expect.stringContaining('B'),
      ])
      expect(wrapper.findAll('[data-test="result-lot"]')[0]?.text()).toContain('#1')
      expect(wrapper.find('[data-test="result-rank"]').exists()).toBe(false)
    })

    it('keeps amounts masked while the settings are unknown', async () => {
      const settings = deferred<Response>()
      mockApi({
        'GET /api/v1/settings': () => settings.promise,
        'GET /api/v1/auctions?status=ended&limit=20': () =>
          json(200, { items: [ended('a1', 'Friday')] }),
      })
      const { wrapper } = await mountView(HistoryListView, '/history', { me })
      await flushPromises()
      expect(wrapper.get('[data-test="history-item"]').text()).not.toContain('900')
      settings.resolve(json(200, defaultSettings()))
      await flushPromises()
      expect(wrapper.get('[data-test="history-item"]').text()).toContain(
        'Winner: Catan · 900\u00a0pts',
      )
    })
  })

  it('explains hidden amounts when the settings failed, and retries them (review)', async () => {
    let fail = true
    mockApi({
      'GET /api/v1/settings': () =>
        fail ? json(503, { code: 'unavailable', message: 'x' }) : json(200, defaultSettings()),
      'GET /api/v1/auctions?status=ended&limit=20': () =>
        json(200, { items: [ended('a1', 'Friday')] }),
    })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    expect(wrapper.get('[data-test="settings-failed"]').text()).toContain(
      'amounts and chances stay hidden',
    )
    expect(wrapper.get('[data-test="history-item"]').text()).not.toContain('900')
    fail = false
    await wrapper.get('[data-test="settings-failed"] button').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="settings-failed"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="history-item"]').text()).toContain(
      'Winner: Catan · 900\u00a0pts',
    )
  })

  it('shows the same notice on the result page', async () => {
    mockApi({
      'GET /api/v1/settings': () => json(503, { code: 'unavailable', message: 'x' }),
      'GET /api/v1/auctions/a1': () =>
        json(200, state({ seq: 2, auction: meta({ id: 'a1', status: 'ended' }) })),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await flushPromises()
    expect(wrapper.find('[data-test="settings-failed"]').exists()).toBe(true)
  })

  describe('unsettled redemptions banner (M3-05)', () => {
    const endedState = (id: string) =>
      json(200, state({ seq: 4, auction: meta({ id, name: id, status: 'ended' }) }))
    const preview = (auctionId: string, count: number) =>
      json(200, { auctionId, count, limit: 10_000, hasWinner: false, groups: [], modes: [] })

    afterEach(() => {
      setRealtimeClient(undefined)
      reloadThrottle.ms = 500
    })

    it("another auction never shows the previous one's count (M3 review M21)", async () => {
      setRealtimeClient(createFakeRealtime())
      const second = deferred<Response>()
      historyApi({
        'GET /api/v1/auctions/a1': () => endedState('a1'),
        'GET /api/v1/auctions/a2': () => endedState('a2'),
        'GET /api/v1/auctions/a1/redemptions': () => preview('a1', 3),
        'GET /api/v1/auctions/a2/redemptions': () => second.promise,
      })
      const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
        me,
        props: { id: 'a1' },
      })
      await flushPromises()
      expect(wrapper.get('[data-test="result-unsettled"]').text()).toContain('3')
      await wrapper.setProps({ id: 'a2' })
      await flushPromises()
      expect(wrapper.get('[data-test="result-name"]').text()).toBe('a2')
      expect(wrapper.find('[data-test="result-unsettled"]').exists()).toBe(false)
      second.resolve(await preview('a2', 2))
      await flushPromises()
      expect(wrapper.get('[data-test="result-unsettled"]').text()).toContain('2')
    })

    it('refetches the count when the socket comes back (M3 review L24)', async () => {
      setRealtimeClient(createFakeRealtime())
      reloadThrottle.ms = 0
      let count = 0
      historyApi({
        'GET /api/v1/auctions/a1': () => endedState('a1'),
        'GET /api/v1/auctions/a1/redemptions': () => preview('a1', count),
      })
      const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
        me,
        props: { id: 'a1' },
      })
      await flushPromises()
      expect(wrapper.find('[data-test="result-unsettled"]').exists()).toBe(false)
      count = 4 // the auction's redemptions changed while the socket was down
      emitRealtimeOpen()
      await flushPromises()
      expect(wrapper.get('[data-test="result-unsettled"]').text()).toContain('4')
    })
  })
})
