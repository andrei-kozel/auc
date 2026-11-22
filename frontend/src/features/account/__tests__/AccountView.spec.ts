import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import AccountView from '../AccountView.vue'
import type { Me } from '@/shared/api/generated/dto'
import { useToast } from '@/shared/ui'
import { json, lastOf, mockApi, noContent } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'

const me: Me = {
  user: { id: 'u1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

afterEach(() => {
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('AccountView', () => {
  it('shows who is signed in, the handle and the public URL', async () => {
    const { wrapper } = await mountView(AccountView, '/', { me })
    expect(wrapper.get('[data-test="home-greeting"]').text()).toBe('Hi, Carlic')
    expect(wrapper.get('[data-test="home-handle"]').text()).toBe('@carlic_live')
    expect(wrapper.text()).toContain(`${window.location.host}/@carlic_live`)
  })

  it('has exactly one main landmark, from the app shell (L32)', async () => {
    const { wrapper } = await mountView(AccountView, '/', { me })
    const mains = wrapper.findAll('main')
    expect(mains).toHaveLength(1)
    expect(mains[0]?.classes()).toContain('shell__main')
  })

  it.each([
    ['logout', '/api/v1/auth/logout'],
    ['logout-all', '/api/v1/auth/logout-all'],
  ])('%s ends the session and goes to /login', async (button, path) => {
    const { requests } = mockApi({ [`POST ${path}`]: () => noContent() })
    const { wrapper, router, auth } = await mountView(AccountView, '/', { me })
    await wrapper.get(`[data-test="${button}"]`).trigger('click')
    await flushPromises()
    // The shell also loads the integration status (M3 reconnect banner); only writes matter here.
    const writes = requests.filter((r) => r.method !== 'GET')
    expect(writes.map((r) => `${r.method} ${r.url}`)).toEqual([`POST ${path}`])
    expect(auth.status).toBe('anonymous')
    expect(router.currentRoute.value.path).toBe('/login')
  })

  it('shows an error toast when logging out fails', async () => {
    mockApi({ 'POST /api/v1/auth/logout': () => json(503, { code: 'unavailable', message: 'x' }) })
    const { wrapper, router } = await mountView(AccountView, '/', { me })
    await wrapper.get('[data-test="logout"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/')
    const toast = lastOf(useToast().toasts)
    expect(toast).toMatchObject({ tone: 'danger' })
    expect(toast?.message).toBe(
      'Couldn’t log out. The service is briefly unavailable. Try again in a moment.',
    )
  })

  it('says "try again" only once in the logout error toast, in both languages', async () => {
    mockApi({ 'POST /api/v1/auth/logout': () => json(500, { code: 'internal', message: 'x' }) })
    const en = await mountView(AccountView, '/', { me })
    await en.wrapper.get('[data-test="logout"]').trigger('click')
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe(
      'Couldn’t log out. Something went wrong. Try again.',
    )

    const ru = await mountView(AccountView, '/', { me, locale: 'ru' })
    await ru.wrapper.get('[data-test="logout"]').trigger('click')
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe(
      'Не удалось выйти. Что-то пошло не так. Попробуйте ещё раз.',
    )
  })
})
