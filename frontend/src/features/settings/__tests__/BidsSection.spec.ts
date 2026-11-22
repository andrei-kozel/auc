import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { disposeStores } from '@/__tests__/pinia'
import { setRealtimeClient } from '@/shared/api/ws'
import type { Settings } from '@/shared/api/contract'
import type { Me } from '@/shared/api/generated/dto'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import SettingsView from '../SettingsView.vue'
import { defaultSettings, mergeSettings, withDefaults } from '../store'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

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

describe('Settings → Bids (M3-04)', () => {
  it('defaults to "When it matches" and the message (decided)', () => {
    expect(defaultSettings().bids).toEqual({ autoAdd: 'whenMatches', nameFrom: 'message' })
    // A server or cache without the section gets the defaults.
    const { bids: _bids, ...old } = defaultSettings()
    void _bids
    expect(withDefaults(old).bids).toEqual({ autoAdd: 'whenMatches', nameFrom: 'message' })
  })

  it('three-way merge keeps another tab’s bids change and my other edits', () => {
    const base = defaultSettings()
    const mine = structuredClone(base)
    mine.display.pinning = false
    const theirs = { ...structuredClone(base), version: 5 }
    theirs.bids.autoAdd = 'never'
    const merged = mergeSettings(base, mine, theirs)
    expect(merged.bids).toEqual({ autoAdd: 'never', nameFrom: 'message' })
    expect(merged.display.pinning).toBe(false)
    expect(merged.version).toBe(5)
  })

  it('edits auto-add and the name source in the draft and saves them', async () => {
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version: 3 }),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 4 }),
      'GET /api/v1/integrations': () => json(200, { items: [] }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()

    expect(wrapper.get('[data-test="bids-no-auction-note"]').text()).toBe(
      'Redemptions that arrive while no auction is live are refunded at once. Nothing is held for the next auction.',
    )
    const checked = wrapper.get<HTMLInputElement>('[data-test="bids-auto-add-whenMatches"] input')
      .element.checked
    expect(checked).toBe(true)

    await wrapper.get('[data-test="bids-auto-add-always"] input').setValue(true)
    const username = wrapper
      .findAll('[data-test="bids-name-from"] button')
      .find((b) => b.text() === 'Viewer’s name')
    await username?.trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()

    const put = requests.find((r) => r.method === 'PUT')?.body as Settings
    expect(put.bids).toEqual({ autoAdd: 'always', nameFrom: 'username' })
    expect(put.version).toBe(3)
  })
})
