import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createAppI18n, detectLocale, setLocale } from '..'
import LocaleSwitch from '../LocaleSwitch.vue'
import en from '../messages/en'
import ru from '../messages/ru'
import { stubLocalStorage } from '@/__tests__/fetchMock'

function keys(value: unknown, prefix = ''): string[] {
  if (typeof value !== 'object' || value === null) return [prefix]
  return Object.entries(value).flatMap(([k, v]) => keys(v, prefix ? `${prefix}.${k}` : k))
}

function setLanguages(languages: string[]) {
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(languages)
  vi.spyOn(navigator, 'language', 'get').mockReturnValue(languages[0] ?? '')
}

beforeEach(() => {
  stubLocalStorage()
})

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('i18n', () => {
  it('has the same keys in English and Russian', () => {
    expect(keys(ru).sort()).toEqual(keys(en).sort())
  })

  it('has no unescaped vue-i18n special characters in messages', () => {
    const i18n = createAppI18n('en')
    for (const locale of ['en', 'ru'] as const) {
      i18n.global.locale.value = locale
      for (const key of keys(en)) {
        // Compiles every message; a stray @ or | would throw or render differently.
        expect(() => i18n.global.t(key, { app: 'auc', name: 'N', seconds: 3 })).not.toThrow()
      }
    }
  })

  it('detects the locale: localStorage, then the browser, then English', () => {
    setLanguages(['ru-RU', 'en-US'])
    expect(detectLocale()).toBe('ru')
    setLanguages(['sv-SE', 'en-GB'])
    expect(detectLocale()).toBe('en')
    setLanguages(['de-DE'])
    expect(detectLocale()).toBe('en')
    localStorage.setItem('auc.locale', 'ru')
    expect(detectLocale()).toBe('ru')
    localStorage.setItem('auc.locale', 'xx')
    expect(detectLocale()).toBe('en')
  })

  it('switches locale, remembers it and sets <html lang>', () => {
    const i18n = createAppI18n('en')
    setLocale('ru', i18n)
    expect(i18n.global.locale.value).toBe('ru')
    expect(localStorage.getItem('auc.locale')).toBe('ru')
    expect(document.documentElement.lang).toBe('ru')
    expect(i18n.global.t('login.button')).toBe('Войти через Twitch')
  })

  it('LocaleSwitch changes the language of the app', async () => {
    const i18n = createAppI18n('en')
    const wrapper = mount(LocaleSwitch, { global: { plugins: [i18n] } })
    expect(wrapper.get('label').text()).toBe('Language')
    await wrapper.get('select').setValue('ru')
    expect(i18n.global.locale.value).toBe('ru')
    expect(localStorage.getItem('auc.locale')).toBe('ru')
    expect(wrapper.get('label').text()).toBe('Язык')
  })
})
