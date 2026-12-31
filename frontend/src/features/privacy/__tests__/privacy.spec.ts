import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, lastOf, mockApi } from '@/__tests__/fetchMock'
import { mountPublic } from '@/features/public/__tests__/publicHarness'
import { fakeTurnstile, resetReportForTests } from '@/features/report/__tests__/turnstileFake'
import PrivacyRequestView from '../PrivacyRequestView.vue'
import PrivacyStatusView from '../PrivacyStatusView.vue'
import { saveDraft } from '../draft'
import { parseHandles, parseNicknames, parseStatusFragment, statusLink } from '../api'

afterEach(() => {
  sessionStorage.clear()
  resetReportForTests()
  vi.unstubAllGlobals()
})

const config = () => json(200, { turnstileSiteKey: 'site' })

describe('privacy helpers', () => {
  it('reads handles and nicknames as people type them', () => {
    expect(parseHandles('@Carlic_Live, alice\nbob  alice')).toEqual({
      handles: ['carlic_live', 'alice', 'bob'],
      invalid: [],
    })
    expect(parseHandles('ok_one x').invalid).toEqual(['x'])
    expect(parseNicknames(' Kira M \n\nkira_m\nKira M')).toEqual(['Kira M', 'kira_m'])
  })

  it('keeps the id and token in the fragment', () => {
    const link = statusLink('https://auc.example', 'pr-1', 'a+b/c')
    expect(link).toBe('https://auc.example/privacy/status#id=pr-1&k=a%2Bb%2Fc')
    expect(parseStatusFragment(new URL(link).hash)).toEqual({ id: 'pr-1', token: 'a+b/c' })
    expect(parseStatusFragment('#id=pr-1')).toBeUndefined()
  })
})

