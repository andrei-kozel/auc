import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'

import { json, mockApi, noContent } from '@/__tests__/fetchMock'
import type {
  AdminMe,
  AdminPrivacyRequest,
  AdminReport,
  AdminReportGroup,
  AdminUser,
} from '@/shared/api/generated/dto'

import { adminApi, isAdminApiError, loginUrl, navigation, query } from '../api'
import { overrideState } from '../format'
import { routes } from '../router'
import { useAdminStore } from '../store'
import PrivacyView from '../views/PrivacyView.vue'
import ReportsView from '../views/ReportsView.vue'
import UserView from '../views/UserView.vue'

const me = (sessionAgeS: number): AdminMe => ({ userId: 'admin-1', name: 'Admin', sessionAgeS })

let assigned: string[]
beforeEach(() => {
  setActivePinia(createPinia())
  assigned = []
  vi.spyOn(navigation, 'assign').mockImplementation((url) => void assigned.push(url))
  vi.spyOn(navigation, 'current').mockReturnValue('/privacy/r1')
})
afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  document.body.innerHTML = ''
})

describe('admin api', () => {
  it('builds login URLs for paths of the admin SPA only', () => {
    expect(loginUrl('/privacy/r1?x=1')).toBe(
      '/admin/api/auth/login?returnTo=%2Fprivacy%2Fr1%3Fx%3D1',
    )
    expect(loginUrl('//evil.example')).toBe('/admin/api/auth/login?returnTo=%2F')
    expect(loginUrl('https://evil.example')).toBe('/admin/api/auth/login?returnTo=%2F')
    expect(query({ a: 'x', b: '', c: undefined })).toBe('?a=x')
  })

  it('sends a stale login through the login and back to the page', async () => {
    mockApi({
      'POST /admin/api/users/u1/block': () =>
        json(401, { code: 'reauth_required', message: 'log in again' }),
    })
    const error = await adminApi.post('/users/u1/block', { reason: 'x' }).catch((e) => e)
    expect(isAdminApiError(error, 'reauth_required')).toBe(true)
    expect(assigned).toEqual([loginUrl('/privacy/r1')])
  })

  it('posts JSON and treats 202 and 204 as no body', async () => {
    const { requests } = mockApi({
      'POST /admin/api/privacy-requests/r1/reject': () => noContent(),
      'POST /admin/api/privacy-requests/r1/execute': () => new Response(null, { status: 202 }),
    })
    await expect(adminApi.post('/privacy-requests/r1/reject', { reason: 'r' })).resolves.toBe(
      undefined,
    )
    await expect(adminApi.post('/privacy-requests/r1/execute', {})).resolves.toBe(undefined)
    expect(requests[0]?.headers['content-type']).toBe('application/json')
    expect(requests[0]?.body).toEqual({ reason: 'r' })
  })
})

describe('admin store', () => {
  it('knows when a destructive action needs a new login', async () => {
    mockApi({ 'GET /admin/api/me': () => json(200, me(500)) })
    const store = useAdminStore()
    await store.load()
    expect(store.state).toBe('ready')
    expect(store.ensureFresh()).toBe(true)
    expect(store.ensureFresh(Date.now() + 60_000)).toBe(false)
    expect(assigned).toEqual([loginUrl('/privacy/r1')])
  })

  it('is signed out on 401', async () => {
    mockApi({ 'GET /admin/api/me': () => json(401, { code: 'unauthorized', message: 'login' }) })
    const store = useAdminStore()
    await store.load()
    expect(store.state).toBe('signedOut')
  })
})

