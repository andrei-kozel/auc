import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json } from '@/__tests__/fetchMock'
import { disposeStores } from '@/__tests__/pinia'
import { cleanup, mountBoard } from '@/features/auction/__tests__/boardHarness'
import { twitchItem } from '../__fixtures__/integrations'

afterEach(() => {
  cleanup()
  disposeStores()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('Twitch status on every page (M3-01, M3-07)', () => {
  it('the board top bar shows the status and open redemptions, linking to /redemptions', async () => {
    const { wrapper } = await mountBoard({
      routes: {
        'GET /api/v1/integrations': () => json(200, { items: [twitchItem({ unsettled: 3 })] }),
      },
    })
    await flushPromises()
    const pill = wrapper.get('[data-test="twitch-pill"]')
    expect(pill.attributes('href')).toBe('/redemptions')
    expect(pill.text()).toBe('Tw · Listening · 3 open')
    expect(wrapper.find('[data-test="reauth-banner"]').exists()).toBe(false)
  })

  it('no pill without a connection', async () => {
    const { wrapper } = await mountBoard({
      routes: {
        'GET /api/v1/integrations': () =>
          json(200, { items: [{ ...twitchItem(), connected: false }] }),
      },
    })
    await flushPromises()
    expect(wrapper.find('[data-test="twitch-pill"]').exists()).toBe(false)
  })

  it('needs_reauth shows the app-wide banner with Reconnect back to this page', async () => {
    const { wrapper } = await mountBoard({
      routes: {
        'GET /api/v1/integrations': () =>
          json(200, {
            items: [twitchItem({ status: 'needs_reauth', errorCode: 'token_revoked' })],
          }),
      },
    })
    await flushPromises()
    const banner = wrapper.get('[data-test="reauth-banner"]')
    expect(banner.text()).toContain(
      'Twitch channel points stopped: auc lost access to your channel.',
    )
    expect(banner.get('[data-test="reauth-reconnect"]').attributes('href')).toBe(
      '/api/v1/integrations/twitch/connect?returnTo=%2F',
    )
    expect(wrapper.get('[data-test="twitch-pill"]').text()).toBe('Tw · Reconnect needed')
  })
})
