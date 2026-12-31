import { afterEach, describe, expect, it, vi } from 'vitest'
import { api } from '@/shared/api/http'
import { getEarly } from '@/shared/api/early'
import { routes } from '../routes'

afterEach(() => vi.restoreAllMocks())

describe('routes that ask for their first answer early (UX-26)', () => {
  it.each([
    ['board', '/api/v1/auctions/current'],
    ['wheel', '/api/v1/auctions/current'],
    ['moderator', '/api/v1/moderating'],
  ])(
    '%s asks for %s while its code loads',
    async (name, path) => {
      const get = vi.spyOn(api, 'get').mockImplementation(() => new Promise(() => {}))
      const load = routes.find((route) => route.name === name)?.component as () => Promise<unknown>
      const loaded = load()
      expect(get.mock.calls.map(([asked]) => asked)).toEqual([path])
      void getEarly(path)
      expect(get).toHaveBeenCalledTimes(1)
      await loaded
    },
    30_000,
  )
})
