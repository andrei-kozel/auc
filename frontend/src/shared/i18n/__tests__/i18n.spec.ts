import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createAppI18n, detectLocale, russianPlural, setLocale } from '..'
import LocaleSwitch from '../LocaleSwitch.vue'
import en from '../messages/en'
import ru from '../messages/ru'
import aiSettingsEn from '../messages/parts/aiSettings.en'
import aiSettingsRu from '../messages/parts/aiSettings.ru'
import dashboardEn from '../messages/parts/dashboard.en'
import dashboardRu from '../messages/parts/dashboard.ru'
import ticketEn from '../messages/parts/ticket.en'
import ticketRu from '../messages/parts/ticket.ru'
import wheelGameEn from '../messages/parts/wheelGame.en'
import wheelGameRu from '../messages/parts/wheelGame.ru'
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
    expect(keys(aiSettingsRu).sort()).toEqual(keys(aiSettingsEn).sort())
    expect(keys(dashboardRu).sort()).toEqual(keys(dashboardEn).sort())
    expect(keys(ticketRu).sort()).toEqual(keys(ticketEn).sort())
    expect(keys(wheelGameRu).sort()).toEqual(keys(wheelGameEn).sort())
  })

  it('has no unescaped vue-i18n special characters in messages', () => {
    const i18n = createAppI18n('en')
    for (const locale of ['en', 'ru'] as const) {
      i18n.global.locale.value = locale
      for (const key of keys({
        ...en,
        aiSettings: aiSettingsEn,
        dashboard: dashboardEn,
        ticket: ticketEn,
        wheelGame: wheelGameEn,
      })) {
        // Compiles every message; a stray @ or | would throw or render differently.
        expect(() => i18n.global.t(key, { app: 'auc', name: 'N', seconds: 3 })).not.toThrow()
      }
    }
  })

  it('reads naturally where texts are put together (QA)', () => {
    // "Split into: Points | %" is a label and its choices, not one sentence with a gap.
    expect([ru.split.splitInto, ru.split.modePoints, ru.split.modePercent]).toEqual([
      'Как разделить',
      'В баллах',
      'В %',
    ])
    // The permission shows the amount of a bid; it does not lift the streamer's Hide amounts.
    // The split dialog names it, so both must say the same.
    for (const texts of [en, ru]) {
      const name = texts.moderators.permissions.viewAmounts
      expect(name).not.toMatch(/hidden|скрыт/i)
      expect(texts.split.unavailable).toContain(name)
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

  it('uses one/other in English and one/few/many in Russian', () => {
    const i18n = createAppI18n('en')
    const lots = (n: number) => i18n.global.t('count.lots', { n }, n)
    expect([1, 2, 0].map(lots)).toEqual(['1 lot', '2 lots', '0 lots'])
    i18n.global.locale.value = 'ru'
    expect([1, 3, 5, 11, 14, 21, 22, 25, 101, 111].map(lots)).toEqual([
      '1 лот',
      '3 лота',
      '5 лотов',
      '11 лотов',
      '14 лотов',
      '21 лот',
      '22 лота',
      '25 лотов',
      '101 лот',
      '111 лотов',
    ])
    expect(
      i18n.global.t('split.ready', { total: 300, lots: i18n.global.t('count.lots', { n: 3 }, 3) }),
    ).toBe('Готово: 300 б. на 3 лота.')
    expect(russianPlural(1, 2)).toBe(0)
  })
})
