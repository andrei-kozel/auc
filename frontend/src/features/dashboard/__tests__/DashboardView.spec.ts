import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, lastOf, type RecordedRequest } from '@/__tests__/fetchMock'
import DashboardView from '../DashboardView.vue'
import {
  dashboardLots,
  dashboardSummary,
  dashboardViewers,
  dashboardWinners,
  viewerSearch,
  viewerStat,
} from '../__fixtures__/dashboard'
import { mockByPath, mountDashboard, split } from './dashboardHarness'

const base = '/api/v1/dashboard'

function handlers(overrides: Record<string, (r: RecordedRequest) => Response> = {}) {
  return {
    [`GET ${base}/summary`]: () => json(200, dashboardSummary()),
    [`GET ${base}/viewers`]: () => json(200, dashboardViewers()),
    [`GET ${base}/lots`]: (r: RecordedRequest) =>
      json(200, dashboardLots(split(r.url).query.lotType)),
    [`GET ${base}/winners`]: () => json(200, dashboardWinners()),
    ...overrides,
  }
}

function last(requests: RecordedRequest[], path: string) {
  const found = requests.filter((r) => split(r.url).path === `${base}/${path}`)
  const request = lastOf(found)
  return request ? split(request.url).query : undefined
}

const localMidnight = (y: number, m: number, d: number) => new Date(y, m - 1, d).toISOString()

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(2026, 11, 9, 15, 0))
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

async function open(overrides: Record<string, (r: RecordedRequest) => Response> = {}) {
  const api = mockByPath(handlers(overrides))
  const mounted = await mountDashboard(DashboardView, '/dashboard')
  await flushPromises()
  return { ...mounted, requests: api.requests }
}

