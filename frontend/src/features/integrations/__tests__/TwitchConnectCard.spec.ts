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

  it('shows the callback result once as a toast and drops it from the address', async () => {
    mockApi({
      'GET /api/v1/integrations': () =>
        json(200, { items: [{ ...twitchItem(), connected: false }] }),
    })
    const { router } = await mountView(TwitchConnectCard, '/settings?twitch_error=not_affiliate', {
      me,
    })
    await flushPromises()
    expect(lastOf(useToast().toasts)).toMatchObject({
      message:
        'Channel points need Twitch Affiliate or Partner. This channel doesn’t have them yet, so nothing was connected.',
      tone: 'danger',
    })
    expect(router.currentRoute.value.query).toEqual({})
  })

  it('confirms a successful connect', async () => {
    mockApi({ 'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }) })
    const { wrapper } = await mountView(TwitchConnectCard, '/settings?twitch=connected', { me })
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe('Twitch channel points connected.')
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
