import { readonly, ref } from 'vue'
import type { Palette, Theme } from '../tokens'

export type ThemePreference = Theme | 'system'

const STORAGE_KEY = 'auc.theme'
const PALETTE_KEY = 'auc.palette'
const LIGHT_QUERY = '(prefers-color-scheme: light)'

const preference = ref<ThemePreference>('dark')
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
 * prefers-color-scheme while the preference is "system". Dark is the default.
 * Call once before mounting the app.
 */
export function initTheme(): void {
  if (typeof window === 'undefined') return
  mediaQuery = window.matchMedia?.(LIGHT_QUERY)
  mediaQuery?.addEventListener?.('change', onSystemChange)

  const stored = readStorage(STORAGE_KEY)
  if (stored === 'dark' || stored === 'light' || stored === 'system') preference.value = stored
  const storedPalette = readStorage(PALETTE_KEY)
  if (storedPalette === 'sage' || storedPalette === 'caesar' || storedPalette === 'stratos') {
    palette.value = storedPalette
  }
  apply()
}

export function useTheme() {
  function setPreference(value: ThemePreference): void {
    preference.value = value
    writeStorage(STORAGE_KEY, value)
    apply()
  }

  function setPalette(value: Palette): void {
    palette.value = value
    writeStorage(PALETTE_KEY, value)
    apply()
  }

  return {
    preference: readonly(preference),
    theme: readonly(resolved),
    palette: readonly(palette),
    setPreference,
    setPalette,
  }
}
