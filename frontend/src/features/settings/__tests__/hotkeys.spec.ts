import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, mockApi, stubLocalStorage } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import { bindingOf, defaultHotkeys, resetLocalSettingsCache, useLocalSettings } from '../local'
import { defaultSettings } from '../store'
import SettingsView from '../SettingsView.vue'
import { cleanup, commands, mountBoard } from '@/features/auction/__tests__/boardHarness'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

beforeEach(() => {
  stubLocalStorage()
  resetLocalSettingsCache()
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

const key = (code: string, key: string, mods: Partial<KeyboardEventInit> = {}) =>
  new KeyboardEvent('keydown', { code, key, bubbles: true, cancelable: true, ...mods })

describe('bindingOf', () => {
  it('uses the physical key for letters and digits (any layout)', () => {
    expect(bindingOf(key('KeyS', 'ы', { altKey: true }))).toBe('Alt+S')
    expect(bindingOf(key('KeyS', 'ß', { altKey: true }))).toBe('Alt+S')
    expect(bindingOf(key('Equal', '=', { altKey: true }))).toBe('Alt+=')
    expect(bindingOf(key('Digit1', '!', { ctrlKey: true, shiftKey: true }))).toBe('Ctrl+Shift+1')
    expect(bindingOf(key('AltLeft', 'Alt', { altKey: true }))).toBeUndefined()
    expect(bindingOf(key('F2', 'F2'))).toBe('F2')
  })
})

describe('local hotkeys', () => {
  it('persists a rebinding and swaps a binding that was taken', () => {
    const { hotkeys, setHotkey } = useLocalSettings()
    expect(setHotkey('timerToggle', 'Alt+R')).toBe('timerReset')
    expect(hotkeys.value.timerToggle).toBe('Alt+R')
    expect(hotkeys.value.timerReset).toBe('Alt+S')
    resetLocalSettingsCache()
    expect(useLocalSettings().hotkeys.value.timerToggle).toBe('Alt+R')
    useLocalSettings().resetHotkeys()
    expect(useLocalSettings().hotkeys.value).toEqual(defaultHotkeys)
  })

  it('ignores stored garbage', () => {
    localStorage.setItem('auc.hotkeys', JSON.stringify({ timerToggle: 'S', timerReset: 5 }))
    expect(useLocalSettings().hotkeys.value).toEqual(defaultHotkeys)
    localStorage.setItem('auc.hotkeys', '{nope')
    resetLocalSettingsCache()
    expect(useLocalSettings().hotkeys.value).toEqual(defaultHotkeys)
  })

  it('records a new binding on the settings page', async () => {
    mockApi({ 'GET /api/v1/settings': () => json(200, defaultSettings()) })
    const { wrapper } = await mountView(SettingsView, '/settings', { me })
    await flushPromises()
    const change = wrapper.findAll('[data-test="hotkey-change"]')[0]!
    await change.trigger('click')
    await change.trigger('keydown', { code: 'KeyP', key: 'p' })
    expect(wrapper.get('[data-test="hotkey-message"]').text()).toBe(
      'Use Alt, Ctrl, Shift or Meta with a key.',
    )
    await change.trigger('keydown', { code: 'KeyP', key: 'p', altKey: true })
    expect(wrapper.findAll('[data-test="hotkey-binding"]')[0]?.text()).toBe('Alt+P')
    expect(JSON.parse(localStorage.getItem('auc.hotkeys') ?? '{}').timerToggle).toBe('Alt+P')
  })
})

describe('board hotkeys', () => {
  it('run timer commands, but not while typing', async () => {
    const { wrapper, api } = await mountBoard()
    window.dispatchEvent(key('KeyS', 's', { altKey: true }))
    await flushPromises()
    window.dispatchEvent(key('Equal', '=', { altKey: true }))
    await flushPromises()
    const input = wrapper.get('input[data-test="lot-search"]').element
    input.dispatchEvent(key('KeyR', 'r', { altKey: true }))
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'timer.pause', payload: {} },
      { type: 'timer.add', payload: { deltaMs: 60_000 } },
    ])
  })

  it('focus the search box', async () => {
    const { wrapper } = await mountBoard()
    document.body.append(wrapper.element)
    window.dispatchEvent(key('KeyF', 'f', { altKey: true }))
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('input[data-test="lot-search"]').element)
  })
})
