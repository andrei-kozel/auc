import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { json } from '@/__tests__/fetchMock'
import { disposeStores } from '@/__tests__/pinia'
import { twitchItem } from '@/features/integrations/__fixtures__/integrations'
import { cleanup, menuItems, mountBoard } from './boardHarness'

/** What needs the owner is in words in the phone's header, and a tap opens it (PG-01). */

beforeEach(() =>
  vi.stubGlobal('matchMedia', (media: string) => ({
    matches: false,
    media,
    addEventListener: () => {},
    removeEventListener: () => {},
  })),
)
afterEach(() => {
  cleanup()
  disposeStores()
  vi.unstubAllGlobals()
})

const alert = (wrapper: VueWrapper) => wrapper.find('[data-test="phone-header-alert"]')
async function withTwitch(patch: Parameters<typeof twitchItem>[0]) {
  const board = await mountBoard({
    routes: { 'GET /api/v1/integrations': () => json(200, { items: [twitchItem(patch)] }) },
  })
  await flushPromises()
  return board
}

describe('the header of the board on a phone', () => {
  it('has the counts when all is well', async () => {
    const { wrapper } = await withTwitch({ unsettled: 0 })
    expect(alert(wrapper).exists()).toBe(false)
    expect(wrapper.get('[data-test="phone-header-state"]').text()).toBe('Live · 4 lots · 9 bids')
    expect(await menuItems(wrapper, 'top-more')).toContain('top-twitch')
  })

  it('names redemptions to settle and opens them', async () => {
    const { wrapper } = await withTwitch({ unsettled: 3 })
    expect(alert(wrapper).text()).toBe('3 redemptions to settle')
    expect(alert(wrapper).attributes('href')).toBe('/redemptions')
  })

  it('names Twitch trouble first and opens its settings', async () => {
    const { wrapper } = await withTwitch({ status: 'needs_reauth', unsettled: 2 })
    expect(alert(wrapper).text()).toBe('Reconnect Twitch · to settle: 2')
    expect(alert(wrapper).attributes('href')).toBe('/settings#twitch')
  })

  it('says when the board gets no updates, above all else', async () => {
    const { wrapper, fake } = await withTwitch({ unsettled: 2 })
    fake.setStatus('reconnecting')
    await flushPromises()
    expect(alert(wrapper).text()).toBe('Reconnecting…')
    expect(alert(wrapper).attributes('role')).toBe('status')
    fake.setStatus('open')
    await flushPromises()
    expect(alert(wrapper).text()).toBe('2 redemptions to settle')
  })
})
