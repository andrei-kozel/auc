import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { initTheme } from '@/shared/ui/composables/useTheme'
import { routes } from '../routes'
import { followThemeDefault, themeDefaultFor } from '../themeDefault'

const page = { template: '<p />' }

/** The app's routes with empty views and no guards: only path, redirect and meta matter here. */
function makeRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: routes.map((route) =>
      route.redirect
        ? route
        : { path: route.path, name: route.name, meta: route.meta, component: page },
    ),
  })
}

const publicPaths = [
  '/@carlic_live',
  '/@Carlic_Live/',
  '/@carlic_live/live',
  '/@carlic_live/auctions/0193-abc',
  '/privacy',
  '/privacy/status',
]
const appPaths = [
  '/',
  '/login',
  '/invite',
  '/onboarding/handle',
  '/dashboard',
  '/dashboard/viewers/p-1',
  '/mod',
  '/mod/carlic_live',
  '/mod/carlic_live/dashboard',
  '/history/a-1',
  '/settings',
  // Not public addresses: the catch-all sends them to the app.
  '/@ab',
  '/@carlic_live/other',
  '/privacy/other',
  '/privacypolicy',
]

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})

function lightDevice() {
  vi.stubGlobal('matchMedia', () => ({
    matches: true,
    addEventListener() {},
    removeEventListener() {},
  }))
}

describe('theme default per route', () => {
  it.each(publicPaths)('%s follows the device', (path) => {
    expect(themeDefaultFor(makeRouter().resolve(path))).toBe('system')
  })

  it.each(appPaths)('%s is dark', (path) => {
    expect(themeDefaultFor(makeRouter().resolve(path))).toBe('dark')
  })

  it('changes with navigation in both directions and never stores anything', async () => {
    lightDevice()
    const root = document.documentElement
    const router = makeRouter()
    initTheme(themeDefaultFor(router.resolve('/@carlic_live')))
    followThemeDefault(router)
    await router.push('/@carlic_live')
    expect(root.dataset.theme).toBe('light')
    await router.push('/login')
    expect(root.dataset.theme).toBe('dark')
    await router.push('/@carlic_live/live')
    expect(root.dataset.theme).toBe('light')
    expect(localStorage.length).toBe(0)
  })

  it('a navigation that is refused leaves the theme alone', async () => {
    lightDevice()
    const router = makeRouter()
    initTheme('dark')
    followThemeDefault(router)
    await router.push('/login')
    router.beforeEach((to) => to.path !== '/privacy')
    await router.push('/privacy')
    expect(document.documentElement.dataset.theme).toBe('dark')
  })
})

describe('public/theme-init.js (first paint)', () => {
  const script = readFileSync(resolve(process.cwd(), 'public/theme-init.js'), 'utf8')

  /** Runs the script as the page would, on `path`, and returns what it put on <html>. */
  function run(path: string, light: boolean, stored: Record<string, string> = {}) {
    const attributes: Record<string, string> = {}
    const setAttribute = (name: string, value: string) => (attributes[name] = value)
    new Function('document', 'location', 'localStorage', 'matchMedia', script)(
      { documentElement: { setAttribute } },
      { pathname: path },
      { getItem: (key: string) => stored[key] ?? null },
      () => ({ matches: light }),
    )
    return attributes
  }

  it.each([...publicPaths, ...appPaths])('agrees with the router about %s', (path) => {
    const follows = themeDefaultFor(makeRouter().resolve(path)) === 'system'
    expect(run(path, true)['data-theme']).toBe(follows ? 'light' : 'dark')
    expect(run(path, false)['data-theme']).toBe('dark')
  })

  it('uses a stored theme and palette everywhere', () => {
    for (const path of ['/', '/@carlic_live']) {
      expect(run(path, false, { 'auc.theme': 'light' })['data-theme']).toBe('light')
      expect(run(path, true, { 'auc.theme': 'dark' })['data-theme']).toBe('dark')
      expect(run(path, true, { 'auc.theme': 'system' })['data-theme']).toBe('light')
      expect(run(path, true, { 'auc.palette': 'caesar' })['data-palette']).toBe('caesar')
    }
  })
})
