import { afterEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { json, lastOf, mockApi, noContent, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import { defaultSettings } from '@/features/settings/store'
import { useToast } from '@/shared/ui'
import type { Me, PublicRedaction } from '@/shared/api/generated/dto'
import type { AuctionSummary } from '@/shared/api/contract'
import { bid, lot, meta, state } from '@/features/auction/__fixtures__/builders'
import HistoryListView from '../HistoryListView.vue'
import AuctionResultView from '../AuctionResultView.vue'

const me: Me = {
  user: { id: 'u-1', displayName: 'Carlic', role: 'user' },
  streamer: { handle: 'carlic_live' },
}

const ended = (id: string, hidden?: boolean): AuctionSummary => ({
  id,
  name: `Auction ${id}`,
  type: 'games',
  typeLabel: '',
  status: 'ended',
  createdAt: '2026-11-20T19:00:00Z',
  endedAt: '2026-11-20T21:00:00Z',
  lotCount: 1,
  bidCount: 1,
  total: 100,
  ...(hidden ? { hidden } : {}),
})

afterEach(() => {
  vi.unstubAllGlobals()
  useToast().clearAll()
})

function api(routes: Record<string, Handler>) {
  return mockApi({ 'GET /api/v1/settings': () => json(200, defaultSettings()), ...routes })
}

const hidden = (wrapper: VueWrapper) =>
  wrapper
    .findAll('[data-test="history-item"]')
    .map((row) => row.find('[data-test="history-hidden"]').exists())

/** What a row's "⋯" offers; `pick` chooses one of it. */
async function menu(wrapper: VueWrapper, row: number, pick?: string): Promise<string[]> {
  const more = wrapper.findAll('[data-test="history-more-actions"]')[row]
  await more?.trigger('click')
  const items = [...document.querySelectorAll<HTMLElement>('[data-test^="history-menu-"]')]
  if (pick) {
    items.find((item) => item.dataset.test === pick)?.click()
    await nextTick()
  } else await more?.trigger('click')
  return items.map((item) => item.dataset.test ?? '')
}

describe('/history: hide from the public page (M5-04)', () => {
  it('shows the state, changes it with PUT …/visibility and links to the public page', async () => {
    const { requests } = api({
      'GET /api/v1/auctions?status=ended&limit=20': () =>
        json(200, { items: [ended('a1'), ended('a2', true)] }),
      'PUT /api/v1/auctions/a1/visibility': () => noContent(),
    })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    expect(hidden(wrapper)).toEqual([false, true])
    // An auction that is on the public page can be opened there; a hidden one only shown again.
    expect(await menu(wrapper, 0)).toEqual(['history-menu-public', 'history-menu-hide'])
    expect(await menu(wrapper, 1)).toEqual(['history-menu-hide'])

    await menu(wrapper, 0, 'history-menu-hide')
    await flushPromises()
    expect(lastOf(requests)).toMatchObject({
      method: 'PUT',
      url: '/api/v1/auctions/a1/visibility',
      body: { hidden: true },
    })
    expect(hidden(wrapper)).toEqual([true, true])
  })

  it('takes the badge back when the change fails', async () => {
    api({
      'GET /api/v1/auctions?status=ended&limit=20': () => json(200, { items: [ended('a1')] }),
      'PUT /api/v1/auctions/a1/visibility': () => json(503, { code: 'unavailable', message: 'x' }),
    })
    const { wrapper } = await mountView(HistoryListView, '/history', { me })
    await flushPromises()
    await menu(wrapper, 0, 'history-menu-hide')
    expect(hidden(wrapper)).toEqual([true])
    await flushPromises()
    expect(hidden(wrapper)).toEqual([false])
    expect(lastOf(useToast().toasts)?.tone).toBe('danger')
  })
})

describe('/history/:id: hide a nickname publicly (M5-04)', () => {
  const result = () =>
    json(
      200,
      state({
        auction: meta({ id: 'a1', status: 'ended', endedAt: '2026-11-20T21:00:00Z' }),
        lots: [
          lot('l1', 1, 'A', [
            bid('b1', 100, { nickname: 'kira_m' }),
            bid('b2', 50, { nickname: 'viewer_one' }),
            // The streamer's own bid: never on the public page, so not offered (PD5-10).
            bid('b4', 20, { nickname: 'Carlic', staff: true }),
          ]),
          lot('l2', 2, 'B', [bid('b3', 30, { nickname: 'kira_m' })]),
        ],
      }),
    )

  it('links to the public page and hides or shows a nickname', async () => {
    const hiddenOne: PublicRedaction = {
      id: 'r1',
      kind: 'participant',
      participantId: 'p-viewer_one',
      nickname: 'viewer_one',
      byAdmin: false,
      createdAt: '2026-11-21T00:00:00Z',
    }
    const { requests } = api({
      'GET /api/v1/auctions/a1': result,
      'GET /api/v1/public-redactions': () => json(200, { items: [hiddenOne] }),
      'POST /api/v1/public-redactions': () =>
        json(201, { ...hiddenOne, id: 'r2', participantId: 'p-kira_m', nickname: 'kira_m' }),
      'DELETE /api/v1/public-redactions/r1': () => noContent(),
    })
    const { wrapper } = await mountView(AuctionResultView, '/history/a1', {
      me,
      props: { id: 'a1' },
    })
    await flushPromises()
    expect(wrapper.get('[data-test="result-public-link"]').attributes('href')).toBe(
      '/@carlic_live/auctions/a1',
    )
    // Nothing is fetched until the section is opened.
    expect(requests.some((r) => r.url === '/api/v1/public-redactions')).toBe(false)
    const details = wrapper.get('[data-test="public-nicknames"]')
    expect(details.text()).toContain('(2 people)')
    ;(details.element as HTMLDetailsElement).open = true
    await details.trigger('toggle')
    await flushPromises()

    const rows = wrapper.findAll('[data-test="public-nickname"]')
    expect(rows.map((r) => r.get('.nicknames__name').text())).toEqual(['kira_m', 'viewer_one'])
    await rows[0]?.get('[data-test="nickname-hide"]').trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'POST')).toMatchObject({
      url: '/api/v1/public-redactions',
      body: { participantId: 'p-kira_m' },
    })
    expect(
      wrapper
        .findAll('[data-test="public-nickname"]')[0]
        ?.find('[data-test="nickname-show"]')
        .exists(),
    ).toBe(true)

    await wrapper
      .findAll('[data-test="public-nickname"]')[1]
      ?.get('[data-test="nickname-show"]')
      .trigger('click')
    await flushPromises()
    expect(requests.find((r) => r.method === 'DELETE')?.url).toBe('/api/v1/public-redactions/r1')
    expect(
      wrapper
        .findAll('[data-test="public-nickname"]')[1]
        ?.find('[data-test="nickname-hide"]')
        .exists(),
    ).toBe(true)
  })
})
