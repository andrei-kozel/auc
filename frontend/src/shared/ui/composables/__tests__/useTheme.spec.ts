import { describe, expect, it, vi } from 'vitest'
import { initTheme, useTheme } from '../useTheme'

describe('useTheme', () => {
  it('defaults to dark, follows the system when asked, and persists the choice', () => {
    let listener: (() => void) | undefined
    const mql = {
      matches: true,
      addEventListener: (_: string, fn: () => void) => (listener = fn),
    }
    const store = new Map<string, string>()
    vi.stubGlobal('matchMedia', () => mql)
    vi.stubGlobal('localStorage', {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => store.set(k, v),
    })

    initTheme()
    const root = document.documentElement
    expect(root.dataset.theme).toBe('dark')
    expect(root.dataset.palette).toBe('sage')

    const { setPreference, setPalette } = useTheme()
    setPreference('system')
    expect(root.dataset.theme).toBe('light')
    mql.matches = false
    listener?.()
    expect(root.dataset.theme).toBe('dark')

    setPalette('stratos')
    expect(root.dataset.palette).toBe('stratos')
    expect(window.localStorage.getItem('auc.theme')).toBe('system')
    vi.unstubAllGlobals()
  })
})
