import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json } from '@/__tests__/fetchMock'
import ViewerProfileView from '../ViewerProfileView.vue'
import { viewerBid, viewerProfile } from '../__fixtures__/dashboard'
import { mockByPath, mountDashboard, split } from './dashboardHarness'

const path = '/api/v1/dashboard/viewers/p-kira_m'

afterEach(() => {
  vi.unstubAllGlobals()
})

async function open(handler: (url: string) => Response) {
  const api = mockByPath({ [`GET ${path}`]: (r) => handler(r.url) })
  const mounted = await mountDashboard(ViewerProfileView, '/dashboard/viewers/p-kira_m', {
    participantId: 'p-kira_m',
  })
  await flushPromises()
  return { ...mounted, requests: api.requests }
}

describe('ViewerProfileView (/dashboard/viewers/:id, M5-06)', () => {
  it('shows the viewer, totals and bids with messages, expired ones explained', async () => {
    const { wrapper } = await open(() => json(200, viewerProfile()))
    expect(wrapper.get('[data-test="viewer-nickname"]').text()).toBe('kira_m')
    expect(wrapper.text()).toContain('Viewer since')
    expect(wrapper.get('[data-test="viewer-amount"]').text()).toBe('41,300')
    expect(wrapper.get('[data-test="viewer-ended-only"]').text()).toContain('Ended auctions only')
    const bids = wrapper.findAll('[data-test="viewer-bid"]')
    expect(bids).toHaveLength(2)
    expect(bids[0]?.get('[data-test="bid-message"]').text()).toBe('Disco please!')
    expect(bids[0]?.get('a').attributes('href')).toBe('/history/a-1')
    expect(bids[1]?.get('[data-test="bid-expired"]').text()).toBe('Message deleted after 12 months')
    expect(bids[1]?.text()).toContain('Hidden from public page')
    expect(wrapper.find('[data-test="viewer-erased"]').exists()).toBe(false)
  })

  it('says on a bid only what is not said already (DT-16)', async () => {
    const items = [
      viewerBid({ message: ' disco elysium', source: 'twitch' }),
      viewerBid({ message: 'Disco please!', source: 'manual' }),
    ]
    const { wrapper } = await open(() => json(200, viewerProfile({ items })))
    const bids = wrapper.findAll('[data-test="viewer-bid"]')
    expect(bids[0]?.find('[data-test="bid-message"]').exists()).toBe(false)
    expect(bids[0]?.text()).not.toContain('Twitch')
    expect(bids[1]?.get('[data-test="bid-message"]').text()).toBe('Disco please!')
    expect(bids[1]?.text()).toContain('Manual')
  })

  it('says all of it on a phone', async () => {
    vi.stubGlobal('matchMedia', () => ({ matches: false }))
    const items = [viewerBid({ message: 'Disco Elysium' })]
    const { wrapper } = await open(() => json(200, viewerProfile({ items })))
    const bid = wrapper.get('[data-test="viewer-bid"]')
    expect(bid.get('[data-test="bid-message"]').text()).toBe('Disco Elysium')
    expect(bid.text()).toContain('Twitch')
  })

  it('loads older bids with the cursor', async () => {
    const { wrapper, requests } = await open((url) =>
      split(url).query.cursor === 'c2'
        ? json(200, viewerProfile({ items: [viewerBid({ auctionId: 'a-9' })] }))
        : json(200, viewerProfile({ nextCursor: 'c2' })),
    )
    await wrapper.get('[data-test="viewer-more"]').trigger('click')
    await flushPromises()
    expect(split(requests[requests.length - 1]!.url).query.cursor).toBe('c2')
    expect(wrapper.findAll('[data-test="viewer-bid"]')).toHaveLength(3)
    expect(wrapper.find('[data-test="viewer-more"]').exists()).toBe(false)
  })

  it('says when the data was erased', async () => {
    const { wrapper } = await open(() =>
      json(200, viewerProfile({ erased: true, nickname: 'Deleted viewer', items: [] })),
    )
    expect(wrapper.get('[data-test="viewer-erased"]').text()).toContain('erased on request')
    expect(wrapper.text()).toContain('No bids in ended auctions.')
  })

  it('a viewer of another streamer is not found', async () => {
    const { wrapper } = await open(() => json(404, { code: 'not_found', message: 'x' }))
    expect(wrapper.get('[data-test="viewer-not-found"]').text()).toContain('Viewer not found')
  })
})
