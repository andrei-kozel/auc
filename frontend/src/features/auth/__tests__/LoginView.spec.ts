import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import LoginView from '../views/LoginView.vue'
import { browser } from '../store'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

describe('LoginView', () => {
  it('offers Twitch login and says that no email is stored', async () => {
    const { wrapper } = await mountView(LoginView, '/login')
    expect(wrapper.get('h1').text()).toBe('Log in to auc')
    expect(wrapper.get('[data-test="login-button"]').text()).toBe('Log in with Twitch')
    expect(wrapper.text()).toContain('never stores your email address')
    expect(wrapper.find('[data-test="login-error"]').exists()).toBe(false)
  })

  it.each([
    ['login_failed', 'Logging in didn’t work. Try again.'],
    ['login_cancelled', 'The Twitch login was cancelled. Nothing was changed.'],
    ['login_expired', 'The login took too long and expired. Try again.'],
    ['login_unavailable', 'Logging in with Twitch isn’t available on this server right now.'],
    ['blocked', 'This account is blocked. Your data is kept.'],
    ['something_new', 'Logging in didn’t work. Try again.'],
  ])('shows ?error=%s as an alert', async (code, message) => {
    const { wrapper } = await mountView(LoginView, `/login?error=${code}`)
    const banner = wrapper.get('[data-test="login-error"]')
    expect(banner.attributes('role')).toBe('alert')
    expect(banner.text()).toBe(message)
  })

  it('shows the error in Russian', async () => {
    const { wrapper } = await mountView(LoginView, '/login?error=login_cancelled', {
      locale: 'ru',
    })
    expect(wrapper.get('[data-test="login-error"]').text()).toBe(
      'Вход через Twitch отменён. Ничего не изменилось.',
    )
    expect(wrapper.get('[data-test="login-button"]').text()).toBe('Войти через Twitch')
  })

  it('does not ask a viewer from the privacy form for an account to stream from', async () => {
    const lead = async (path: string, locale: 'en' | 'ru' = 'en') =>
      (await mountView(LoginView, path, { locale })).wrapper.get('[data-test="login-lead"]').text()
    const fromForm = '/login?returnTo=%2Fprivacy%3Fhandle%3Dbob'
    expect(await lead('/login?returnTo=%2Fsettings')).toContain('you stream from')
    expect(await lead(fromForm)).toBe('Log in with your Twitch account.')
    expect(await lead(fromForm, 'ru')).toBe('Войдите через свой аккаунт Twitch.')
    // PG-14: an invited moderator need not stream.
    expect(await lead('/login?returnTo=%2Finvite')).toBe(
      'Log in with Twitch to accept the moderator invite.',
    )
    expect(await lead('/login?returnTo=%2Finvited')).toContain('you stream from')
  })

  it('goes to Twitch with the sanitised returnTo', async () => {
    const assign = vi.spyOn(browser, 'assign').mockImplementation(() => {})
    const { wrapper } = await mountView(LoginView, '/login?returnTo=%2Fsettings%3Ftab%3Da')
    await wrapper.get('[data-test="login-button"]').trigger('click')
    expect(assign).toHaveBeenCalledWith('/api/v1/auth/twitch/login?returnTo=%2Fsettings%3Ftab%3Da')

    const unsafe = await mountView(LoginView, '/login?returnTo=%2F%2Fevil.example')
    await unsafe.wrapper.get('[data-test="login-button"]').trigger('click')
    expect(assign).toHaveBeenLastCalledWith('/api/v1/auth/twitch/login?returnTo=%2F')
  })

  it('makes the button usable again when the page comes back from the back/forward cache', async () => {
    vi.spyOn(browser, 'assign').mockImplementation(() => {})
    const remove = vi.spyOn(window, 'removeEventListener')
    const { wrapper } = await mountView(LoginView, '/login')
    const button = wrapper.get('[data-test="login-button"]')
    await button.trigger('click')
    expect(button.attributes('aria-busy')).toBe('true')

    window.dispatchEvent(new Event('pageshow'))
    await flushPromises()
    expect(button.attributes('aria-busy')).toBeUndefined()

    wrapper.unmount()
    expect(remove).toHaveBeenCalledWith('pageshow', expect.any(Function))
  })

  it('does not show the unreachable banner after a logout', async () => {
    const { wrapper, auth } = await mountView(LoginView, '/login')
    mockApi({
      'GET /api/v1/me': () => json(503, { code: 'unavailable', message: 'down' }),
      'POST /api/v1/auth/logout': () => json(204),
    })
    auth.$patch({ status: 'authenticated' })
    await auth.fetchMe().catch(() => undefined)
    await flushPromises()
    expect(wrapper.find('[data-test="login-unreachable"]').exists()).toBe(true)
    await auth.logout()
    await flushPromises()
    expect(wrapper.find('[data-test="login-unreachable"]').exists()).toBe(false)
  })

  it('explains when the API is unreachable and retries', async () => {
    let up = false
    mockApi({
      'GET /api/v1/me': () =>
        up
          ? json(200, { user: { id: 'u', displayName: 'C', role: 'user' }, streamer: null })
          : json(503, { code: 'unavailable', message: 'down' }),
    })
    const { wrapper, router, auth } = await mountView(LoginView, '/login?returnTo=%2Fsettings')
    await auth.fetchMe().catch(() => undefined)
    await flushPromises()
    const banner = wrapper.get('[data-test="login-unreachable"]')
    expect(banner.text()).toContain('Can’t reach auc right now')

    up = true
    await banner.get('button').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/settings')
  })
})