describe('privacy request view', () => {
  const request: AdminPrivacyRequest = {
    id: 'r1',
    kind: 'erasure',
    status: 'open',
    handles: ['priv_one'],
    nicknames: ['Zyx'],
    twitchUserId: 'tw-77',
    createdAt: '2026-12-01T10:00:00Z',
    candidates: [
      {
        participantId: 'p-twitch',
        handle: 'priv_one',
        source: 'twitch',
        nickname: 'Zyx',
        erased: false,
        identityMatch: true,
        bids: 3,
      },
      {
        participantId: 'p-other-twitch',
        handle: 'priv_one',
        source: 'twitch',
        nickname: 'Zyx',
        erased: false,
        identityMatch: false,
        bids: 2,
      },
      {
        participantId: 'p-typed',
        handle: 'priv_one',
        source: 'manual',
        nickname: 'Zyx',
        erased: false,
        identityMatch: false,
        bids: 1,
      },
    ],
  }

  async function mountRequest(sessionAgeS: number) {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/privacy/r1')
    await router.isReady()
    const pinia = createPinia()
    setActivePinia(pinia)
    useAdminStore().$patch({ me: me(sessionAgeS), state: 'ready', loadedAt: Date.now() })
    const wrapper = mount(PrivacyView, {
      props: { id: 'r1' },
      attachTo: document.body.appendChild(document.createElement('div')),
      global: { plugins: [pinia, router] },
    })
    await flushPromises()
    return wrapper
  }

  it('erases the chosen participants with a reason', async () => {
    const { requests } = mockApi({
      'GET /admin/api/privacy-requests/r1': () => json(200, request),
      'POST /admin/api/privacy-requests/r1/execute': () => new Response(null, { status: 202 }),
    })
    const wrapper = await mountRequest(30)
    // The verified Twitch identity starts chosen; the typed name is the admin's call.
    expect(wrapper.get('[data-test="execute"]').text()).toContain('Erase 1 participant')
    await wrapper.get('[data-test="choose-p-typed"] input').setValue(true)
    await wrapper.get('[data-test="execute"]').trigger('click')
    await flushPromises()

    const confirm = document.querySelector<HTMLButtonElement>('[data-test="confirm"]')
    expect(confirm?.disabled).toBe(true) // no reason yet
    const reason = document.querySelector<HTMLTextAreaElement>(
      '[data-test="reason"] textarea, textarea',
    )
    expect(reason).not.toBeNull()
    reason!.value = 'verified by Twitch login'
    reason!.dispatchEvent(new Event('input'))
    await flushPromises()
    confirm!.click()
    await flushPromises()

    const post = requests.find((r) => r.method === 'POST')
    expect(post?.body).toEqual({
      participantIds: ['p-twitch', 'p-typed'],
      reason: 'verified by Twitch login',
    })
    expect(wrapper.text()).toContain('Erasure queued')
  })

  it('asks for a new login before an erasure with a stale session', async () => {
    const { requests } = mockApi({
      'GET /admin/api/privacy-requests/r1': () => json(200, request),
    })
    const wrapper = await mountRequest(900)
    await wrapper.get('[data-test="execute"]').trigger('click')
    await flushPromises()
    expect(assigned).toEqual([loginUrl('/privacy/r1')])
    expect(document.querySelector('[data-test="confirm"]')).toBeNull()
    expect(requests.every((r) => r.method === 'GET')).toBe(true)
  })

  it('locks scope on a completed access request re-download', async () => {
    const doneAccess: AdminPrivacyRequest = {
      ...request,
      kind: 'access',
      status: 'done',
      scope: ['p-twitch'],
    }
    mockApi({
      'GET /admin/api/privacy-requests/r1': () => json(200, doneAccess),
    })
    const wrapper = await mountRequest(30)
    expect(wrapper.get('[data-test="export"]').text()).toContain('(1)')
    const cb = wrapper.get('[data-test="choose-p-typed"] input').element as HTMLInputElement
    expect(cb.disabled).toBe(true)
    expect(wrapper.find('.request__lookup').exists()).toBe(false)
  })
})

