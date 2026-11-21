import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import type { AuctionSummary } from '@/shared/api/contract'
import HistoryListView from '../HistoryListView.vue'
import AuctionResultView from '../AuctionResultView.vue'
import { bid, lot, meta, state } from '@/features/auction/__fixtures__/builders'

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

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('history', () => {
  it('lists ended auctions with winner and loads more pages', async () => {
    const { requests } = mockApi({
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
    expect(first.text()).toContain('Winner: Catan · 900 pts')
    expect(first.text()).toContain('3 lots · 12 bids · 1,500 pts')
    await wrapper.get('[data-test="history-more"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-test="history-item"]')[1]?.text()).toContain('No winner')
    expect(wrapper.find('[data-test="history-more"]').exists()).toBe(false)
    expect(requests).toHaveLength(2)
  })

  it('shows the wheel as the method, with the chance (M2-05)', async () => {
    mockApi({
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
    const methods = wrapper.findAll('[data-test="history-method"]').map((m) => m.text())
    expect(methods[0]).toContain('Picked by the wheel')
    expect(methods[0]).toContain('Chance 25.00%')
    // Ended before M2: no pool recorded, so no chance.
    expect(methods[1]).toBe('Top bid')
  })

  it('shows an empty state', async () => {
    mockApi({ 'GET /api/v1/auctions?status=ended&limit=20': () => json(200, { items: [] }) })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    expect(wrapper.find('[data-test="history-empty"]').exists()).toBe(true)
  })

  it('shows the final table of an auction, winner first', async () => {
    mockApi({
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
            lots: [lot('l1', 1, 'A', [bid('b1', 100)]), lot('l2', 2, 'B', [bid('b2', 300)])],
          }),
        ),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-name"]').text()).toBe('Friday')
    expect(wrapper.get('[data-test="result-winner"]').text()).toContain('Winner: B · 300 pts')
    const rows = wrapper.findAll('[data-test="result-lot"]').map((r) => r.text())
    expect(rows[0]).toContain('B')
    expect(rows[0]).toContain('75.00%')
  })

  it('shows both chances of a wheel winner on the result page', async () => {
    mockApi({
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
    mockApi({
      'GET /api/v1/auctions/zz': () => json(404, { code: 'auction_not_found', message: 'x' }),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/zz', {
      me,
      props: { id: 'zz' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-error"]').text()).toBe('This auction doesn’t exist.')
  })

  it('explains a forbidden auction', async () => {
    mockApi({ 'GET /api/v1/auctions/zz': () => json(403, { code: 'forbidden', message: 'x' }) })
    const { wrapper } = await mountView(AuctionResultView, '/history/zz', {
      me,
      props: { id: 'zz' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-error"]').text()).toBe(
      'You don’t have access to this auction.',
    )
  })
})