describe('DashboardView (/dashboard, M5-05)', () => {
  it('loads the last 90 days in the browser zone and shows every widget', async () => {
    const { wrapper, requests } = await open()
    const zone = Intl.DateTimeFormat().resolvedOptions().timeZone
    expect(last(requests, 'summary')).toEqual({
      from: localMidnight(2026, 9, 11),
      to: localMidnight(2026, 12, 10),
      tz: zone,
      bucket: 'week',
    })
    expect(last(requests, 'viewers')).toEqual({
      from: localMidnight(2026, 9, 11),
      to: localMidnight(2026, 12, 10),
      sort: 'amount',
    })
    expect(last(requests, 'lots')).toMatchObject({ lotType: 'games', sort: 'auctions' })
    expect(last(requests, 'winners')).not.toHaveProperty('cursor')
    expect(requests.every((r) => !r.url.includes('streamer='))).toBe(true)

    expect(wrapper.get('h1').text()).toBe('Dashboard')
    expect(wrapper.get('[data-test="dashboard-period"]').text()).toBe('Sep 11, 2026 – Dec 9, 2026')
    expect(wrapper.get('[data-test="kpi-auctions"]').text()).toBe('9')
    expect(wrapper.get('[data-test="kpi-points"]').text()).toBe('124,000')
    expect(wrapper.get('[data-test="kpi-viewers"]').text()).toBe('2,410')
    expect(wrapper.get('[data-test="kpi-money"]').text()).toBe('€3,180.00')
    expect(wrapper.get('[data-test="kpi-split"]').text()).toContain('Channel points')
    const bars = wrapper.findAll('[data-test="chart-bar"]')
    expect(bars).toHaveLength(3)
    expect(bars[0]?.text()).toContain('4 auctions')
    expect(wrapper.get('[data-test="activity-busiest"]').text()).toBe('Busiest day: Friday')
    expect(wrapper.findAll('[data-test="viewer-row"]')).toHaveLength(3)
    expect(wrapper.get('[data-test="viewer-link"]').attributes('href')).toBe(
      '/dashboard/viewers/p-viewer_one',
    )
    expect(wrapper.findAll('[data-test="lot-row"]')).toHaveLength(2)
    const winner = wrapper.findAll('[data-test="winner-row"]')[0]!
    expect(winner.text()).toContain('Disco Elysium')
    expect(winner.text()).toContain('Chance 31.25%')
    expect(winner.get('a').attributes('href')).toBe('/history/a-1')
  })

  it('filters by type and period; a custom range is checked before it is sent', async () => {
    const { wrapper, requests } = await open()
    await wrapper.get('[data-test="dashboard-type-games"] button').trigger('click')
    await flushPromises()
    expect(last(requests, 'summary')?.type).toBe('games')
    expect(last(requests, 'winners')?.type).toBe('games')
    // Lots are filtered by lot type, never by auction type.
    expect(last(requests, 'lots')).not.toHaveProperty('type')

    const preset = wrapper.get('[data-test="dashboard-preset"]')
    await preset
      .findAll('button')
      .find((b) => b.text() === 'This year')!
      .trigger('click')
    await flushPromises()
    expect(last(requests, 'summary')?.from).toBe(localMidnight(2026, 1, 1))

    await preset
      .findAll('button')
      .find((b) => b.text() === 'Custom')!
      .trigger('click')
    await flushPromises()
    const count = requests.length
    await wrapper.get('[data-test="dashboard-from"] input').setValue('2026-12-01')
    await wrapper.get('[data-test="dashboard-to"] input').setValue('2026-11-01')
    await wrapper.get('[data-test="dashboard-apply"]').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('“To” is before “From”.')
    expect(requests).toHaveLength(count)

    await wrapper.get('[data-test="dashboard-from"] input').setValue('2025-01-01')
    await wrapper.get('[data-test="dashboard-to"] input').setValue('2026-11-01')
    await wrapper.get('[data-test="dashboard-apply"]').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toContain('Choose at most 366 days.')
    expect(requests).toHaveLength(count)

    await wrapper.get('[data-test="dashboard-from"] input').setValue('2026-11-01')
    await wrapper.get('[data-test="dashboard-to"] input').setValue('2026-11-30')
    await wrapper.get('[data-test="dashboard-apply"]').trigger('submit')
    await flushPromises()
    expect(last(requests, 'summary')).toMatchObject({
      from: localMidnight(2026, 11, 1),
      to: localMidnight(2026, 12, 1),
    })
  })

  it('groups by month and sorts viewers on request', async () => {
    const { wrapper, requests } = await open()
    await wrapper
      .get('[data-test="dashboard-chart"]')
      .findAll('button')
      .find((b) => b.text() === 'Month')!
      .trigger('click')
    await flushPromises()
    expect(last(requests, 'summary')?.bucket).toBe('month')
    expect(wrapper.get('[data-test="dashboard-chart"] h2').text()).toBe('Auctions per month')

    await wrapper.get('[data-test="viewers-sort"]').setValue('wins')
    await flushPromises()
    expect(last(requests, 'viewers')?.sort).toBe('wins')
  })

  it('names the custom type of a winner, never its id', async () => {
    const [winner] = dashboardWinners().items
    const { wrapper } = await open({
      [`GET ${base}/winners`]: () =>
        json(200, {
          items: [
            { ...winner!, type: 'type-4', typeLabel: 'Board games' },
            { ...winner!, auctionId: 'a-9', type: 'type-5' },
          ],
        }),
    })
    const types = wrapper.findAll('[data-test="winner-type"]').map((chip) => chip.text())
    expect(types).toEqual(['Board games', 'Other'])
  })

  it('pages the winners with the cursor', async () => {
    const { wrapper, requests } = await open({
      [`GET ${base}/winners`]: (r) =>
        split(r.url).query.cursor
          ? json(
              200,
              dashboardWinners({ items: [{ ...dashboardWinners().items[1]!, auctionId: 'a-3' }] }),
            )
          : json(200, dashboardWinners({ nextCursor: 'c2' })),
    })
    await wrapper.get('[data-test="winners-more"]').trigger('click')
    await flushPromises()
    expect(last(requests, 'winners')?.cursor).toBe('c2')
    expect(wrapper.findAll('[data-test="winner-row"]')).toHaveLength(3)
    expect(wrapper.find('[data-test="winners-more"]').exists()).toBe(false)
  })

  it('shows ten rows of a long list and more on request (UX-24)', async () => {
    const [lot] = dashboardLots().items
    const items = Array.from({ length: 35 }, (_, i) => ({ ...lot!, key: `k${i}`, name: `L${i}` }))
    const [winner] = dashboardWinners().items
    const winners = Array.from({ length: 12 }, (_, i) => ({ ...winner!, auctionId: `w${i}` }))
    const { wrapper, requests } = await open({
      [`GET ${base}/lots`]: () => json(200, { items }),
      [`GET ${base}/winners`]: () => json(200, { items: winners }),
    })
    const rows = (name: string) => wrapper.findAll(`[data-test="${name}"]`)
    expect(rows('lot-row')).toHaveLength(10)
    const focus = vi.spyOn(HTMLElement.prototype, 'focus')
    await wrapper.get('[data-test="lots-more"]').trigger('click')
    expect(rows('lot-row')).toHaveLength(30)
    await flushPromises()
    // The first new row takes the focus: the button may be gone.
    expect(focus.mock.contexts.slice(-1)[0]).toBe(rows('lot-row')[10]!.element)
    await wrapper.get('[data-test="lots-more"]').trigger('click')
    expect(rows('lot-row')).toHaveLength(35)
    expect(wrapper.find('[data-test="lots-more"]').exists()).toBe(false)

    // Winners that are here already do not need a request.
    const count = requests.length
    expect(rows('winner-row')).toHaveLength(10)
    await wrapper.get('[data-test="winners-more"]').trigger('click')
    expect(rows('winner-row')).toHaveLength(12)
    expect(wrapper.find('[data-test="winners-more"]').exists()).toBe(false)
    expect(requests).toHaveLength(count)

    // Another sort starts over.
    await wrapper.get('[data-test="lots-sort"]').setValue('wins')
    await flushPromises()
    expect(rows('lot-row')).toHaveLength(10)
  })

  it('explains a plan without the dashboard instead of the widgets', async () => {
    const plan = () => json(403, { code: 'plan_required', message: 'x' })
    const { wrapper } = await open({
      [`GET ${base}/summary`]: plan,
      [`GET ${base}/viewers`]: plan,
      [`GET ${base}/lots`]: plan,
      [`GET ${base}/winners`]: plan,
    })
    expect(wrapper.get('[data-test="dashboard-plan"]').text()).toContain(
      'The dashboard is part of Pro',
    )
    expect(wrapper.find('[data-test="dashboard-viewers"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="viewer-search"]').exists()).toBe(false)
  })

  it('a failed part offers its own retry', async () => {
    let fail = true
    const { wrapper } = await open({
      [`GET ${base}/viewers`]: () =>
        fail ? json(503, { code: 'unavailable', message: 'x' }) : json(200, dashboardViewers()),
    })
    const viewers = wrapper.get('[data-test="dashboard-viewers"]')
    expect(viewers.text()).toContain('Couldn’t load this part.')
    expect(wrapper.find('[data-test="dashboard-kpis"]').exists()).toBe(true)
    fail = false
    await viewers
      .findAll('button')
      .find((b) => b.text() === 'Try again')!
      .trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-test="viewer-row"]')).toHaveLength(3)
  })

  it('finds a viewer by nickname prefix', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setTimeout', 'clearTimeout'] })
    vi.setSystemTime(new Date(2026, 11, 9, 15, 0))
    const { wrapper, requests } = await open({
      [`GET ${base}/viewers/search`]: (r) =>
        split(r.url).query.q === 'zzz' ? json(200, { items: [] }) : json(200, viewerSearch()),
    })
    const input = wrapper.get('[data-test="viewer-search"] input')
    await input.setValue('ki')
    await input.setValue('kir')
    await vi.advanceTimersByTimeAsync(250)
    await flushPromises()
    const searches = requests.filter((r) => split(r.url).path === `${base}/viewers/search`)
    expect(searches.map((r) => split(r.url).query.q)).toEqual(['kir'])
    const results = wrapper.findAll('[data-test="search-result"]')
    expect(results.map((r) => r.attributes('href'))).toEqual([
      '/dashboard/viewers/p-kira_m',
      '/dashboard/viewers/p-kirill',
    ])
    await input.setValue('zzz')
    await vi.advanceTimersByTimeAsync(250)
    await flushPromises()
    expect(wrapper.get('[data-test="search-none"]').text()).toContain('“zzz”')
  })

  it('reads in Russian', async () => {
    mockByPath(handlers())
    const { wrapper } = await mountDashboard(DashboardView, '/dashboard', {}, { locale: 'ru' })
    await flushPromises()
    const bars = wrapper.findAll('[data-test="chart-bar"]')
    expect(bars[0]?.text()).toContain('4 аукциона')
    expect(bars[2]?.text()).toContain('5 аукционов')
    expect(wrapper.get('[data-test="activity-busiest"]').text()).toBe(
      'Самый активный день: пятница',
    )
  })
})