describe('PrivacyRequestView (/privacy, M5-09)', () => {
  async function open(routes: Parameters<typeof mockApi>[0], path = '/privacy?handle=carlic_live') {
    fakeTurnstile()
    const api = mockApi({ 'GET /api/public/config': config, ...routes })
    const mounted = await mountPublic(PrivacyRequestView, path, {})
    await flushPromises()
    return { ...mounted, requests: api.requests }
  }

  it('sends an erasure request and shows the status link once', async () => {
    const { wrapper, requests } = await open({
      'POST /api/v1/privacy-requests': () => json(201, { id: 'pr-1', statusToken: 'tok' }),
    })
    expect(
      (wrapper.get('[data-test="privacy-handles"]').element as HTMLTextAreaElement).value,
    ).toBe('carlic_live')
    await wrapper.get('[data-test="privacy-handles"]').setValue('carlic_live @Alice')
    await wrapper.get('[data-test="privacy-nicknames"]').setValue('kira_m\nKira M')
    await wrapper.get('[data-test="privacy-details"]').setValue(' I bid as kira_m in 2025. ')
    await wrapper.get('[data-test="privacy-form"]').trigger('submit')
    await flushPromises()
    expect(lastOf(requests)).toMatchObject({
      method: 'POST',
      url: '/api/v1/privacy-requests',
      body: {
        kind: 'erasure',
        handles: ['carlic_live', 'alice'],
        nicknames: ['kira_m', 'Kira M'],
        details: 'I bid as kira_m in 2025.',
        verifyTwitch: false,
        turnstileToken: 'tok-1',
      },
    })
    const link = wrapper.get('[data-test="privacy-status-link"]').element as HTMLInputElement
    expect(link.value).toBe(`${window.location.origin}/privacy/status#id=pr-1&k=tok`)
    expect(wrapper.text()).toContain('it is shown only once')
  })

  it('checks the handles before sending', async () => {
    const { wrapper, requests } = await open({}, '/privacy')
    await wrapper.get('[data-test="privacy-form"]').trigger('submit')
    expect(wrapper.text()).toContain('Name at least one streamer.')
    await wrapper.get('[data-test="privacy-handles"]').setValue('ok_name no!')
    await wrapper.get('[data-test="privacy-form"]').trigger('submit')
    expect(wrapper.text()).toContain('Not a handle: no!')
    expect(requests.filter((r) => r.method === 'POST')).toHaveLength(0)
  })

  it('asks to log in when "prove it with Twitch" has no session', async () => {
    const { wrapper, requests } = await open({
      'POST /api/v1/privacy-requests': () => json(401, { code: 'unauthorized', message: 'x' }),
    })
    await wrapper.get('[data-test="privacy-kind-access"]').setValue(true)
    await wrapper.get('[data-test="privacy-verify"] input').setValue(true)
    await wrapper.get('[data-test="privacy-form"]').trigger('submit')
    await flushPromises()
    expect(lastOf(requests)?.body).toMatchObject({ kind: 'access', verifyTwitch: true })
    const login = wrapper.get('[data-test="privacy-login"] a')
    expect(login.attributes('href')).toBe('/login?returnTo=/privacy?handle=carlic_live')
  })

  it('keeps what was typed over the login, until the request is sent', async () => {
    let signedIn = false
    const routes = {
      'POST /api/v1/privacy-requests': () =>
        signedIn
          ? json(201, { id: 'pr-1', statusToken: 'tok' })
          : json(401, { code: 'unauthorized', message: 'x' }),
    }
    const before = await open(routes)
    await before.wrapper.get('[data-test="privacy-kind-access"]').setValue(true)
    await before.wrapper.get('[data-test="privacy-nicknames"]').setValue('kira_m')
    await before.wrapper.get('[data-test="privacy-details"]').setValue('In 2025.')
    await before.wrapper.get('[data-test="privacy-verify"] input').setValue(true)
    await before.wrapper.get('[data-test="privacy-form"]').trigger('submit')
    await flushPromises()
    const login = before.wrapper.get('[data-test="privacy-login"] a')
    expect(login.attributes('href')).not.toContain('kira_m')
    await login.trigger('click')
    before.wrapper.unmount()

    signedIn = true
    const after = await open(routes)
    await after.wrapper.get('[data-test="privacy-form"]').trigger('submit')
    await flushPromises()
    expect(lastOf(after.requests)?.body).toMatchObject({
      kind: 'access',
      handles: ['carlic_live'],
      nicknames: ['kira_m'],
      details: 'In 2025.',
      verifyTwitch: true,
    })
    expect(Object.keys(sessionStorage).filter((key) => key.startsWith('auc.'))).toEqual([])
  })

  it('a draft of another page is not shown', async () => {
    saveDraft('/privacy?handle=bob', {
      kind: 'erasure',
      handles: 'bob',
      nicknames: 'kira_m',
      details: '',
      verifyTwitch: true,
    })
    const { wrapper } = await open({})
    const typed = wrapper.get('[data-test="privacy-nicknames"]').element as HTMLTextAreaElement
    expect(typed.value).toBe('')
  })

  it('says when requests are switched off', async () => {
    mockApi({ 'GET /api/public/config': () => json(200, { turnstileSiteKey: '' }) })
    const { wrapper } = await mountPublic(PrivacyRequestView, '/privacy', {})
    await flushPromises()
    expect(wrapper.find('[data-test="privacy-off"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="privacy-form"]').exists()).toBe(false)
  })
})

describe('PrivacyStatusView (/privacy/status)', () => {
  it('asks with the id and token from the fragment and shows the status', async () => {
    const { requests } = mockApi({
      'POST /api/v1/privacy-requests/status': () =>
        json(200, {
          kind: 'erasure',
          status: 'done',
          createdAt: '2026-12-01T10:00:00Z',
          closedAt: '2026-12-03T10:00:00Z',
        }),
    })
    const { wrapper } = await mountPublic(PrivacyStatusView, '/privacy/status#id=pr-1&k=tok', {})
    await flushPromises()
    expect(lastOf(requests)?.body).toEqual({ id: 'pr-1', token: 'tok' })
    expect(wrapper.get('[data-test="status-state"]').text()).toBe('Done')
    expect(wrapper.text()).toContain('Erase my data')
    expect(wrapper.text()).toContain('Closed')
  })

  it('a wrong link and a missing one are explained', async () => {
    mockApi({
      'POST /api/v1/privacy-requests/status': () => json(404, { code: 'not_found', message: 'x' }),
    })
    const wrong = await mountPublic(PrivacyStatusView, '/privacy/status#id=pr-1&k=bad', {})
    await flushPromises()
    expect(wrong.wrapper.find('[data-test="status-not-found"]').exists()).toBe(true)
    const missing = await mountPublic(PrivacyStatusView, '/privacy/status', {})
    await flushPromises()
    expect(missing.wrapper.find('[data-test="status-missing"]').exists()).toBe(true)
  })
})
