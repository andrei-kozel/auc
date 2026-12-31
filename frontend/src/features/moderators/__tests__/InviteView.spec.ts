import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises } from '@vue/test-utils'
import { ApiError } from '@/shared/api/http'
import type { InvitePreview, Moderating } from '@/shared/api/contract'
import type { Me } from '@/shared/api/generated/dto'
import { mountView } from '@/__tests__/mountView'
import { deferred, json, mockApi } from '@/__tests__/fetchMock'
import * as moderatorsApi from '../api'
import { installInviteTokenGuard, readInviteToken } from '../inviteToken'
import InviteView from '../InviteView.vue'

vi.mock('../api')
const api = vi.mocked(moderatorsApi)

const token = 'T0k3n_-'.repeat(6) + 'abcdefghi'
const me = { id: 'u1', name: 'Mod', streamer: null } as unknown as Me

const preview: InvitePreview = {
  streamerHandle: 'streamy',
  streamerName: 'Streamy',
  preset: 'helper',
  permissions: ['placeBids', 'editLots', 'groupLots'],
  expiresAt: '2026-12-16T10:00:00Z',
}
const moderating = {
  streamerId: 's1',
  streamerHandle: 'streamy',
  streamerName: 'Streamy',
} as Moderating

const err = (status: number, code: string, retryAfter?: number) =>
  new ApiError(status, code, code, retryAfter)

const clearRobots = () =>
  document.head.querySelectorAll('meta[name="robots"]').forEach((m) => m.remove())

beforeEach(() => {
  vi.resetAllMocks()
  sessionStorage.clear()
  sessionStorage.setItem('auc.invite', token)
  clearRobots()
})
afterEach(() => {
  vi.unstubAllGlobals()
  clearRobots()
})
// A mounted page keeps listening for new tokens; one left over would answer the next test's.
enableAutoUnmount(afterEach)

async function open(options: Parameters<typeof mountView>[2] = { me }) {
  const result = await mountView(InviteView, '/invite', options)
  await flushPromises()
  return result
}

