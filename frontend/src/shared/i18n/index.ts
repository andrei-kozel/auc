import { computed } from 'vue'
import { createI18n, useI18n, type Composer } from 'vue-i18n'
import type { MessageSchema } from './messages/en'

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

/**
 * Messages are loaded per language (M5, m5-design §9.2 budget): only the active language ships
 * with a page, so the public pages stay within 150 KB. `main.ts` loads it before mounting; tests
 * register both up front (`src/__tests__/setupI18n.ts`).
 */
const loaded: Partial<Record<Locale, MessageSchema>> = {}
const loaders: Record<Locale, () => Promise<{ default: MessageSchema }>> = {
  en: () => import('./messages/en'),
  ru: () => import('./messages/ru'),
}

type MessageTarget = Pick<Composer, 'getLocaleMessage' | 'setLocaleMessage'>

function hasMessages(target: MessageTarget, locale: Locale): boolean {
  return Object.keys(target.getLocaleMessage(locale)).length > 0
}

/**
 * Makes `locale`'s messages available on `target`: null when they already are (switch at once),
 * else a promise that loads them (network) and resolves when they are set.
 */
function ensureMessages(target: MessageTarget, locale: Locale): Promise<void> | null {
  if (hasMessages(target, locale)) return null
  const known = loaded[locale]
  if (known) {
    target.setLocaleMessage(locale, known)
    return null
  }
  return loaders[locale]().then((module) => {
    loaded[locale] = module.default
    target.setLocaleMessage(locale, module.default)
  })
}

export function createAppI18n(locale: Locale = detectLocale()) {
  return createI18n<[MessageSchema], Locale, false>({
    legacy: false,
    locale,
    fallbackLocale: 'en',
    // Whatever is loaded so far; `loadLocaleMessages` adds the rest.
    messages: { ...loaded } as Record<Locale, MessageSchema>,
    missingWarn: import.meta.env.DEV,
    fallbackWarn: false,
    pluralRules: { ru: russianPlural },
  })
}

export type AppI18n = ReturnType<typeof createAppI18n>

/** The app's i18n instance (installed in main.ts). */
export const i18n = createAppI18n()

/** Messages known up front (tests); also given to the app's instance. */
export function registerMessages(locale: Locale, messages: MessageSchema): void {
  loaded[locale] = messages
  i18n.global.setLocaleMessage(locale, messages)
}

/** Loads `locale`'s messages into `instance` (main.ts awaits this before mounting). */
export async function loadLocaleMessages(locale: Locale, instance: AppI18n = i18n): Promise<void> {
  await ensureMessages(instance.global, locale)
}

export function applyDocumentLang(locale: Locale): void {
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

let localeGen = 0

/**
 * Switches the UI language and remembers the choice in this browser. At once when its messages
 * are loaded, else once they are (the returned promise). A newer selection invalidates any
 * earlier in-flight switch so a late chunk cannot overwrite the user's latest choice.
 */
export function setLocale(locale: Locale, instance: AppI18n = i18n): Promise<void> {
  const mine = ++localeGen
  const apply = () => {
    if (mine !== localeGen) return
    instance.global.locale.value = locale
    persistLocale(locale)
  }
  const loading = ensureMessages(instance.global, locale)
  if (!loading) {
    apply()
    return Promise.resolve()
  }
  return loading.then(apply)
}

/** Current locale as a writable ref, for components (uses the installed i18n instance). */
export function useLocale() {
  const composer = useI18n({ useScope: 'global' })
  const { locale } = composer
  return {
    locale: computed<Locale>({
      get: () => (isLocale(locale.value) ? locale.value : 'en'),
      set: (value) => {
        const mine = ++localeGen
        const apply = () => {
          if (mine !== localeGen) return
          locale.value = value
          persistLocale(value)
        }
        const loading = ensureMessages(composer, value)
        // A failed load (offline) keeps the current language.
        if (loading) loading.then(apply, () => {})
        else apply()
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
