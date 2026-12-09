import { afterEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { json, mockApi } from '@/__tests__/fetchMock'
import PublicAuctionView from '../PublicAuctionView.vue'
import PublicLiveView from '../PublicLiveView.vue'
import { publicAuctionDetail, publicLive } from '../__fixtures__/public'
import { reportState } from '../report'
import { mountPublic } from './publicHarness'
import { fakeTurnstile, resetReportForTests } from '@/features/report/__tests__/turnstileFake'

const page = () => new DOMWrapper(document.body)

afterEach(() => {
  reportState.open = false
  reportState.target = undefined
  document.body.innerHTML = ''
  resetReportForTests()
  vi.unstubAllGlobals()
})

describe('Report and Privacy links on public pages (M5-07, m5-design §6.1)', () => {
  async function openAuction() {
    fakeTurnstile()
    const api = mockApi({
      'GET /api/public/s/carlic_live/auctions/a-1': () => json(200, publicAuctionDetail()),
      'GET /api/public/config': () => json(200, { turnstileSiteKey: 'site' }),
    })
    const mounted = await mountPublic(PublicAuctionView, '/@carlic_live/auctions/a-1', {
      handle: 'carlic_live',
      id: 'a-1',
    })
    await flushPromises()
    return { ...mounted, requests: api.requests }
  }

  it('the footer reports the auction and links to the privacy form; nothing loads before', async () => {
    const { wrapper, requests } = await openAuction()
    expect(requests.some((r) => r.url === '/api/public/config')).toBe(false)
    expect(wrapper.get('[data-test="footer-privacy"]').attributes('href')).toBe(
      '/privacy?handle=carlic_live',
    )
    await wrapper.get('[data-test="footer-report"]').trigger('click')
    await vi.waitFor(() => expect(page().find('[data-test="report-form"]').exists()).toBe(true))
    expect(page().text()).toContain('About the auction “Friday games night”')
    expect(reportState.target).toEqual({
      kind: 'auction',
      auctionId: 'a-1',
      text: 'Friday games night',
    })
    wrapper.unmount()
  })

  it('each lot has a Report item that can point at one of its nicknames', async () => {
    const { wrapper } = await openAuction()
    const lot = wrapper.findAll('[data-test="detail-lot"]')[0]!
    expect(lot.get('[data-test="lot-report"]').attributes('aria-label')).toBe(
      'Report Disco Elysium',
    )
    await lot.get('[data-test="lot-report"]').trigger('click')
    await vi.waitFor(() => expect(page().find('[data-test="report-about"]').exists()).toBe(true))
    const options = page()
      .findAll('[data-test="report-about"] option')
      .map((o) => o.text())
    expect(options).toContain('The lot name: Disco Elysium')
    expect(options).toContain('The nickname: harry_du_bois')
    wrapper.unmount()
  })

  it('the live board reports the live auction or a lot', async () => {
    fakeTurnstile()
    mockApi({
      'GET /api/public/s/carlic_live/live': () => json(200, publicLive()),
      'GET /api/public/config': () => json(200, { turnstileSiteKey: 'site' }),
    })
    const { wrapper } = await mountPublic(PublicLiveView, '/@carlic_live/live', {
      handle: 'carlic_live',
    })
    await flushPromises()
    await wrapper.get('[data-test="live-lot-report"]').trigger('click')
    expect(reportState.target).toMatchObject({ kind: 'lot', lotNumber: 3, auctionId: 'a-live' })
    reportState.open = false
    await wrapper.get('[data-test="footer-report"]').trigger('click')
    expect(reportState.target).toEqual({ kind: 'live' })
    wrapper.unmount()
  })
})