describe('DashboardView for a moderator (/mod/:handle/dashboard)', () => {
  async function openModerator(overrides: Record<string, (r: RecordedRequest) => Response> = {}) {
    const api = mockByPath({
      'GET /api/v1/moderating': () =>
        json(200, {
          items: [
            {
              streamerId: 'u-alice',
              streamerHandle: 'alice',
              streamerName: 'Alice',
              preset: 'moderator',
              permissions: ['viewAmounts'],
              liveAuction: null,
              display: { hideAmounts: false, showChances: true, pinning: true },
            },
          ],
        }),
      ...handlers({
        [`GET ${base}/viewers`]: () =>
          json(200, dashboardViewers([viewerStat('viewer_one', { participantId: undefined })])),
        ...overrides,
      }),
    })
    const mounted = await mountDashboard(
      DashboardView,
      '/mod/alice/dashboard',
      { handle: 'alice' },
      { me: { user: { id: 'u-2', displayName: 'Mod', role: 'user' }, streamer: null } },
    )
    await flushPromises()
    return { ...mounted, requests: api.requests }
  }

  it('asks for the streamer’s figures, without profiles, search or History links', async () => {
    const { wrapper, requests } = await openModerator()
    const dashboard = requests.filter((r) => r.url.startsWith(base))
    expect(dashboard.length).toBe(4)
    expect(dashboard.every((r) => split(r.url).query.streamer === 'alice')).toBe(true)
    expect(wrapper.get('[data-test="mod-tab-dashboard"]').attributes('aria-current')).toBe('page')
    expect(wrapper.text()).toContain('How Alice’s auctions went.')
    expect(wrapper.find('[data-test="viewer-search"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="viewer-link"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="viewer-name"]').text()).toBe('viewer_one')
    expect(wrapper.get('[data-test="winner-row"]').find('a').exists()).toBe(false)
  })

  it('says so when the moderator may not see amounts', async () => {
    const { wrapper } = await openModerator({
      [`GET ${base}/summary`]: () => json(403, { code: 'forbidden', message: 'x' }),
    })
    expect(wrapper.get('[data-test="dashboard-forbidden"]').text()).toContain(
      'Only moderators who may see amounts can open Alice’s dashboard.',
    )
  })
})