describe('reports view', () => {
  async function mountReports() {
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/reports')
    await router.isReady()
    const pinia = createPinia()
    setActivePinia(pinia)
    useAdminStore().$patch({ me: me(30), state: 'ready', loadedAt: Date.now() })
    const wrapper = mount(ReportsView, {
      attachTo: document.body.appendChild(document.createElement('div')),
      global: { plugins: [pinia, router] },
    })
    await flushPromises()
    return wrapper
  }

  it('batches resolution above 200 reports and navigates every report in a group', async () => {
    const ids = Array.from({ length: 205 }, (_, i) => `rep-${i + 1}`)
    const group: AdminReportGroup = {
      key: 'k1',
      handle: 'alice',
      targetKind: 'page',
      count: ids.length,
      categories: { offensive: ids.length },
      firstAt: '2026-12-01T10:00:00Z',
      lastAt: '2026-12-01T11:00:00Z',
      reportIds: ids,
    }
    const makeReport = (id: string, reveal: boolean): AdminReport => ({
      id,
      handle: 'alice',
      targetKind: 'page',
      category: 'offensive',
      hasMessage: true,
      message: reveal ? `secret for ${id}` : undefined,
      locale: 'en',
      status: 'open',
      createdAt: '2026-12-01T10:00:00Z',
    })
    const { requests } = mockApi({
      'GET /admin/api/reports?status=open': () => json(200, { groups: [group] }),
      'GET /admin/api/reports/rep-1': () => json(200, makeReport('rep-1', false)),
      'GET /admin/api/reports/rep-2': () => json(200, makeReport('rep-2', false)),
      'GET /admin/api/reports/rep-2?reveal=1': () => json(200, makeReport('rep-2', true)),
      'POST /admin/api/reports/resolve': () => noContent(),
    })

    const wrapper = await mountReports()
    // Open View -> step to second report -> Reveal operates on rep-2.
    await wrapper
      .findAll('button')
      .find((b) => b.text() === 'View')!
      .trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-test="report-pager"]')?.textContent).toContain(
      'Report 1 of 205',
    )
    document.querySelector<HTMLButtonElement>('[data-test="report-next"]')!.click()
    await flushPromises()
    expect(document.querySelector('[data-test="report-pager"]')?.textContent).toContain(
      'Report 2 of 205',
    )
    const revealBtn = Array.from(document.querySelectorAll('button')).find((b) =>
      b.textContent?.includes('Reveal'),
    )!
    revealBtn.focus()
    revealBtn.click()
    await flushPromises()
    expect(document.body.textContent).toContain('secret for rep-2')
    // The Reveal button is gone; focus stays in the dialog, so Escape still closes it.
    expect(document.querySelector('[data-test="modal-close"]')).not.toBeNull()
    document.activeElement!.dispatchEvent(
      new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }),
    )
    await flushPromises()
    expect(document.querySelector('[data-test="report-pager"]')).toBeNull()

    // Resolve all 205 reports -> splits into 200 + 5 batches.
    await wrapper
      .findAll('button')
      .find((b) => b.text() === 'Resolve')!
      .trigger('click')
    await flushPromises()
    const nextButtons = Array.from(document.querySelectorAll('button')).filter(
      (b) => b.textContent?.trim() === 'Next' && !b.hasAttribute('data-test'),
    )
    nextButtons[nextButtons.length - 1]!.click()
    await flushPromises()
    const reason = document.querySelector<HTMLTextAreaElement>('textarea')!
    reason.value = 'mass spam'
    reason.dispatchEvent(new Event('input'))
    await flushPromises()
    document.querySelector<HTMLButtonElement>('[data-test="confirm"]')!.click()
    await flushPromises()

    const posts = requests.filter((r) => r.method === 'POST' && r.url.endsWith('/reports/resolve'))
    expect(posts).toHaveLength(2)
    expect((posts[0]!.body as { ids: string[] }).ids).toHaveLength(200)
    expect((posts[1]!.body as { ids: string[] }).ids).toHaveLength(5)
  })

  it('keeps the focus on Next at the last report', async () => {
    const report = (id: string): AdminReport => ({
      id,
      handle: 'alice',
      targetKind: 'page',
      category: 'offensive',
      hasMessage: false,
      locale: 'en',
      status: 'open',
      createdAt: '2026-12-01T10:00:00Z',
    })
    const group: AdminReportGroup = {
      key: 'k1',
      handle: 'alice',
      targetKind: 'page',
      count: 2,
      categories: { offensive: 2 },
      firstAt: '2026-12-01T10:00:00Z',
      lastAt: '2026-12-01T11:00:00Z',
      reportIds: ['rep-1', 'rep-2'],
    }
    const { requests } = mockApi({
      'GET /admin/api/reports?status=open': () => json(200, { groups: [group] }),
      'GET /admin/api/reports/rep-1': () => json(200, report('rep-1')),
      'GET /admin/api/reports/rep-2': () => json(200, report('rep-2')),
    })
    const wrapper = await mountReports()
    await wrapper
      .findAll('button')
      .find((b) => b.text() === 'View')!
      .trigger('click')
    await flushPromises()
    const next = document.querySelector<HTMLButtonElement>('[data-test="report-next"]')!
    next.focus()
    next.click()
    await flushPromises()
    // A disabled button would drop the focus to the page, where Escape closes nothing.
    expect(next.disabled).toBe(false)
    expect(next.getAttribute('aria-disabled')).toBe('true')
    expect(document.activeElement).toBe(next)
    const before = requests.length
    next.click()
    await flushPromises()
    expect(requests).toHaveLength(before)
  })
})

