import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi, noContent } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { disposeStores } from '@/__tests__/pinia'
import { setRealtimeClient } from '@/shared/api/ws'
import type { Me } from '@/shared/api/generated/dto'
import { useAuthStore } from '@/features/auth/store'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import { useSettleStore } from '@/features/redemptions/settle'
import { useIntegrationsStore } from '../store'
import { useIntegrationsApp } from '../useIntegrationsApp'
import { twitchItem } from '../__fixtures__/integrations'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

/** What App.vue does, without the rest of the app. */
const Host = defineComponent({
  setup() {
    useIntegrationsApp()
    return {}
  },
  template: '<div />',
})

beforeEach(() => {
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  disposeStores()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('Twitch connect result on any page (review M1)', () => {
  it('the board after a failed reconnect: toast, and the code leaves the address', async () => {
    mockApi({})
    const { router } = await mountView(Host, '/?twitch_error=wrong_account&focus=queue', { me })
    await flushPromises()
    expect(lastOf(useToast().toasts)).toMatchObject({
      message: 'That is a different Twitch account. Connect the channel you log in to auc with.',
      tone: 'danger',
    })
    expect(router.currentRoute.value.fullPath).toBe('/?focus=queue')
  })

  it('a successful reconnect is confirmed and the status reloaded', async () => {
    const { requests } = mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
    })
    const { router } = await mountView(Host, '/history/a1?twitch=connected', { me })
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe('Twitch channel points connected.')
    expect(requests.map((r) => r.url)).toEqual(['/api/v1/integrations'])
    expect(useIntegrationsStore().connected).toBe(true)
    expect(router.currentRoute.value.fullPath).toBe('/history/a1')
  })

  it('keeps the hash (Settings → #twitch)', async () => {
    mockApi({})
    const { router } = await mountView(Host, '/settings?twitch_error=rate_limited#twitch', { me })
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe(
      'Too many connection attempts. Wait a minute and try again.',
    )
    expect(router.currentRoute.value.fullPath).toBe('/settings#twitch')
  })

  it('logout clears the integration and the settle dialog (review N6)', async () => {
    mockApi({
      'GET /api/v1/integrations': () => json(200, { items: [twitchItem()] }),
      'POST /api/v1/auth/logout': () => noContent(),
    })
    await mountView(Host, '/', { me })
    const integrations = useIntegrationsStore()
    await integrations.load()
    const settle = useSettleStore()
    settle.$patch({ open: true, target: { auctionId: 'a1' } })
    await useAuthStore().logout()
    await flushPromises()
    expect(integrations.connected).toBe(false)
    expect(settle.open).toBe(false)
    expect(settle.target).toBeNull()
  })
})
