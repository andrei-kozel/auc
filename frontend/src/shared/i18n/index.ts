import { computed } from 'vue'
import { createI18n, useI18n } from 'vue-i18n'
import en, { type MessageSchema } from './messages/en'
import ru from './messages/ru'

export const locales = ['en', 'ru'] as const
export type Locale = (typeof locales)[number]

/** Language names in their own language: shown untranslated in the switcher. */
export const localeNames: Record<Locale, string> = { en: 'English', ru: 'Русский' }

const STORAGE_KEY = 'auc.locale'

export function isLocale(value: unknown): value is Locale {
  return typeof value === 'string' && (locales as readonly string[]).includes(value)
}

function readStoredLocale(): string | null {
  try {
    return window.localStorage.getItem(STORAGE_KEY)
  } catch {
    return null
  }
}

/** localStorage → the browser's preferred languages → English. */
export function detectLocale(): Locale {
  if (typeof window === 'undefined') return 'en'
  const stored = readStoredLocale()
  if (isLocale(stored)) return stored
  const preferred = navigator.languages?.length ? navigator.languages : [navigator.language]
  for (const tag of preferred) {
    const base = tag?.toLowerCase().split('-')[0]
    if (isLocale(base)) return base
  }
  return 'en'
}

/**
 * Russian plural forms for "one | few | many" messages: 1, 21 лот · 2–4, 22 лота · 0, 5–20 лотов.
 * English uses vue-i18n's default ("one | other").
 */
export function russianPlural(choice: number, choicesLength: number): number {
  const n = Math.abs(choice)
  if (choicesLength < 3) return n === 1 ? 0 : 1
  const n100 = n % 100
  const n10 = n % 10
  if (n100 > 10 && n100 < 20) return 2
  if (n10 === 1) return 0
  if (n10 >= 2 && n10 <= 4) return 1
  return 2
}

export function createAppI18n(locale: Locale = detectLocale()) {
  return createI18n<[MessageSchema], Locale, false>({
    legacy: false,
    locale,
    fallbackLocale: 'en',
    messages: { en, ru },
    missingWarn: import.meta.env.DEV,
    fallbackWarn: false,
    pluralRules: { ru: russianPlural },
  })
}

export type AppI18n = ReturnType<typeof createAppI18n>

/** The app's i18n instance (installed in main.ts). */
export const i18n = createAppI18n()

function applyDocumentLang(locale: Locale): void {
  if (typeof document !== 'undefined') document.documentElement.lang = locale
}

applyDocumentLang(i18n.global.locale.value)

function persistLocale(locale: Locale): void {
  applyDocumentLang(locale)
  try {
    window.localStorage.setItem(STORAGE_KEY, locale)
  } catch {
    /* storage blocked: the choice lasts for this page only */
  }
}

/** Switches the UI language and remembers the choice in this browser. */
export function setLocale(locale: Locale, instance: AppI18n = i18n): void {
  instance.global.locale.value = locale
  persistLocale(locale)
}

/** Current locale as a writable ref, for components (uses the installed i18n instance). */
export function useLocale() {
  const { locale } = useI18n({ useScope: 'global' })
  return {
    locale: computed<Locale>({
      get: () => (isLocale(locale.value) ? locale.value : 'en'),
      set: (value) => {
        locale.value = value
        persistLocale(value)
      },
    }),
    locales,
    localeNames,
  }
}

declare module 'vue-i18n' {
  // Types `t()` keys against the English messages.
  // eslint-disable-next-line @typescript-eslint/no-empty-object-type
  export interface DefineLocaleMessage extends MessageSchema {}
}
