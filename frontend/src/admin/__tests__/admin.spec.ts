import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createMemoryHistory, createRouter } from 'vue-router'

import { json, mockApi, noContent } from '@/__tests__/fetchMock'
import type { AdminMe, AdminPrivacyRequest } from '@/shared/api/generated/dto'

import { adminApi, isAdminApiError, loginUrl, navigation, query } from '../api'
import { routes } from '../router'
import { useAdminStore } from '../store'
import PrivacyView from '../views/PrivacyView.vue'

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
        bids: 3,
      },
      {
        participantId: 'p-typed',
        handle: 'priv_one',
        source: 'manual',
        nickname: 'Zyx',
        erased: false,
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
