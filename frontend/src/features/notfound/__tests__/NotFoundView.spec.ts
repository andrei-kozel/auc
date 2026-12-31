import { describe, expect, it } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'
import { mountView } from '@/__tests__/mountView'
import { routes } from '@/router/routes'
import NotFoundView from '../NotFoundView.vue'

describe('unknown addresses (PG-15)', () => {
  it.each(['/nope', '/settings/extra', '/@ab', '/@carlic_live/other'])(
    '%s has a page of its own, and needs no login',
    (path) => {
      const route = createRouter({ history: createMemoryHistory(), routes }).resolve(path)
      expect(route.name).toBe('not-found')
      expect(route.matched[0]?.redirect).toBeUndefined()
      expect(route.meta).toEqual({})
    },
  )

  it.each([
    ['en', 'Page not found'],
    ['ru', 'Страница не найдена'],
  ] as const)('says so and leads to the start page (%s)', async (locale, title) => {
    const { wrapper } = await mountView(NotFoundView, '/nope', { locale })
    expect(wrapper.get('h1').text()).toBe(title)
    expect(wrapper.get('[data-test="not-found-start"]').attributes('href')).toBe('/')
  })
})