describe('InviteView', () => {
  it('sends a logged-out visitor to login without the token in the URL', async () => {
    const { router } = await open({ me: null })
    expect(router.currentRoute.value.path).toBe('/login')
    expect(router.currentRoute.value.query).toEqual({ returnTo: '/invite' })
    expect(router.currentRoute.value.fullPath).not.toContain(token)
    expect(api.previewInvite).not.toHaveBeenCalled()
    expect(readInviteToken()).toBe(token)
  })

  it('loads the auth state first when it is still idle', async () => {
    mockApi({ 'GET /api/v1/me': () => json(401, { code: 'unauthorized', message: 'no' }) })
    const { router, auth } = await open({})
    expect(auth.status).toBe('anonymous')
    expect(router.currentRoute.value.path).toBe('/login')
  })

  it('previews after loading an idle auth state that turns out logged in', async () => {
    mockApi({ 'GET /api/v1/me': () => json(200, me) })
    api.previewInvite.mockResolvedValue(preview)
    const { wrapper } = await open({})
    expect(api.previewInvite).toHaveBeenCalledWith(token)
    expect(wrapper.text()).toContain('Streamy')
  })

  it('says the link is invalid, without an API call, when there is no token', async () => {
    sessionStorage.clear()
    const { wrapper } = await open()
    expect(wrapper.text()).toContain('This invite link is not valid or has expired')
    expect(api.previewInvite).not.toHaveBeenCalled()
  })

  it('shows the preview and accepts once', async () => {
    api.previewInvite.mockResolvedValue(preview)
    const pending = deferred<Moderating>()
    api.acceptInvite.mockReturnValue(pending.promise)
    const { wrapper } = await open()

    expect(api.previewInvite).toHaveBeenCalledWith(token)
    const text = wrapper.text()
    expect(text).toContain('Streamy')
    expect(text).toContain('@streamy')
    expect(text).toContain('Helper')
    expect(text).toContain('Place bids')
    expect(text).toContain('Edit lots')
    expect(text).toContain('Group lots')
    expect(text).toContain('2026')

    const button = wrapper.get('[data-test="invite-accept"]')
    await button.trigger('click')
    await button.trigger('click')
    expect(api.acceptInvite).toHaveBeenCalledTimes(1)
    expect(api.acceptInvite).toHaveBeenCalledWith(token)
    expect(button.attributes('aria-busy')).toBe('true')

    pending.resolve(moderating)
    await flushPromises()
    expect(wrapper.text()).toContain('You are now a moderator of Streamy')
    expect(readInviteToken()).toBeNull()
  })

  it.each([
    [true, { id: 'u1', name: 'Mod', streamer: { handle: 'mod' } }],
    [false, me],
  ])(
    'success links to the streamer’s moderator view, with or without a handle (%s)',
    async (_withHandle, user) => {
      api.previewInvite.mockResolvedValue(preview)
      api.acceptInvite.mockResolvedValue(moderating)
      const { wrapper } = await open({ me: user as unknown as Me })
      await wrapper.get('[data-test="invite-accept"]').trigger('click')
      await flushPromises()
      expect(wrapper.text()).toContain('You are now a moderator of Streamy')
      const link = wrapper.get('[data-test="invite-continue"]')
      expect(link.attributes('href')).toBe(`/mod/${preview.streamerHandle}`)
    },
  )

  it('shows invalid and clears the token on 404 invite_invalid at preview', async () => {
    api.previewInvite.mockRejectedValue(err(404, 'invite_invalid'))
    const { wrapper } = await open()
    expect(wrapper.text()).toContain('This invite link is not valid or has expired')
    expect(readInviteToken()).toBeNull()
  })

  it('shows invalid and clears the token on 404 at accept', async () => {
    api.previewInvite.mockResolvedValue(preview)
    api.acceptInvite.mockRejectedValue(err(404, 'invite_invalid'))
    const { wrapper } = await open()
    await wrapper.get('[data-test="invite-accept"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('This invite link is not valid or has expired')
    expect(readInviteToken()).toBeNull()
  })

  it.each([
    ['own_invite', 'This is your own invite link'],
    ['already_moderator', 'You already moderate Streamy'],
    ['limit', 'Streamy has reached their moderator limit'],
  ])('shows the 409 %s state and keeps the token', async (code, message) => {
    api.previewInvite.mockResolvedValue(preview)
    api.acceptInvite.mockRejectedValue(err(409, code))
    const { wrapper } = await open()
    await wrapper.get('[data-test="invite-accept"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain(message)
    expect(readInviteToken()).toBe(token)
  })

  it('shows a rate-limit message on 429 and keeps the token', async () => {
    api.previewInvite.mockResolvedValue(preview)
    api.acceptInvite.mockRejectedValue(err(429, 'rate_limited', 30))
    const { wrapper } = await open()
    await wrapper.get('[data-test="invite-accept"]').trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('Too many attempts, try again in a minute')
    expect(readInviteToken()).toBe(token)
  })

  it('shows the rate-limit message when the preview is limited', async () => {
    api.previewInvite.mockRejectedValue(err(429, 'rate_limited'))
    const { wrapper } = await open()
    expect(wrapper.text()).toContain('Too many attempts, try again in a minute')
  })

  it('sets noindex while mounted', async () => {
    api.previewInvite.mockResolvedValue(preview)
    const { wrapper } = await open()
    expect(document.head.querySelector('meta[name="robots"]')?.getAttribute('content')).toBe(
      'noindex',
    )
    wrapper.unmount()
    expect(document.head.querySelector('meta[name="robots"]')).toBeNull()
  })

  describe('a second link opened in the same tab', () => {
    const newToken = 'N3w_t0k3n-'.repeat(4) + 'abc'
    const fresh: InvitePreview = { ...preview, streamerName: 'Fresh', streamerHandle: 'fresh' }

    async function openWithGuard() {
      const result = await open()
      installInviteTokenGuard(result.router)
      return result
    }
    async function paste(router: Awaited<ReturnType<typeof open>>['router']) {
      await router.push(`/invite#t=${newToken}`)
      await flushPromises()
    }

    it('replaces an invalid outcome with the new preview', async () => {
      api.previewInvite.mockRejectedValueOnce(err(404, 'invite_invalid'))
      api.previewInvite.mockResolvedValueOnce(fresh)
      const { wrapper, router } = await openWithGuard()
      expect(wrapper.find('[data-test="invite-invalid"]').exists()).toBe(true)
      expect(wrapper.get('[data-test="invite-start"]').attributes('href')).toBe('/')

      await paste(router)
      expect(api.previewInvite).toHaveBeenLastCalledWith(newToken)
      expect(wrapper.find('[data-test="invite-invalid"]').exists()).toBe(false)
      expect(wrapper.find('[data-test="invite-start"]').exists()).toBe(false)
      expect(wrapper.text()).toContain('Fresh')
      expect(router.currentRoute.value.fullPath).toBe('/invite')
    })

    it('drops the previous preview and accepts the new invite', async () => {
      api.previewInvite.mockResolvedValueOnce(preview)
      const next = deferred<InvitePreview>()
      api.previewInvite.mockReturnValueOnce(next.promise)
      api.acceptInvite.mockResolvedValue(moderating)
      const { wrapper, router } = await openWithGuard()
      expect(wrapper.text()).toContain('Streamy')

      await paste(router)
      expect(wrapper.find('[data-test="invite-loading"]').exists()).toBe(true)
      expect(wrapper.text()).not.toContain('Streamy')
      expect(wrapper.find('[data-test="invite-accept"]').exists()).toBe(false)

      next.resolve(fresh)
      await flushPromises()
      await wrapper.get('[data-test="invite-accept"]').trigger('click')
      expect(api.acceptInvite).toHaveBeenCalledWith(newToken)
    })

    it('replaces a success with the new preview', async () => {
      api.previewInvite.mockResolvedValueOnce(preview)
      api.previewInvite.mockResolvedValueOnce(fresh)
      api.acceptInvite.mockResolvedValue(moderating)
      const { wrapper, router } = await openWithGuard()
      await wrapper.get('[data-test="invite-accept"]').trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-test="invite-success"]').exists()).toBe(true)

      await paste(router)
      expect(wrapper.find('[data-test="invite-success"]').exists()).toBe(false)
      expect(wrapper.text()).toContain('Fresh')
      expect(wrapper.find('[data-test="invite-accept"]').exists()).toBe(true)
    })

    it('ignores the answer to an accept sent for the previous link', async () => {
      api.previewInvite.mockResolvedValueOnce(preview)
      const next = deferred<InvitePreview>()
      api.previewInvite.mockReturnValueOnce(next.promise)
      const pending = deferred<Moderating>()
      api.acceptInvite.mockReturnValue(pending.promise)
      const { wrapper, router } = await openWithGuard()
      await wrapper.get('[data-test="invite-accept"]').trigger('click')

      await paste(router)
      pending.resolve(moderating)
      await flushPromises()
      expect(wrapper.find('[data-test="invite-success"]').exists()).toBe(false)
      expect(readInviteToken()).toBe(newToken)

      next.resolve(fresh)
      await flushPromises()
      expect(wrapper.text()).toContain('Fresh')
      expect(wrapper.get('[data-test="invite-accept"]').attributes('aria-busy')).not.toBe('true')
    })
  })

  it('renders in Russian', async () => {
    api.previewInvite.mockResolvedValue(preview)
    const { wrapper } = await open({ me, locale: 'ru' })
    expect(wrapper.text()).toContain('Помощник')
    expect(wrapper.text()).toContain('Делать ставки')
  })
})
