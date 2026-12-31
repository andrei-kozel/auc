import { computed, readonly, ref } from 'vue'
import type { Palette, Theme } from '../tokens'

export type ThemePreference = Theme | 'system'

const STORAGE_KEY = 'auc.theme'
const PALETTE_KEY = 'auc.palette'
const LIGHT_QUERY = '(prefers-color-scheme: light)'

/** What the user chose (stored in this browser); null until they choose. */
const chosen = ref<ThemePreference | null>(null)
/** What applies without a choice: dark in the app, the device's theme on public pages. */
const fallback = ref<ThemePreference>('dark')
const preference = computed<ThemePreference>(() => chosen.value ?? fallback.value)
const resolved = ref<Theme>('dark')
const palette = ref<Palette>('sage')

let mediaQuery: MediaQueryList | undefined

function readStorage(key: string): string | null {
  try {
    return window.localStorage.getItem(key)
  } catch {
    return null
  }
}

function writeStorage(key: string, value: string): void {
  try {
    window.localStorage.setItem(key, value)
  } catch {
    /* storage can be blocked; the choice then lasts for this page only */
  }
}

function systemTheme(): Theme {
  return mediaQuery?.matches ? 'light' : 'dark'
}

function apply(): void {
  resolved.value = preference.value === 'system' ? systemTheme() : preference.value
  const root = document.documentElement
  root.dataset.theme = resolved.value
  root.dataset.palette = palette.value
}

function onSystemChange(): void {
  if (preference.value === 'system') apply()
}

/**
 * Applies the stored theme to <html> (data-theme, data-palette) and keeps following
 * prefers-color-scheme while the preference is "system". Without a stored preference
 * `defaultPreference` applies (dark in the app; public pages pass "system"); it is never stored.
 * Call once before mounting the app. The first paint is public/theme-init.js's work: keep its
 * keys and rules the same.
 */
export function initTheme(defaultPreference: ThemePreference = 'dark'): void {
  if (typeof window === 'undefined') return
  mediaQuery?.removeEventListener?.('change', onSystemChange)
  mediaQuery = window.matchMedia?.(LIGHT_QUERY)
  mediaQuery?.addEventListener?.('change', onSystemChange)

  const stored = readStorage(STORAGE_KEY)
  chosen.value = stored === 'dark' || stored === 'light' || stored === 'system' ? stored : null
  fallback.value = defaultPreference
  const storedPalette = readStorage(PALETTE_KEY)
  if (storedPalette === 'sage' || storedPalette === 'caesar' || storedPalette === 'stratos') {
    palette.value = storedPalette
  }
  apply()
}

/** What applies while the user has not chosen a theme; the router sets it per page. */
export function setDefaultThemePreference(value: ThemePreference): void {
  if (fallback.value === value) return
  fallback.value = value
  apply()
}

export function useTheme() {
  function setPreference(value: ThemePreference): void {
    chosen.value = value
    writeStorage(STORAGE_KEY, value)
    apply()
  }

  function setPalette(value: Palette): void {
    palette.value = value
    writeStorage(PALETTE_KEY, value)
    apply()
  }

  return {
    preference,
    theme: readonly(resolved),
    palette: readonly(palette),
    setPreference,
    setPalette,
  }
}
