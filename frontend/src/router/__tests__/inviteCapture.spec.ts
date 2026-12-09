import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia } from 'pinia'
import { createApp } from 'vue'

const token = 'Tq3_-' + 'x'.repeat(38)

beforeEach(() => {
  sessionStorage.clear()
  vi.resetModules()
})
afterEach(() => {
  window.history.replaceState(null, '', '/')
})

describe('invite token and the real router', () => {
  it('never lets the fragment token reach a guard, the route, the URL or history.state', async () => {
    window.history.replaceState(null, '', `/invite#t=${token}`)

    // The real router module: its createWebHistory() records the starting URL when imported.
    const { default: router } = await import('../index')
    const seen: string[] = []
    router.beforeEach((to) => {
      seen.push(to.fullPath)
    })
    createApp({ template: '<div />' }).use(createPinia()).use(router)
    await router.isReady()

    expect(seen.length).toBeGreaterThan(0)
    expect(seen.filter((path) => path.includes(token))).toEqual([])
    expect(router.currentRoute.value.path).toBe('/invite')
    expect(router.currentRoute.value.hash).toBe('')
    expect(window.location.hash).toBe('')
    expect(window.location.href).not.toContain(token)
    expect(JSON.stringify(window.history.state)).not.toContain(token)
    expect(sessionStorage.getItem('auc.invite')).toBe(token)
  })
})
