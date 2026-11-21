import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import SettingsView from '../SettingsView.vue'
import { defaultSettings, useSettingsStore } from '../store'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

afterEach(() => {
  vi.unstubAllGlobals()
  useToast().clearAll()
  document.body.innerHTML = ''
})

describe('SettingsView', () => {
  it('edits timer and display settings and saves them with the version', async () => {
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version: 3 }),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 4 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    expect(wrapper.find('[data-test="settings-save"]').exists()).toBe(false)

    await wrapper.get('input[data-test="settings-step"]').setValue('0:30')
    await wrapper.get('[data-test="settings-extendOnNewLot"] button').trigger('click')
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()

    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put.version).toBe(3)
    expect(put.timer.stepMs).toBe(30_000)
    expect(put.timer.extendOnNewLot).toEqual({ enabled: true, ms: 30_000 })
    expect(put.display.pinning).toBe(false)
    expect(lastOf(useToast().toasts)?.message).toBe('Settings saved.')
    expect(wrapper.find('[data-test="settings-save"]').exists()).toBe(false)
  })

  it('edits the wheel section in the draft and always sends it (M2-03)', async () => {
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version: 3 }),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 4 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    // The draft is deeply reactive: editing it must not try to clone a Proxy.
    await wrapper.get('[data-test="wheel-builtin-dice"]').trigger('change')
    const modes = wrapper.findAll('[data-test="wheel-duration-mode"] [role="radio"]')
    await modes[1]?.trigger('click')
    await wrapper
      .get('[data-test="wheel-dividing"] [role="spinbutton"]')
      .trigger('keydown', { key: 'ArrowUp' })
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put.wheel).toEqual({
      duration: { mode: 'random', fixedMs: 12_000, minMs: 8_000, maxMs: 16_000 },
      dividing: 2,
      centerImage: { kind: 'builtin', builtin: 'dice' },
    })
  })

  it('keeps a saved centre image URL and lets another setting be saved (QA BUG-01)', async () => {
    const url = 'https://cdn.example.com/hub.png'
    const stored = {
      ...defaultSettings(),
      version: 3,
      wheel: { ...defaultSettings().wheel, centerImage: { kind: 'url', url } },
    }
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, stored),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 4 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    const input = wrapper.get('[data-test="wheel-centre-url"]').element as HTMLInputElement
    expect(input.value).toBe(url)
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put.wheel.centerImage).toMatchObject({ kind: 'url', url })
    expect(lastOf(useToast().toasts)?.message).toBe('Settings saved.')
    // …and it survives the save round trip.
    expect(useSettingsStore().settings.wheel.centerImage.url).toBe(url)
  })

  it('blocks saving while a duration is invalid', async () => {
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, defaultSettings()),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    await wrapper.get('input[data-test="settings-initial"]').setValue('25:00:00')
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Between 0:01 and 24:00:00.')
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'PUT')).toBe(false)
  })

  it('reloads and explains a version conflict', async () => {
    let gets = 0
    mockApi({
      'GET /api/v1/settings': () => {
        gets += 1
        return json(200, { ...defaultSettings(), version: gets })
      },
      'PUT /api/v1/settings': () => json(409, { code: 'conflict', message: 'stale', seq: 2 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toContain('changed in another tab')
    expect(wrapper.find('[data-test="settings-save"]').exists()).toBe(false)
  })

  it('adds, renames and deletes custom auction types', async () => {
    const { requests } = mockApi({
      'GET /api/v1/settings': () =>
        json(200, { ...defaultSettings(), auctionTypes: [{ id: 'old', name: 'Old' }] }),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 1 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    const form = wrapper.get('[data-test="custom-type-add"]')
    await form.get('input').setValue('old')
    await form.trigger('submit')
    expect(wrapper.text()).toContain('You already have a type with this name.')
    await form.get('input').setValue('Board games')
    await form.trigger('submit')
    await wrapper.get('[data-test="custom-type-remove"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put.auctionTypes).toEqual([{ id: 'board-games', name: 'Board games' }])
  })

  it('keeps unsaved edits when settings change elsewhere and lets the user choose', async () => {
    let version = 1
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version }),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 3 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    version = 2
    await useSettingsStore().load()
    await flushPromises()
    expect(wrapper.get('[data-test="settings-remote"]').text()).toContain('changed in another tab')
    expect(wrapper.get('[data-test="settings-pinning"] button').attributes('aria-checked')).toBe(
      'false',
    )
    const keep = wrapper.get('[data-test="settings-remote"]').findAll('button')[1]!
    await keep.trigger('click')
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put.version).toBe(2)
    expect(put.display.pinning).toBe(false)
  })

  it('follows remote changes while the draft is untouched', async () => {
    let version = 1
    mockApi({
      'GET /api/v1/settings': () =>
        json(200, {
          ...defaultSettings(),
          version,
          display: { ...defaultSettings().display, pinning: version === 1 },
        }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    version = 2
    await useSettingsStore().load()
    await flushPromises()
    expect(wrapper.find('[data-test="settings-remote"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="settings-pinning"] button').attributes('aria-checked')).toBe(
      'false',
    )
  })
})
