import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Component } from 'vue'
import { createAppI18n, type Locale } from '@/shared/i18n'
import { routes } from '@/router/routes'
import { useAuthStore } from '@/features/auth/store'
import { json, mockFetch, type RecordedRequest } from '@/__tests__/fetchMock'
import type { Me } from '@/shared/api/generated/dto'

export const streamerMe: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

/** Path without the query, and the query as an object. */
export function split(url: string): { path: string; query: Record<string, string> } {
  const [path = '', search = ''] = url.split('?')
  return { path, query: Object.fromEntries(new URLSearchParams(search)) }
}

/**
 * A fetch mock keyed by method and path (the query is ignored for matching: the tests look at
 * it in `requests`). Unknown paths answer 404 not_found.
 */
export function mockByPath(handlers: Record<string, (request: RecordedRequest) => Response>) {
  return mockFetch((request) => {
    const handler = handlers[`${request.method} ${split(request.url).path}`]
    return handler ? handler(request) : json(404, { code: 'not_found', message: 'no route' })
  })
}

/** Mounts a view with the app's real routes (no guards), Pinia, i18n and a signed-in user. */
export async function mountDashboard(
  component: Component,
  path: string,
  props: Record<string, unknown> = {},
  options: { me?: Me; locale?: Locale } = {},
) {
  const pinia = createPinia()
  setActivePinia(pinia)
  useAuthStore().$patch({ me: options.me ?? streamerMe, status: 'authenticated' })
  const router = createRouter({ history: createMemoryHistory(), routes })
  await router.push(path)
  await router.isReady()
  const wrapper = mount(component, {
    props,
    global: { plugins: [pinia, createAppI18n(options.locale ?? 'en'), router] },
  })
  return { wrapper, router }
}
