import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi, noContent } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { disposeStores } from '@/__tests__/pinia'
import { setRealtimeClient } from '@/shared/api/ws'
import type { Me } from '@/shared/api/generated/dto'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import TwitchConnectCard from '../components/TwitchConnectCard.vue'
import { twitchItem } from '../__fixtures__/integrations'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

const page = () => new DOMWrapper(document.body)

beforeEach(() => {
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

describe('TwitchConnectCard (M3-01, M3-07)', () => {
  it('offers Connect as a top-level link back to /settings#twitch when not connected', async () => {
    mockApi({
      'GET /api/v1/integrations': () =>
        json(200, { items: [{ ...twitchItem(), connected: false, status: undefined }] }),
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me })
    await flushPromises()
    const connect = wrapper.get('a[data-test="twitch-connect"]')
    expect(connect.attributes('href')).toBe(
      '/api/v1/integrations/twitch/connect?returnTo=%2Fsettings%23twitch',
    )
    expect(wrapper.get('[data-test="twitch-status"]').text()).toBe('Not connected')
    expect(wrapper.get('[data-test="twitch-detail"]').text()).toContain('Affiliate or Partner')
  })

  it('shows the connected channel', async () => {
    mockApi({ 'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }) })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me })
    await flushPromises()
    expect(wrapper.get('[data-test="twitch-status"]').text()).toBe('Listening')
    expect(wrapper.get('[data-test="twitch-detail"]').text()).toBe('Connected as carlic_live.')
  })

  it.each([
    [
      'error',
      'callback_unreachable',
      'Twitch can’t reach auc to deliver redemptions.',
      'Not working',
    ],
    [
      'needs_reauth',
      'token_revoked',
      'Access to your channel was revoked on Twitch.',
      'Reconnect needed',
    ],
  ])('status %s explains %s in plain words', async (status, errorCode, text, pill) => {
    mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ status, errorCode })] }),
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me })
    await flushPromises()
    expect(wrapper.get('[data-test="twitch-detail"]').text()).toBe(text)
    expect(wrapper.get('[data-test="twitch-status"]').text()).toBe(pill)
    expect(wrapper.find('[data-test="twitch-reconnect"]').exists()).toBe(status === 'needs_reauth')
    expect(wrapper.find('[data-test="twitch-check"]').exists()).toBe(status !== 'needs_reauth')
  })

  it('Check again asks the server to set the connection up again', async () => {
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ status: 'error' })] }),
      'POST /api/v1/integrations/twitch/check': () => new Response(null, { status: 202 }),
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me })
    await flushPromises()
    await wrapper.get('[data-test="twitch-check"]').trigger('click')
    await flushPromises()
    expect(requests.map((r) => `${r.method} ${r.url}`)).toContain(
      'POST /api/v1/integrations/twitch/check',
    )
    expect(lastOf(useToast().toasts)?.message).toBe('Checking the connection with Twitch…')
  })

  it('disconnect with open redemptions shows the count and can go ahead anyway', async () => {
    let connected = true
    const { requests } = mockApi({
      'GET /api/v1/integrations': () =>
        json(200, { items: [connected ? twitchItem() : { ...twitchItem(), connected: false }] }),
      'DELETE /api/v1/integrations/twitch': () =>
        json(409, { code: 'unsettled_redemptions', message: 'x', count: 2 }),
      'DELETE /api/v1/integrations/twitch?force=true': () => {
        connected = false
        return noContent()
      },
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me, attach: true })
    await flushPromises()
    await wrapper.get('[data-test="twitch-disconnect"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="twitch-disconnect-confirm"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="twitch-disconnect-unsettled"]').text()).toBe(
      '2 redemptions are still open. After disconnecting, auc can no longer refund or accept them.',
    )
    expect(page().get('[data-test="twitch-disconnect-confirm"]').text()).toBe('Disconnect anyway')
    await page().get('[data-test="twitch-disconnect-confirm"]').trigger('click')
    await flushPromises()
    expect(requests.filter((r) => r.method === 'DELETE').map((r) => r.url)).toEqual([
      '/api/v1/integrations/twitch',
      '/api/v1/integrations/twitch?force=true',
    ])
    expect(lastOf(useToast().toasts)?.message).toBe('Twitch channel points disconnected.')
    expect(wrapper.find('[data-test="twitch-connect"]').exists()).toBe(true)
  })

  it('open bids in the live auction are explained and point to the board (review L4)', async () => {
    const { requests } = mockApi({
      // 1 open in an ended auction, 2 bids on the live board: the server's split.
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ unsettled: 1 })] }),
      'DELETE /api/v1/integrations/twitch': () =>
        json(409, {
          code: 'unsettled_redemptions',
          message: 'x',
          count: 3,
          ended: 1,
          live: 2,
          inProgress: 0,
        }),
    })
    const { wrapper, router } = await mountView(TwitchConnectCard, '/settings', {
      me,
      attach: true,
    })
    await flushPromises()
    await wrapper.get('[data-test="twitch-disconnect"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="twitch-disconnect-confirm"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="twitch-disconnect-live"]').text()).toBe(
      '2 of them are bids in the live auction: remove them on the board (refund or remove without refund), or end the auction and settle.',
    )
    expect(page().find('[data-test="twitch-settle-first"]').exists()).toBe(true)
    expect(requests.some((r) => r.url === '/api/v1/auctions/current')).toBe(false)
    await page().get('[data-test="twitch-open-board"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/')
  })

  it('only live-auction bids open: no "Settle them first" to an empty list', async () => {
    mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ unsettled: 0 })] }),
      'DELETE /api/v1/integrations/twitch': () =>
        json(409, {
          code: 'unsettled_redemptions',
          message: 'x',
          count: 1,
          ended: 0,
          live: 1,
          inProgress: 0,
        }),
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me, attach: true })
    await flushPromises()
    await wrapper.get('[data-test="twitch-disconnect"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="twitch-disconnect-confirm"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="twitch-settle-first"]').exists()).toBe(false)
    expect(page().find('[data-test="twitch-open-board"]').exists()).toBe(true)
  })

  it('redemptions in progress are not called live-auction bids (review M22)', async () => {
    let unsettled = 0
    const { requests } = mockApi({
      // The card loaded 0; meanwhile an auction ended with 1 open. 2 more are being refunded.
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ unsettled })] }),
      'DELETE /api/v1/integrations/twitch': () => {
        unsettled = 1
        return json(409, {
          code: 'unsettled_redemptions',
          message: 'x',
          count: 3,
          ended: 1,
          live: 0,
          inProgress: 2,
        })
      },
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me, attach: true })
    await flushPromises()
    await wrapper.get('[data-test="twitch-disconnect"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="twitch-disconnect-confirm"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="twitch-disconnect-unsettled"]').text()).toContain(
      '3 redemptions are still open.',
    )
    expect(page().find('[data-test="twitch-disconnect-live"]').exists()).toBe(false)
    expect(page().get('[data-test="twitch-disconnect-in-progress"]').text()).toBe(
      '2 of them are being refunded or accepted on Twitch right now.',
    )
    expect(page().find('[data-test="twitch-open-board"]').exists()).toBe(false)
    // The count was refreshed: the ended auction's one is offered on the redemptions page.
    expect(page().find('[data-test="twitch-settle-first"]').exists()).toBe(true)
    expect(requests.filter((r) => r.url === '/api/v1/integrations')).toHaveLength(2)
  })

  it('a 409 without the split offers only the ended auctions (no live line)', async () => {
    mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ unsettled: 1 })] }),
      'DELETE /api/v1/integrations/twitch': () =>
        json(409, { code: 'unsettled_redemptions', message: 'x', count: 3 }),
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me, attach: true })
    await flushPromises()
    await wrapper.get('[data-test="twitch-disconnect"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="twitch-disconnect-confirm"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="twitch-disconnect-unsettled"]').text()).toContain(
      '3 redemptions are still open.',
    )
    expect(page().find('[data-test="twitch-settle-first"]').exists()).toBe(true)
    expect(page().find('[data-test="twitch-disconnect-live"]').exists()).toBe(false)
  })

  it('the listening switch saves at once', async () => {
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
      'PUT /api/v1/integrations/twitch/listening': () =>
        json(200, twitchItem({ listening: false, status: 'paused', version: 2 })),
    })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings', { me })
    await flushPromises()
    await wrapper.get('[data-test="twitch-listening"] button').trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'PUT')?.body).toEqual({ listening: false })
    expect(wrapper.get('[data-test="twitch-status"]').text()).toBe('Paused')
  })
})
