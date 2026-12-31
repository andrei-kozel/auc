import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import SettingsView from '../SettingsView.vue'
import { emitSettingsChanged, setRealtimeClient } from '@/shared/api/ws'
import {
  createFakeRealtime,
  type FakeRealtimeClient,
} from '@/features/auction/__fixtures__/fakeRealtime'
import { defaultSettings, useSettingsStore } from '../store'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

let fake: FakeRealtimeClient

beforeEach(() => {
  fake = createFakeRealtime()
  setRealtimeClient(fake)
})

afterEach(() => {
  setRealtimeClient(undefined)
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
    await wrapper.findAll('[data-test="game-format"] [role="radio"]')[2]?.trigger('click')
    await wrapper.findAll('[data-test="game-group"] [role="radio"]')[1]?.trigger('click')
    await wrapper
      .get('[data-test="wheel-round"] [role="spinbutton"]')
      .trigger('keydown', { key: 'ArrowUp' })
    for (const name of ['auto-next', 'hide-out', 'verifiable'])
      await wrapper.get(`[data-test="wheel-${name}"] [role="switch"]`).trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put.wheel).toEqual({
      duration: { mode: 'random', fixedMs: 12_000, minMs: 8_000, maxMs: 16_000 },
      dividing: 2,
      centerImage: { kind: 'builtin', builtin: 'dice' },
      format: 'battle',
      group: 3,
      show: 10,
      roundMs: 6000,
      autoNext: false,
      hideOut: true,
      verifiable: true,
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
    // The edits are kept and the user chooses (QA BUG-C).
    expect(wrapper.find('[data-test="settings-remote"]').exists()).toBe(true)
    expect(wrapper.get('[data-test="settings-pinning"] button').attributes('aria-checked')).toBe(
      'false',
    )
    expect(wrapper.find('[data-test="settings-save"]').exists()).toBe(true)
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
    // Spaces are collapsed as the server does, so this is the same name as "Old" (L33).
    await form.get('input').setValue('  OLD ')
    await form.trigger('submit')
    expect(wrapper.text()).toContain('You already have a type with this name.')
    await form.get('input').setValue('Board   games')
    await form.trigger('submit')
    expect(wrapper.findAll('[data-test="custom-type"]')).toHaveLength(2)
    const rows = () => wrapper.findAll('[data-test="custom-type"]')
    expect((rows()[1]!.get('input').element as HTMLInputElement).value).toBe('Board games')
    // Rename the new one, then delete the old one.
    await rows()[1]!.get('input').setValue('Board games night')
    await rows()[0]!.get('[data-test="custom-type-remove"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put.auctionTypes).toEqual([{ id: 'board-games', name: 'Board games night' }])
  })

  it('saving without choosing after a change elsewhere is refused, not overwriting (H13)', async () => {
    let version = 1
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version }),
      'PUT /api/v1/settings': (r) =>
        (r.body as { version: number }).version === version
          ? json(200, { ...(r.body as object), version: version + 1 })
          : json(409, { code: 'conflict', message: 'stale' }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    version = 2
    await useSettingsStore().load()
    await flushPromises()
    expect(wrapper.find('[data-test="settings-remote"]').exists()).toBe(true)
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const puts = requests.filter((r) => r.method === 'PUT')
    expect(puts).toHaveLength(1)
    expect((puts[0]!.body as { version: number }).version).toBe(1)
    expect(lastOf(useToast().toasts)?.message).toContain('changed in another tab')
    expect(useSettingsStore().settings.version).toBe(2)
  })

  it('does not offer the server settings form when they failed to load (M19)', async () => {
    mockApi({
      'GET /api/v1/settings': () => json(503, { code: 'unavailable', message: 'down' }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    expect(wrapper.text()).toContain('Couldn’t load your settings.')
    expect(wrapper.find('input[data-test="settings-initial"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="settings-pinning"]').exists()).toBe(false)
    expect(wrapper.find('#appearance').exists()).toBe(true)
    expect(wrapper.find('#hotkeys').exists()).toBe(true)
  })

  it('Discard and "use the new settings" also reset text that did not parse (M20)', async () => {
    let version = 1
    mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    const step = () => wrapper.get('input[data-test="settings-step"]').element as HTMLInputElement
    await wrapper.get('input[data-test="settings-step"]').setValue('abc')
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Type a time like 1:30')
    await wrapper.get('.settings__savebar button').trigger('click') // Discard
    await flushPromises()
    expect(step().value).toBe('1:00')
    expect(wrapper.text()).not.toContain('Type a time like 1:30')

    await wrapper.get('input[data-test="settings-step"]').setValue('xyz')
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    version = 2
    await useSettingsStore().load()
    await flushPromises()
    await wrapper.get('[data-test="settings-remote"]').findAll('button')[0]!.trigger('click')
    await flushPromises()
    expect(step().value).toBe('1:00')
  })

  it('switching off an extend rule with an invalid time does not block Save (M20)', async () => {
    const { requests } = mockApi({
      'GET /api/v1/settings': () => json(200, { ...defaultSettings(), version: 3 }),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 4 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    const rule = wrapper.get('[data-test="settings-extendOnBid"] button')
    const field = wrapper
      .get('[data-test="settings-extendOnBid"]')
      .element.closest('.settings__extend')!
      .querySelector<HTMLElement>('.settings__extend-ms')!
    expect(field.style.display).toBe('none') // PG-17: no time for a rule that is off
    await rule.trigger('click') // on
    await flushPromises()
    expect(field.style.display).toBe('')
    const ms = wrapper
      .get('[data-test="settings-extendOnBid"]')
      .element.closest('.settings__extend')!
      .querySelector('input') as HTMLInputElement
    ms.value = '99:99'
    ms.dispatchEvent(new Event('input'))
    await flushPromises()
    await rule.trigger('click') // off again
    await flushPromises()
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    const put = requests.find((r) => r.method === 'PUT')?.body as ReturnType<typeof defaultSettings>
    expect(put?.timer.extendOnBid).toEqual({ enabled: false, ms: 30_000 })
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

  it('Discard also resets a centre image address being typed (review)', async () => {
    const url = 'https://cdn.example.com/hub.png'
    const { requests } = mockApi({
      'GET /api/v1/settings': () =>
        json(200, {
          ...defaultSettings(),
          version: 3,
          wheel: { ...defaultSettings().wheel, centerImage: { kind: 'url', url } },
        }),
      'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 4 }),
    })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    const input = () => wrapper.get('[data-test="wheel-centre-url"]').element as HTMLInputElement
    await wrapper.get('[data-test="wheel-centre-url"]').setValue('http://not-https')
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await flushPromises()
    await wrapper.get('.settings__savebar button').trigger('click') // Discard
    await flushPromises()
    expect(input().value).toBe(url)
    // Valid again: another change saves.
    await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="settings-save"]').trigger('click')
    await flushPromises()
    expect(requests.some((r) => r.method === 'PUT')).toBe(true)
  })

  describe('changes from another tab arrive here (QA BUG-C)', () => {
    it('holds the realtime connection while the page is open', async () => {
      mockApi({ 'GET /api/v1/settings': () => json(200, defaultSettings()) })
      const { wrapper } = await mountView(SettingsView, '/settings', { me })
      await flushPromises()
      expect(fake.holds).toBe(1)
      wrapper.unmount()
      expect(fake.holds).toBe(0)
    })

    it('an untouched form follows a settings message; an edited one shows the choice', async () => {
      let version = 1
      mockApi({
        'GET /api/v1/settings': () =>
          json(200, {
            ...defaultSettings(),
            version,
            timer: { ...defaultSettings().timer, stepMs: version * 30_000 },
          }),
      })
      const { wrapper } = await mountView(SettingsView, '/settings', { me })
      await flushPromises()
      const step = () =>
        (wrapper.get('input[data-test="settings-step"]').element as HTMLInputElement).value
      expect(step()).toBe('0:30')
      version = 2
      emitSettingsChanged(2)
      await flushPromises()
      expect(step()).toBe('1:00')
      expect(wrapper.find('[data-test="settings-remote"]').exists()).toBe(false)

      await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
      version = 3
      emitSettingsChanged(3)
      await flushPromises()
      expect(wrapper.find('[data-test="settings-remote"]').exists()).toBe(true)
      expect(wrapper.get('[data-test="settings-pinning"] button').attributes('aria-checked')).toBe(
        'false',
      )
    })
  })

  describe('"Keep my changes" merges instead of overwriting (QA re-check)', () => {
    function server() {
      let current = { ...defaultSettings(), version: 1 }
      const api = mockApi({
        'GET /api/v1/settings': () => json(200, current),
        'PUT /api/v1/settings': (r) => {
          const body = r.body as typeof current
          if (body.version !== current.version)
            return json(409, { code: 'conflict', message: 'stale' })
          current = { ...body, version: current.version + 1 }
          return json(200, current)
        },
      })
      /** Another tab saves: turns on "Show total running time". */
      const otherTab = () => {
        current = {
          ...current,
          version: current.version + 1,
          timer: { ...current.timer, showTotalTime: true },
        }
      }
      return { api, otherTab }
    }
    const lastPut = (requests: { method: string; body?: unknown }[]) =>
      lastOf(requests.filter((r) => r.method === 'PUT'))?.body as ReturnType<typeof defaultSettings>

    it('keeps the other tab’s change to a field this tab did not touch', async () => {
      const { api, otherTab } = server()
      const { wrapper } = await mountView(SettingsView, '/settings', { me })
      await flushPromises()
      await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
      otherTab()
      emitSettingsChanged(2)
      await flushPromises()
      await wrapper.get('[data-test="settings-remote"]').findAll('button')[1]!.trigger('click')
      await wrapper.get('[data-test="settings-save"]').trigger('click')
      await flushPromises()
      const put = lastPut(api.requests)
      expect(put.version).toBe(2)
      expect(put.display.pinning).toBe(false)
      expect(put.timer.showTotalTime).toBe(true)
      expect(lastOf(useToast().toasts)?.message).toBe('Settings saved.')
    })

    it('after a 409 on Save, keeping my changes merges the same way', async () => {
      const { api, otherTab } = server()
      const { wrapper } = await mountView(SettingsView, '/settings', { me })
      await flushPromises()
      await wrapper.get('[data-test="settings-pinning"] button').trigger('click')
      otherTab() // no message arrives: the save finds out
      await wrapper.get('[data-test="settings-save"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-test="settings-remote"]').exists()).toBe(true)
      await wrapper.get('[data-test="settings-remote"]').findAll('button')[1]!.trigger('click')
      await wrapper.get('[data-test="settings-save"]').trigger('click')
      await flushPromises()
      const put = lastPut(api.requests)
      expect(put.version).toBe(2)
      expect(put.display.pinning).toBe(false)
      expect(put.timer.showTotalTime).toBe(true)
    })
  })
})
