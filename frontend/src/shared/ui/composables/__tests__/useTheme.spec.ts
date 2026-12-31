import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { initTheme, setDefaultThemePreference, useTheme } from '../useTheme'

describe('useTheme', () => {
  const root = document.documentElement
  let store: Map<string, string>
  let listeners: Set<() => void>
  let mql: { matches: boolean }

  /** The device switches between light (true) and dark. */
  function device(light: boolean) {
    mql.matches = light
    for (const listener of listeners) listener()
  }

  beforeEach(() => {
    store = new Map()
    listeners = new Set()
    mql = Object.assign(
      { matches: true },
      {
        addEventListener: (_: string, fn: () => void) => listeners.add(fn),
        removeEventListener: (_: string, fn: () => void) => listeners.delete(fn),
      },
    )
    vi.stubGlobal('matchMedia', () => mql)
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
    })
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('defaults to dark, follows the system when asked, and persists the choice', () => {
    initTheme()
    expect(root.dataset.theme).toBe('dark')
    expect(root.dataset.palette).toBe('sage')

    const { setPreference, setPalette } = useTheme()
    setPreference('system')
    expect(root.dataset.theme).toBe('light')
    device(false)
    expect(root.dataset.theme).toBe('dark')

    setPalette('stratos')
    expect(root.dataset.palette).toBe('stratos')
    expect(store.get('auc.theme')).toBe('system')
    setPalette('sage')
  })

  it('follows the device where the default says so, and stores nothing', () => {
    initTheme('system')
    const { preference, theme } = useTheme()
    expect(root.dataset.theme).toBe('light')
    expect(theme.value).toBe('light')
    expect(preference.value).toBe('system')
    device(false)
    expect(root.dataset.theme).toBe('dark')
    expect(store.size).toBe(0)
  })

  it('switches default between public pages and the app without storing or carrying over', () => {
    initTheme('system')
    const { preference } = useTheme()
    expect(root.dataset.theme).toBe('light')

    setDefaultThemePreference('dark')
    expect(root.dataset.theme).toBe('dark')
    expect(preference.value).toBe('dark')
    // The app does not follow the device on its own.
    device(false)
    device(true)
    expect(root.dataset.theme).toBe('dark')

    setDefaultThemePreference('system')
    expect(root.dataset.theme).toBe('light')
    expect(store.size).toBe(0)
  })

  it.each(['dark', 'light'] as const)('a stored %s wins over every default', (stored) => {
    store.set('auc.theme', stored)
    mql.matches = stored === 'dark'
    initTheme('system')
    expect(root.dataset.theme).toBe(stored)
    setDefaultThemePreference('dark')
    expect(root.dataset.theme).toBe(stored)
    setDefaultThemePreference('system')
    expect(root.dataset.theme).toBe(stored)
  })

  it('a choice made on one page holds on the others', () => {
    initTheme('dark')
    useTheme().setPreference('light')
    mql.matches = false
    setDefaultThemePreference('system')
    expect(root.dataset.theme).toBe('light')
    expect(store.get('auc.theme')).toBe('light')
  })

  it('ignores a stored value it does not know', () => {
    store.set('auc.theme', 'sepia')
    initTheme('system')
    expect(root.dataset.theme).toBe('light')
  })
})
