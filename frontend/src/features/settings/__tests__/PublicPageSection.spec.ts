import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, lastOf, mockApi, noContent } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { useToast } from '@/shared/ui'
import type { Me, PublicRedaction, PublicSettings } from '@/shared/api/generated/dto'
import PublicPageSection from '../components/PublicPageSection.vue'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

const defaults = (overrides: Partial<PublicSettings> = {}): PublicSettings => ({
  version: 0,
  private: false,
  showNicknames: false,
  showLiveTotals: true,
  showHistoryTotals: false,
  profanityFilter: true,
  ...overrides,
})

const redactions: PublicRedaction[] = [
  {
    id: 'r1',
    kind: 'participant',
    participantId: 'p1',
    nickname: 'kira_m',
    byAdmin: false,
    createdAt: '2026-11-01T00:00:00Z',
  },
  {
    id: 'r2',
    kind: 'participant',
    participantId: 'p2',
    nickname: 'troll',
    byAdmin: true,
    createdAt: '2026-11-01T00:00:00Z',
  },
  {
    id: 'r3',
    kind: 'lot',
    auctionId: 'a1',
    auctionName: 'Friday',
    lotName: 'Bad name',
    byAdmin: true,
    createdAt: '2026-11-01T00:00:00Z',
  },
]

afterEach(() => {
  vi.unstubAllGlobals()
  useToast().clearAll()
})

function switchOf(wrapper: Awaited<ReturnType<typeof mountView>>['wrapper'], key: string) {
  return wrapper.get(`[data-test="public-${key}"] [role="switch"]`)
}

describe('Settings → Public page (M5-04)', () => {
  it('shows the switches with their defaults and a link to the public page', async () => {
    mockApi({
      'GET /api/v1/public-settings': () => json(200, defaults()),
      'GET /api/v1/public-redactions': () => json(200, { items: [] }),
    })
    const { wrapper } = await mountView(PublicPageSection, '/settings', { me })
    await flushPromises()
    expect(switchOf(wrapper, 'private').attributes('aria-checked')).toBe('false')
    expect(switchOf(wrapper, 'showNicknames').attributes('aria-checked')).toBe('false')
    expect(switchOf(wrapper, 'showLiveTotals').attributes('aria-checked')).toBe('true')
    expect(switchOf(wrapper, 'showHistoryTotals').attributes('aria-checked')).toBe('false')
    expect(switchOf(wrapper, 'profanityFilter').attributes('aria-checked')).toBe('true')
    expect(wrapper.get('[data-test="public-page-open"]').attributes('href')).toBe('/@carlic_live')
    expect(wrapper.text()).toContain('Nothing is hidden.')
  })

  it('saves one switch with the version read', async () => {
    const { requests } = mockApi({
      'GET /api/v1/public-settings': () => json(200, defaults({ version: 3 })),
      'GET /api/v1/public-redactions': () => json(200, { items: [] }),
      'PUT /api/v1/public-settings': (request) =>
        json(200, { ...(request.body as PublicSettings), version: 4 }),
    })
    const { wrapper } = await mountView(PublicPageSection, '/settings', { me })
    await flushPromises()
    await switchOf(wrapper, 'showNicknames').trigger('click')
    await flushPromises()
    expect(lastOf(requests)?.body).toEqual(defaults({ version: 3, showNicknames: true }))
    expect(switchOf(wrapper, 'showNicknames').attributes('aria-checked')).toBe('true')
    expect(lastOf(useToast().toasts)?.message).toBe('Public page updated.')
  })

  it('on a version conflict shows what is stored now', async () => {
    let gets = 0
    mockApi({
      'GET /api/v1/public-settings': () => {
        gets += 1
        return json(
          200,
          gets === 1 ? defaults({ version: 1 }) : defaults({ version: 2, private: true }),
        )
      },
      'GET /api/v1/public-redactions': () => json(200, { items: [] }),
      'PUT /api/v1/public-settings': () => json(409, { code: 'conflict', message: 'x', seq: 2 }),
    })
    const { wrapper } = await mountView(PublicPageSection, '/settings', { me })
    await flushPromises()
    await switchOf(wrapper, 'showNicknames').trigger('click')
    await flushPromises()
    expect(switchOf(wrapper, 'showNicknames').attributes('aria-checked')).toBe('false')
    expect(switchOf(wrapper, 'private').attributes('aria-checked')).toBe('true')
    expect(lastOf(useToast().toasts)?.tone).toBe('danger')
  })

  it('lists hidden nicknames; the streamer can show their own again, not an admin’s', async () => {
    const { requests } = mockApi({
      'GET /api/v1/public-settings': () => json(200, defaults()),
      'GET /api/v1/public-redactions': () => json(200, { items: redactions }),
      'DELETE /api/v1/public-redactions/r1': () => noContent(),
    })
    const { wrapper } = await mountView(PublicPageSection, '/settings', { me })
    await flushPromises()
    const list = wrapper.get('[data-test="public-hidden"]')
    expect(list.text()).toContain('kira_m')
    expect(list.text()).toContain('troll')
    expect(list.text()).toContain('Bad name in Friday')
    expect(list.findAll('button')).toHaveLength(1)
    await wrapper.get('[data-test="unhide-r1"]').trigger('click')
    await flushPromises()
    expect(lastOf(requests)?.method).toBe('DELETE')
    expect(wrapper.get('[data-test="public-hidden"]').text()).not.toContain('kira_m')
  })

  it('offers a retry when the settings cannot be loaded', async () => {
    mockApi({})
    const { wrapper } = await mountView(PublicPageSection, '/settings', { me })
    await flushPromises()
    expect(wrapper.find('[data-test="public-page-retry"]').exists()).toBe(true)
  })
})