describe('user view', () => {
  const makeUser = (id: string, handle: string): AdminUser => ({
    id,
    handle,
    displayName: handle,
    role: 'user',
    createdAt: '2026-12-01T10:00:00Z',
    plan: { plan: 'free', source: 'default' },
    logins: [],
    sessions: { app: 1, admin: 0 },
    endedAuctions: 0,
    moderatorOf: [],
    moderators: [],
    integrations: [],
    overrides: [],
    reports: { open: 0, total: 0 },
  })

  it('explains a date it cannot read instead of asking for the reason', async () => {
    const { requests } = mockApi({
      'GET /admin/api/users/u-a': () => json(200, makeUser('u-a', 'alice')),
      'POST /admin/api/users/u-a/plan': () => noContent(),
    })
    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/users/u-a')
    const pinia = createPinia()
    setActivePinia(pinia)
    useAdminStore().$patch({ me: me(30), state: 'ready', loadedAt: Date.now() })
    const wrapper = mount(UserView, {
      props: { id: 'u-a' },
      attachTo: document.body.appendChild(document.createElement('div')),
      global: { plugins: [pinia, router] },
    })
    await flushPromises()
    const submit = async (ends: string) => {
      await wrapper.get('input[data-test="plan-ends"]').setValue(ends)
      await wrapper.get('.user__plan').trigger('submit')
      await flushPromises()
    }
    for (const bad of ['tomorrow', '5', '2026-02-31T10:00', '2026-13-01']) {
      await submit(bad)
      expect(wrapper.text()).toContain('Enter a date and time like 2026-12-31T23:59')
      expect(document.querySelector('[data-test="confirm"]')).toBeNull()
    }
    await submit('2027-01-31T23:59Z')
    expect(wrapper.text()).not.toContain('Enter a date and time')
    const reason = document.querySelector<HTMLTextAreaElement>('textarea[data-test="reason"]')!
    reason.value = 'gift'
    reason.dispatchEvent(new Event('input'))
    await flushPromises()
    document.querySelector<HTMLButtonElement>('[data-test="confirm"]')!.click()
    await flushPromises()
    expect(requests.find((r) => r.method === 'POST')?.body).toEqual({
      kind: 'grant',
      plan: 'pro',
      reason: 'gift',
      expiresAt: '2027-01-31T23:59:00.000Z',
    })
  })

  it('clears dialogs and ignores stale loads when switching user id', async () => {
    let resolveB!: (r: Response) => void
    const pendingB = new Promise<Response>((res) => {
      resolveB = res
    })
    mockApi({
      'GET /admin/api/users/u-a': () => json(200, makeUser('u-a', 'alice')),
      'GET /admin/api/users/u-b': () => pendingB,
    })

    const router = createRouter({ history: createMemoryHistory(), routes })
    await router.push('/users/u-a')
    await router.isReady()
    const pinia = createPinia()
    setActivePinia(pinia)
    useAdminStore().$patch({ me: me(30), state: 'ready', loadedAt: Date.now() })
    const wrapper = mount(UserView, {
      props: { id: 'u-a' },
      attachTo: document.body.appendChild(document.createElement('div')),
      global: { plugins: [pinia, router] },
    })
    await flushPromises()
    expect(wrapper.text()).toContain('@alice')

    // Open Block dialog on A, then switch route prop to B before B loads.
    await wrapper.find('.user__block').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-test="confirm"]')).not.toBeNull()

    await wrapper.setProps({ id: 'u-b' })
    await flushPromises()
    expect(wrapper.text()).not.toContain('@alice')
    expect(document.querySelector('[data-test="confirm"]')).toBeNull()

    resolveB(json(200, makeUser('u-b', 'bob')))
    await flushPromises()
    expect(wrapper.text()).toContain('@bob')
  })
})

describe('plan overrides', () => {
  it('tells an active override from an expired and a revoked one', () => {
    const now = Date.parse('2026-12-31T12:00:00Z')
    expect(overrideState({}, now)).toBe('active')
    expect(overrideState({ expiresAt: '2026-12-31T12:00:01Z' }, now)).toBe('active')
    expect(overrideState({ expiresAt: '2026-12-31T12:00:00Z' }, now)).toBe('expired')
    expect(overrideState({ revokedAt: '2026-12-30T12:00:00Z' }, now)).toContain('revoked')
  })
})

describe('admin entry', () => {
  it('imports only shared/ui and the generated DTOs from the app', () => {
    const sources = import.meta.glob(['../**/*.ts', '../**/*.vue', '!../__tests__/**'], {
      query: '?raw',
      import: 'default',
      eager: true,
    }) as Record<string, string>
    expect(Object.keys(sources).length).toBeGreaterThan(10)
    const allowed = ['@/shared/ui', '@/shared/api/generated/dto']
    const outside: string[] = []
    for (const [file, text] of Object.entries(sources)) {
      for (const match of text.matchAll(/from '([^']+)'/g)) {
        const spec = match[1] ?? ''
        if ((spec.startsWith('@/') || spec.startsWith('../../')) && !allowed.includes(spec)) {
          outside.push(`${file}: ${spec}`)
        }
      }
    }
    expect(outside).toEqual([])
  })
})
