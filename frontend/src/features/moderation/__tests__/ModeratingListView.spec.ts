import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import { moderating } from '../__fixtures__/moderating'
import ModeratingListView from '../ModeratingListView.vue'

/** M4-08: `/mod` lists the streamers the user moderates (`GET /moderating`). */

const noHandle: Me = { user: { id: 'u-bob', displayName: 'Bob', role: 'user' }, streamer: null }
const streamer: Me = { ...noHandle, streamer: { handle: 'bob' } }
const mounted: VueWrapper[] = []

async function open(me: Me, respond: () => Response) {
  const api = mockApi({ 'GET /api/v1/moderating': respond })
  const view = await mountView(ModeratingListView, '/mod', { me })
  mounted.push(view.wrapper)
  await flushPromises()
  return { ...view, api }
}

beforeEach(() => {
  setRealtimeClient(createFakeRealtime())
})

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
  setRealtimeClient(undefined)
  vi.unstubAllGlobals()
})

describe('ModeratingListView', () => {
  it('lists each streamer with role and live auction, linking to their moderator view', async () => {
    const { wrapper } = await open(noHandle, () =>
      json(200, {
        items: [
          moderating({
            preset: 'moderator',
            liveAuction: {
              id: 'auc-1',
              name: 'Friday games night',
              type: 'games',
              typeLabel: '',
              status: 'live',
              createdAt: '2026-12-09T18:00:00Z',
            },
          }),
          moderating({ streamerId: 'u-carl', streamerHandle: 'carl', streamerName: 'Carl' }),
        ],
      }),
    )
    const alice = wrapper.get('[data-test="mod-item-alice"]')
    expect(alice.attributes('href')).toBe('/mod/alice')
    expect(alice.text()).toContain('Alice')
    expect(alice.text()).toContain('@alice')
    expect(alice.text()).toContain('Moderator')
    expect(alice.text()).toContain('Friday games night')
    expect(alice.find('[data-test="mod-item-live"]').exists()).toBe(true)
    const carl = wrapper.get('[data-test="mod-item-carl"]')
    expect(carl.text()).toContain('No live auction')
    expect(carl.text()).toContain('Helper')
    // No handle: slim header only, no streamer navigation rail.
    expect(wrapper.find('nav.shell__rail').exists()).toBe(false)
    expect(wrapper.find('a[href="/"]').exists()).toBe(false)
  })

  it('an empty list offers to start one’s own auctions, or the own board for a streamer', async () => {
    const first = await open(noHandle, () => json(200, { items: [] }))
    const empty = first.wrapper.get('[data-test="mod-list-empty"]')
    expect(empty.text()).toContain('You don’t moderate anyone yet')
    expect(empty.get('a').attributes('href')).toBe('/onboarding/handle')

    const second = await open(streamer, () => json(200, { items: [] }))
    expect(second.wrapper.get('[data-test="mod-list-empty"] a').attributes('href')).toBe('/')
    // Streamers see the main navigation rail on /mod with the Moderating destination active.
    const rail = second.wrapper.get('nav.shell__rail')
    expect(rail.find('a[href="/"]').exists()).toBe(true)
    expect(rail.get('a[href="/mod"]').attributes('aria-current')).toBe('page')
    expect(second.wrapper.findAll('main')).toHaveLength(1)
  })

  it('a failed load shows an error with a retry', async () => {
    let up = false
    const { wrapper, api } = await open(noHandle, () =>
      up
        ? json(200, { items: [moderating()] })
        : json(503, { code: 'unavailable', message: 'down' }),
    )
    expect(wrapper.find('[data-test="mod-list-error"]').exists()).toBe(true)
    up = true
    await wrapper.get('[data-test="mod-list-error"] button').trigger('click')
    await flushPromises()
    expect(api.requests).toHaveLength(2)
    expect(wrapper.find('[data-test="mod-item-alice"]').exists()).toBe(true)
  })
})
