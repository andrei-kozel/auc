import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import { setRealtimeClient } from '@/shared/api/ws'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import SettingsView from '../SettingsView.vue'
import { phoneQuery } from '../usePhoneSections'
import { defaultSettings } from '../store'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

beforeEach(() => {
  setRealtimeClient(createFakeRealtime())
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query === phoneQuery,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
  vi.stubGlobal('scrollTo', () => {})
})

afterEach(() => {
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

async function mountAt(path: string) {
  mockApi({ 'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version: 3 }) })
  const mounted = await mountView(SettingsView, path, { me })
  await flushPromises()
  return mounted
}

/** `v-show` hides with an inline style; the wrapper is not in the document, so no `isVisible`. */
function shown(wrapper: VueWrapper, id: string): boolean {
  return wrapper.get<HTMLElement>(`#${id}`).element.style.display !== 'none'
}

describe('SettingsView on a phone (UX-29)', () => {
  it('lists the sections and shows none of them', async () => {
    const { wrapper } = await mountAt('/settings')
    expect(wrapper.findAll('[data-section]').length).toBeGreaterThan(9)
    expect(shown(wrapper, 'timer')).toBe(false)
    // A phone has no keyboard: its shortcuts are last (PG-17).
    const order = wrapper.findAll('[data-section]').map((link) => link.attributes('data-section'))
    expect(order.indexOf('hotkeys')).toBe(order.length - 1)
    expect(wrapper.find('[data-test="settings-back"]').exists()).toBe(false)
  })

  it('shows the section of the link alone; an unknown one leaves the list', async () => {
    const { wrapper, router } = await mountAt('/settings#wheel')
    expect(shown(wrapper, 'wheel')).toBe(true)
    expect(shown(wrapper, 'timer')).toBe(false)
    expect(wrapper.find('[data-test="settings-list"]').exists()).toBe(false)

    await router.replace({ hash: '#nothing' })
    await flushPromises()
    expect(wrapper.find('[data-test="settings-list"]').exists()).toBe(true)
  })

  it('names the sections with unsaved edits and keeps the edits', async () => {
    const { wrapper, router } = await mountAt('/settings#timer')
    await wrapper.get('input[data-test="settings-step"]').setValue('0:30')
    await router.replace({ hash: '' })
    await flushPromises()
    expect(wrapper.get('[data-section="timer"]').text()).toContain('Not saved')
    expect(wrapper.get('[data-section="wheel"]').text()).not.toContain('Not saved')
    expect(wrapper.find('[data-test="settings-save"]').exists()).toBe(true)

    await router.replace({ hash: '#timer' })
    await flushPromises()
    const step = wrapper.get<HTMLInputElement>('input[data-test="settings-step"]')
    expect(step.element.value).toBe('0:30')
  })
})
