import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { useToast } from '@/shared/ui'
import type { Me } from '@/shared/api/generated/dto'
import type { AuctionSummary } from '@/shared/api/contract'
import AuctionBoardView from '../views/AuctionBoardView.vue'
import { createFakeRealtime, type FakeRealtimeClient } from '../__fixtures__/fakeRealtime'
import { defaultSettings } from '@/features/settings/store'
import { sampleState } from '../__fixtures__/builders'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

const summary: AuctionSummary = {
  id: 'auc-1',
  name: 'Friday games night',
  type: 'games',
  typeLabel: '',
  status: 'live',
  createdAt: '2026-11-21T19:00:00Z',
}

let fake: FakeRealtimeClient

beforeEach(() => {
  fake = createFakeRealtime()
  setRealtimeClient(fake)
})

afterEach(() => {
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

describe('AuctionBoardView', () => {
  it('shows the empty state and creates an auction from the dialog', async () => {
    const { requests } = mockApi({
      'GET /api/v1/auctions/current': () => json(200, { auction: null }),
      'GET /api/v1/settings': () => json(200, defaultSettings()),
      'POST /api/v1/auctions': () => json(201, summary),
    })
    const { wrapper } = await mountView(AuctionBoardView, '/', { me })
    await flushPromises()
    expect(wrapper.find('[data-test="board-none"]').exists()).toBe(true)

    await wrapper.get('[data-test="board-new-auction"]').trigger('click')
    await flushPromises()
    const name = document.querySelector<HTMLInputElement>('input[data-test="new-auction-name"]')
    expect(name?.value).toMatch(/^Auction /)
    name!.value = 'Friday games night'
    name!.dispatchEvent(new Event('input'))
    document
      .querySelector('[data-test="new-auction-form"]')
      ?.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()

    expect(requests.find((r) => r.method === 'POST')?.body).toEqual({
      name: 'Friday games night',
      type: 'games',
    })
    expect(fake.subscriptions.has('auc-1')).toBe(true)
    expect(wrapper.find('[data-test="board-loading"]').exists()).toBe(true)

    fake.snapshot('auc-1', sampleState())
    await flushPromises()
    expect(wrapper.get('[data-test="auction-name"]').text()).toBe('Friday games night')
  })

  it('tells the user when a live auction already exists', async () => {
    mockApi({
      'GET /api/v1/auctions/current': () => json(200, { auction: null }),
      'GET /api/v1/settings': () => json(200, defaultSettings()),
      'POST /api/v1/auctions': () =>
        json(409, { code: 'live_auction_exists', message: 'x', auctionId: 'auc-9' }),
    })
    const { wrapper } = await mountView(AuctionBoardView, '/', { me })
    await flushPromises()
    await wrapper.get('[data-test="board-new-auction"]').trigger('click')
    await flushPromises()
    document
      .querySelector('[data-test="new-auction-form"]')
      ?.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(document.querySelector('[data-test="new-auction-live-exists"]')?.textContent).toContain(
      'One live auction at a time',
    )
  })

  it('opens the live auction on load', async () => {
    mockApi({
      'GET /api/v1/auctions/current': () => json(200, { auction: summary }),
      'GET /api/v1/settings': () => json(200, defaultSettings()),
    })
    const { wrapper } = await mountView(AuctionBoardView, '/', { me })
    await flushPromises()
    fake.snapshot('auc-1', sampleState())
    await flushPromises()
    expect(wrapper.get('[data-test="auction-name"]').text()).toBe('Friday games night')
    // Said only when it is not (PG-18).
    expect(wrapper.find('[data-test="connection-pill"]').exists()).toBe(false)
  })
})
