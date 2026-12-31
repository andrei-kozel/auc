import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, mockApi } from '@/__tests__/fetchMock'
import PublicAuctionView from '../PublicAuctionView.vue'
import { historyLot, publicAuctionDetail } from '../__fixtures__/public'
import { mountPublic } from './publicHarness'

const url = '/api/public/s/carlic_live/auctions/a-1'

afterEach(() => {
  vi.unstubAllGlobals()
})

async function open(body: () => Response) {
  const api = mockApi({ [`GET ${url}`]: body })
  const mounted = await mountPublic(PublicAuctionView, '/@carlic_live/auctions/a-1', {
    handle: 'carlic_live',
    id: 'a-1',
  })
  await flushPromises()
  return { ...api, ...mounted }
}

describe('PublicAuctionView (/@handle/auctions/:id)', () => {
  it('shows the winner and every lot by place with links, bidders and nicknames', async () => {
    const { wrapper, requests } = await open(() => json(200, publicAuctionDetail()))
    expect(wrapper.get('[data-test="auction-name"]').text()).toBe('Friday games night')
    const winner = wrapper.get('[data-test="detail-winner"]')
    expect(winner.text()).toContain('Disco Elysium')
    expect(winner.text()).toContain('Picked by the wheel')
    expect(winner.text()).toContain('6 backers')

    const lots = wrapper.findAll('[data-test="detail-lot"]')
    expect(lots).toHaveLength(3)
    expect(lots[0]?.text()).toContain('#3')
    expect(lots[0]?.text()).toContain('Winner')
    expect(lots[0]?.text()).toContain('6 bidders')
    expect(lots[0]?.get('[data-test="lot-contributors"]').text()).toContain('harry_du_bois')
    // 6 bidders, 3 names: the rest are counted, not named.
    expect(lots[0]?.get('[data-test="lot-contributors"]').text()).toContain('+3 more')
    expect(lots[0]?.find('a[target="_blank"]').attributes('href')).toBe(
      'https://store.steampowered.com/app/632470/',
    )
    // An admin hid this lot's name (report).
    expect(lots[2]?.text()).toContain('Name hidden')
    // Totals hidden: no amounts, no chances.
    expect(wrapper.find('[data-test="lot-total"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="lot-chance"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('doesn’t show lot totals')
    expect(requests).toHaveLength(1)
    expect(requests[0]?.credentials).toBe('omit')
  })

  it('names a lot’s former custom type "Other", never its id', async () => {
    const { wrapper } = await open(() =>
      json(
        200,
        publicAuctionDetail({
          type: 'custom:c-2',
          typeLabel: 'Board games',
          lots: [historyLot({ type: 'custom:type-4' }), historyLot({ type: 'custom:c-2' })],
        }),
      ),
    )
    const types = wrapper.findAll('[data-test="lot-type"]').map((chip) => chip.text())
    expect(types).toEqual(['Other', 'Board games'])
  })

  it('marks a console exclusive with its logo', async () => {
    const { wrapper } = await open(() =>
      json(
        200,
        publicAuctionDetail({
          lots: [historyLot({ exclusive: 'playstation' }), historyLot({ number: 4, won: false })],
        }),
      ),
    )
    const logos = wrapper.findAll('[data-test="console-logo"] svg')
    expect(logos.map((l) => l.attributes('aria-label'))).toEqual(['PlayStation exclusive'])
  })

  it('shows totals and chances when the streamer shows them, and no names when hidden', async () => {
    const { wrapper } = await open(() =>
      json(
        200,
        publicAuctionDetail({
          totalsHidden: false,
          nicknamesHidden: true,
          winner: { lotNumber: 3, name: 'Disco Elysium', method: 'topBid', chanceBp: 5400 },
          lots: [historyLot({ total: 5400, chanceBp: 5400, contributors: undefined })],
        }),
      ),
    )
    expect(wrapper.get('[data-test="lot-total"]').text()).toBe('5,400 pts')
    expect(wrapper.get('[data-test="lot-chance"]').text()).toBe('Chance 54.00%')
    expect(wrapper.get('[data-test="detail-chance"]').text()).toBe('Chance 54.00%')
    expect(wrapper.find('[data-test="lot-contributors"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('doesn’t show nicknames')
  })

  it('never renders a lot link that is not http(s)', async () => {
    const { wrapper } = await open(() =>
      json(
        200,
        publicAuctionDetail({
          lots: [historyLot({ links: [{ kind: 'other', url: 'javascript:alert(1)' }] })],
        }),
      ),
    )
    expect(wrapper.find('[data-test="detail-lot"] a').exists()).toBe(false)
  })

  it('explains a hidden or unknown auction and links back to the list', async () => {
    const { wrapper, router } = await open(() =>
      json(404, { code: 'auction_not_found', message: 'x' }),
    )
    expect(wrapper.text()).toContain('Auction not found')
    await wrapper.get('[data-test="public-failure"] button').trigger('click')
    // The route's view is a lazy chunk: the navigation ends once it has loaded.
    await vi.waitFor(() => expect(router.currentRoute.value.fullPath).toBe('/@carlic_live'))
  })

  it('says the type once when every lot has the auction’s own (PG-20)', async () => {
    const detail = publicAuctionDetail()
    const lots = detail.lots.map((lot) => ({ ...lot, type: detail.type }))
    const { wrapper } = await open(() => json(200, { ...detail, lots }))
    expect(wrapper.findAll('[data-test="detail-lot"]')).toHaveLength(3)
    expect(wrapper.findAll('[data-test="lot-type"]')).toHaveLength(0)
  })
})
