import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import HandleOnboardingView from '../views/HandleOnboardingView.vue'
import type { HandleAvailability, Me } from '@/shared/api/generated/dto'
import { deferred, json, lastOf, mockFetch, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'

const newUser: Me = {
  user: { id: 'u1', displayName: 'Carlic', role: 'user' },
  streamer: null,
  suggestedHandle: 'Carlic_Live',
}
const streamer = (handle: string): Me => ({ ...newUser, streamer: { handle } })

/** GET /api/v1/handles/{h}: `taken` and `admin` are unavailable, the rest available. */
const availability: Handler = (request) => {
  const handle = decodeURIComponent(request.url.split('/').pop() ?? '')
  const answer: HandleAvailability =
    handle === 'taken'
      ? { handle, available: false, reason: 'handle_taken' }
      : handle === 'admin'
        ? { handle, available: false, reason: 'handle_reserved' }
        : { handle, available: true }
  return json(200, answer)
}

/** Routes `extra` first ("METHOD path"), then handle checks; anything else is a 404. */
function api(extra: Record<string, Handler> = {}) {
  return mockFetch((request) => {
    const handler = extra[`${request.method} ${request.url}`]
    if (handler) return handler(request)
    if (request.method === 'GET' && request.url.startsWith('/api/v1/handles/'))
      return availability(request)
    return json(404, { code: 'not_found', message: 'no route' })
  })
}

async function setup(
  path = '/onboarding/handle?returnTo=%2Fsettings',
  me: Me = newUser,
  locale: 'en' | 'ru' = 'en',
) {
  const mounted = await mountView(HandleOnboardingView, path, { me, locale })
  const input = mounted.wrapper.get<HTMLInputElement>('[data-test="handle-input"]')
  const status = () => mounted.wrapper.get('[data-test="handle-status"]').text()
  const error = () => mounted.wrapper.find('.a-field__error')
  const submit = mounted.wrapper.get('[data-test="handle-submit"]')
  return { ...mounted, input, status, error, submit }
}

const handleRequests = (requests: { url: string }[]) =>
  requests.filter((r) => r.url.startsWith('/api/v1/handles/')).map((r) => r.url)

async function wait(ms: number) {
  await vi.advanceTimersByTimeAsync(ms)
  await flushPromises()
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('HandleOnboardingView', () => {
  it('prefills the suggested handle, lower-cased, and previews the public URL', async () => {
    const { requests } = api()
    const { input, wrapper, status } = await setup()
    expect(input.element.value).toBe('carlic_live')
    expect(wrapper.get('[data-test="handle-preview"]').text()).toBe(
      `${window.location.host}/@carlic_live`,
    )
    await wait(300)
    expect(handleRequests(requests)).toEqual(['/api/v1/handles/carlic_live'])
    expect(status()).toBe('This handle is available.')
  })

  it('checks 300 ms after the last keystroke, once', async () => {
    const { requests } = api()
    const { input, status } = await setup('/onboarding/handle', {
      ...newUser,
      suggestedHandle: undefined,
    })
    expect(input.element.value).toBe('')

    await input.setValue('abc')
    await wait(100)
    await input.setValue('abcd')
    expect(status()).toBe('Checking…')
    await wait(299)
    expect(handleRequests(requests)).toEqual([])
    await wait(1)
    expect(handleRequests(requests)).toEqual(['/api/v1/handles/abcd'])
    expect(status()).toBe('This handle is available.')
  })

  it('lower-cases what the user types', async () => {
    api()
    const { input } = await setup()
    await input.setValue('MyName')
    expect(input.element.value).toBe('myname')
  })

  it('keeps the field lower-case when only the case changes', async () => {
    api()
    const { input } = await setup()
    await input.setValue('foo')
    await input.setValue('Foo') // lower-cases to the same value: no reactive change
    expect(input.element.value).toBe('foo')
  })

  it('does not say "Checking…" for a handle too short to check', async () => {
    const { requests } = api()
    const { input, status } = await setup()
    await input.setValue('ab')
    expect(status()).toBe('')
    await wait(300)
    expect(status()).toBe('Use at least 3 characters.') // the reason, announced once known
    expect(handleRequests(requests)).toEqual([])
    await input.setValue('abc')
    expect(status()).toBe('Checking…')
  })

  it('discards an availability answer for a handle the user already changed', async () => {
    const slow = deferred<Response>()
    const { requests } = api({ 'GET /api/v1/handles/first': () => slow.promise })
    const { input, status, error } = await setup()
    await input.setValue('first')
    await wait(300)
    await input.setValue('second')
    slow.resolve(json(200, { handle: 'first', available: false, reason: 'handle_taken' }))
    await wait(300)
    expect(handleRequests(requests)).toEqual(['/api/v1/handles/first', '/api/v1/handles/second'])
    expect(error().exists()).toBe(false)
    expect(status()).toBe('This handle is available.')
  })

  it('reports bad characters at once and short handles after the pause, without asking', async () => {
    const { requests } = api()
    const { input, error, submit } = await setup()
    await input.setValue('my-name')
    expect(error().text()).toBe('Only a–z, 0–9 and _ are allowed.')
    expect(input.attributes('aria-invalid')).toBe('true')
    expect(submit.attributes('disabled')).toBeDefined()

    await input.setValue('ab')
    expect(error().exists()).toBe(false)
    await wait(300)
    expect(error().text()).toBe('Use at least 3 characters.')

    await input.setValue('a'.repeat(26))
    expect(error().text()).toBe('Use at most 25 characters.')
    await wait(300)
    expect(handleRequests(requests)).toEqual([])
  })

  it.each([
    ['taken', 'This handle is already taken.'],
    ['admin', 'This handle is reserved. Pick another one.'],
  ])('shows the server reason for %s and blocks submit', async (handle, message) => {
    api()
    const { input, error, submit, status } = await setup()
    await input.setValue(handle)
    await wait(300)
    expect(error().text()).toBe(message)
    expect(status()).toBe(message) // announced through the live region
    expect(submit.attributes('disabled')).toBeDefined()
  })

  it('shows reasons in Russian', async () => {
    api()
    const { input, error } = await setup('/onboarding/handle', newUser, 'ru')
    await input.setValue('taken')
    await wait(300)
    expect(error().text()).toBe('Это имя уже занято.')
  })

  it('claims the handle and continues to returnTo', async () => {
    const { requests } = api({ 'POST /api/v1/me/handle': () => json(201, streamer('carlic_live')) })
    const { wrapper, router, auth } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(lastOf(requests)).toMatchObject({ method: 'POST', body: { handle: 'carlic_live' } })
    expect(auth.me?.streamer?.handle).toBe('carlic_live')
    expect(router.currentRoute.value.fullPath).toBe('/settings')
  })

  it('goes to / when returnTo is unsafe', async () => {
    api({ 'POST /api/v1/me/handle': () => json(201, streamer('carlic_live')) })
    const { wrapper, router } = await setup('/onboarding/handle?returnTo=%2F%2Fevil.example')
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/')
  })

  it('never returns to the login page or the picker itself (L27)', async () => {
    api({ 'POST /api/v1/me/handle': () => json(201, streamer('carlic_live')) })
    const { wrapper, router } = await setup(
      `/onboarding/handle?returnTo=${encodeURIComponent('/login/?returnTo=/history')}`,
    )
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/history')
  })

  it('keeps the field read-only while the claim is out (nit)', async () => {
    const claim = deferred<Response>()
    api({ 'POST /api/v1/me/handle': () => claim.promise })
    const { wrapper, input } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    expect(input.attributes('readonly')).toBeDefined()
    claim.resolve(json(409, { code: 'handle_taken', message: 'taken' }))
    await flushPromises()
    expect(input.attributes('readonly')).toBeUndefined()
  })

  it('shows a handle taken meanwhile inline', async () => {
    api({ 'POST /api/v1/me/handle': () => json(409, { code: 'handle_taken', message: 'taken' }) })
    const { wrapper, router, error } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(error().text()).toBe('This handle is already taken.')
    expect(router.currentRoute.value.path).toBe('/onboarding/handle')
  })

  it('ignores a stale "taken" for a handle the user changed while submitting', async () => {
    const claim = deferred<Response>()
    api({ 'POST /api/v1/me/handle': () => claim.promise })
    const { wrapper, input, error, status, router } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await input.setValue('another_one')
    claim.resolve(json(409, { code: 'handle_taken', message: 'taken' }))
    await flushPromises()
    expect(error().exists()).toBe(false)
    await wait(300)
    expect(status()).toBe('This handle is available.')
    expect(router.currentRoute.value.path).toBe('/onboarding/handle')
  })

  it('shows why when reloading the account fails after has_handle', async () => {
    api({
      'POST /api/v1/me/handle': () => json(409, { code: 'has_handle', message: 'done' }),
      'GET /api/v1/me': () => json(503, { code: 'unavailable', message: 'down' }),
    })
    const { wrapper, router } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-test="submit-error"]').text()).toBe(
      'The service is briefly unavailable. Try again in a moment.',
    )
    expect(router.currentRoute.value.path).toBe('/onboarding/handle')
  })

  it('goes to login when the account turns out to be logged out after has_handle', async () => {
    api({
      'POST /api/v1/me/handle': () => json(409, { code: 'has_handle', message: 'done' }),
      'GET /api/v1/me': () => json(401, { code: 'unauthorized', message: 'no' }),
    })
    const { wrapper, router } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/login')
  })

  it('moves on when the account already has a handle (another tab)', async () => {
    const { requests } = api({
      'POST /api/v1/me/handle': () => json(409, { code: 'has_handle', message: 'done' }),
      'GET /api/v1/me': () => json(200, streamer('other')),
    })
    const { wrapper, router, auth } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(requests.some((r) => r.url === '/api/v1/me')).toBe(true)
    expect(auth.me?.streamer?.handle).toBe('other')
    expect(router.currentRoute.value.fullPath).toBe('/settings')
  })

  it('explains rate limiting with the wait time', async () => {
    api({
      'POST /api/v1/me/handle': () =>
        json(429, { code: 'rate_limited', message: 'slow' }, { 'Retry-After': '12' }),
    })
    const { wrapper } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    const banner = wrapper.get('[data-test="submit-error"]')
    expect(banner.attributes('role')).toBe('alert')
    expect(banner.text()).toBe('Too many requests. Try again in 12 s.')
  })

  it('sends any 401 back to login, whatever its code', async () => {
    api({ 'POST /api/v1/me/handle': () => json(401, { code: 'session_expired', message: 'no' }) })
    const { wrapper, router } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/login')
  })

  it('sends an expired session back to login', async () => {
    api({
      'POST /api/v1/me/handle': () => json(401, { code: 'unauthorized', message: 'no' }),
    })
    const { wrapper, router } = await setup()
    await wait(300)
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/login')
    expect(router.currentRoute.value.query.returnTo).toBe('/onboarding/handle?returnTo=%2Fsettings')
  })

  it('lets the user submit when the availability check failed', async () => {
    const { requests } = api({
      'GET /api/v1/handles/carlic_live': () => json(503, { code: 'unavailable', message: 'x' }),
      'POST /api/v1/me/handle': () => json(201, streamer('carlic_live')),
    })
    const { wrapper, status, submit } = await setup()
    await wait(300)
    expect(status()).toBe('Couldn’t check this handle right now. You can still continue.')
    expect(submit.attributes('disabled')).toBeUndefined()
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(lastOf(requests)?.method).toBe('POST')
  })
})
