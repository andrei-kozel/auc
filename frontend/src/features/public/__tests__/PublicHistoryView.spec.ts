import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { deferred, json, lastOf, mockApi } from '@/__tests__/fetchMock'
import PublicHistoryView from '../PublicHistoryView.vue'
import {
  publicAuction,
  publicAuctionList,
  publicLive,
  publicParticipants,
  publicPopularLots,
  publicStreamer,
} from '../__fixtures__/public'
import { mountPublic } from './publicHarness'

const base = '/api/public/s/carlic_live'

const mounted: { unmount(): void }[] = []

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
  vi.unstubAllGlobals()
  document.head.querySelectorAll('meta[name="robots"]').forEach((m) => m.remove())
})

async function open(routes: Parameters<typeof mockApi>[0], locale: 'en' | 'ru' = 'en') {
  const api = mockApi({
    [`GET ${base}`]: () => json(200, publicStreamer()),
    [`GET ${base}/auctions`]: () => json(200, publicAuctionList()),
    ...routes,
  })
  const page = await mountPublic(
    PublicHistoryView,
    '/@carlic_live',
    { handle: 'carlic_live' },
    { locale },
  )
  mounted.push(page.wrapper)
  await flushPromises()
  return { ...api, ...page }
}

describe('PublicHistoryView (/@handle)', () => {
  it('shows the streamer and the ended auctions, and calls only /api/public without cookies', async () => {
    const { wrapper, requests } = await open({})
    expect(wrapper.get('[data-test="public-name"]').text()).toBe('Carlic')
    const cards = wrapper.findAll('[data-test="public-auction"]')
    expect(cards).toHaveLength(3)
    expect(cards[0]?.text()).toContain('Friday games night')
    expect(cards[0]?.text()).toContain('Disco Elysium')
    expect(cards[0]?.text()).toContain('Picked by the wheel')
    expect(cards[0]?.text()).toContain('2 h 10 min')
    expect(cards[0]?.text()).toContain('127 people took part')
    expect(cards[0]?.text()).toContain('42 lots')
    expect(cards[1]?.text()).toContain('Top bid')
    expect(cards[2]?.text()).toContain('Board games')
    expect(cards[2]?.text()).toContain('No winner')
    // No amounts anywhere, and no chance without history totals.
    expect(wrapper.find('[data-test="public-chance"]').exists()).toBe(false)
    expect(requests.every((r) => r.url.startsWith('/api/public/'))).toBe(true)
    expect(requests.every((r) => r.credentials === 'omit')).toBe(true)
    expect(document.title).toBe('@carlic_live · auc')
  })

  it('links each auction to its public detail', async () => {
    const { wrapper } = await open({})
    const link = wrapper.get('[data-test="public-auction"] a')
    expect(link.attributes('href')).toBe('/@carlic_live/auctions/a-1')
    expect(wrapper.get('[data-test="public-live-link"]').attributes('href')).toBe(
      '/@carlic_live/live',
    )
  })

  it('shows the chance when the streamer shows history totals', async () => {
    const { wrapper } = await open({
      [`GET ${base}/auctions`]: () =>
        json(200, {
          items: [
            publicAuction({
              winner: { lotNumber: 3, name: 'Disco Elysium', method: 'wheel', chanceBp: 3125 },
            }),
          ],
        }),
    })
    expect(wrapper.get('[data-test="public-chance"]').text()).toBe('Chance 31.25%')
  })

  it.each([
    ['en', 'Dates in UTC'],
    ['ru', 'Даты по UTC'],
  ] as const)(
    'says once, of both date fields, that their days are UTC (%s)',
    async (locale, text) => {
      const { wrapper } = await open({}, locale)
      const note = wrapper.get('[data-test="filter-utc"]')
      expect(note.text()).toBe(text)
      const group = wrapper.get(`[role="group"][aria-labelledby="${note.attributes('id')}"]`)
      expect(group.findAll('input[type="date"]')).toHaveLength(2)
      expect(wrapper.text().split(text)).toHaveLength(2)
    },
  )

  it('names what is searched for in labels that remove it', async () => {
    const { wrapper, requests } = await open({
      [`GET ${base}/auctions?from=2026-11-01`]: () => json(200, { items: [publicAuction()] }),
      [`GET ${base}/auctions?from=2026-11-01&nickname=Kira`]: () => json(200, { items: [] }),
      [`GET ${base}/auctions?nickname=Kira`]: () => json(200, { items: [publicAuction()] }),
    })
    expect(wrapper.find('[data-test="filter-active"]').exists()).toBe(false)
    await wrapper.get('input[data-test="filter-from"]').setValue('2026-11-01')
    await wrapper.get('input[data-test="filter-nickname"]').setValue('Kira')
    await wrapper.get('form[role="search"]').trigger('submit')
    await flushPromises()
    expect(wrapper.get('[data-test="active-dates"]').text()).toBe('From Nov 1, 2026')
    expect(wrapper.get('[data-test="active-nickname"]').text()).toBe('Kira')

    await wrapper.get('[aria-label="Remove the filter From Nov 1, 2026"]').trigger('click')
    await flushPromises()
    expect(lastOf(requests)?.url).toBe(`${base}/auctions?nickname=Kira`)
    expect(wrapper.find('[data-test="active-dates"]').exists()).toBe(false)
    expect(wrapper.get('p[role="status"]').text()).toBe('Auctions shown: 1')
  })

  describe('the link to the live page (PG-13)', () => {
    const live = `GET ${base}/live`
    const isRed = (wrapper: Awaited<ReturnType<typeof open>>['wrapper']) =>
      wrapper.get('[data-test="public-live-link"]').classes('hero__live--on')
    const asked = (requests: { url: string }[]) =>
      requests.filter((r) => r.url === `${base}/live`).length

    it('is red only while an auction runs; asked once, after the auctions', async () => {
      const answer = deferred<Response>()
      const { wrapper, requests } = await open({ [live]: () => answer.promise })
      expect(wrapper.findAll('[data-test="public-auction"]')).toHaveLength(3)
      expect(lastOf(requests)?.url).toBe(`${base}/live`)
      expect(isRed(wrapper)).toBe(false)
      answer.resolve(json(200, publicLive()))
      await flushPromises()
      expect(isRed(wrapper)).toBe(true)
      expect(asked(requests)).toBe(1)
    })

    it.each([
      ['no auction', () => json(200, publicLive({ state: 'none', auction: undefined }))],
      ['an error', () => json(503, { code: 'unavailable', message: 'x' })],
    ])('stays quiet with %s', async (_name, answer) => {
      const { wrapper, requests } = await open({ [live]: answer })
      expect(asked(requests)).toBe(1)
      expect(isRed(wrapper)).toBe(false)
    })

    it('asks again when the tab is shown after a minute, not sooner', async () => {
      let state = 'none'
      const { wrapper, requests } = await open({ [live]: () => json(200, publicLive({ state })) })
      state = 'live'
      const now = Date.now()
      const clock = vi.spyOn(Date, 'now').mockReturnValue(now + 30_000)
      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
      expect(asked(requests)).toBe(1)
      clock.mockReturnValue(now + 61_000)
      document.dispatchEvent(new Event('visibilitychange'))
      await flushPromises()
      expect(asked(requests)).toBe(2)
      expect(isRed(wrapper)).toBe(true)
      clock.mockRestore()
    })

    it('is not asked for a private page', async () => {
      const { requests } = await open({
        [`GET ${base}`]: () => json(200, publicStreamer({ private: true })),
      })
      expect(asked(requests)).toBe(0)
    })
  })

  it('filters by type and dates with canonical URLs, and validates the range', async () => {
    const { wrapper, requests } = await open({
      [`GET ${base}/auctions?type=movies`]: () => json(200, { items: [] }),
      [`GET ${base}/auctions?type=movies&from=2026-11-01`]: () => json(200, { items: [] }),
      [`GET ${base}/auctions?type=movies&from=2026-11-01&to=2026-11-30`]: () =>
        json(200, { items: [publicAuction()] }),
    })
    await wrapper.get('[data-test="type-movies"] button').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="auctions-empty"]').text()).toContain(
      'No auctions match these filters',
    )
    await wrapper.get('input[data-test="filter-from"]').setValue('2026-11-01')
    await flushPromises()
    await wrapper.get('input[data-test="filter-to"]').setValue('2026-11-30')
    await flushPromises()
    expect(wrapper.findAll('[data-test="public-auction"]')).toHaveLength(1)
    expect(requests.map((r) => r.url).slice(-3)).toEqual([
      `${base}/auctions?type=movies`,
      `${base}/auctions?type=movies&from=2026-11-01`,
      `${base}/auctions?type=movies&from=2026-11-01&to=2026-11-30`,
    ])

    const before = requests.length
    await wrapper.get('input[data-test="filter-to"]').setValue('2025-01-01')
    await flushPromises()
    expect(wrapper.text()).toContain('The end date is before the start date.')
    expect(requests.length).toBe(before)

    await wrapper.get('[data-test="filter-clear"]').trigger('click')
    await flushPromises()
    expect(lastOf(requests)?.url).toBe(`${base}/auctions`)
  })

  it('finds a nickname exactly as typed; says so when nicknames were switched off', async () => {
    const { wrapper, requests } = await open({
      [`GET ${base}/auctions?nickname=Kira%20M`]: () =>
        json(404, { code: 'nicknames_hidden', message: 'hidden' }),
    })
    await wrapper.get('input[data-test="filter-nickname"]').setValue(' Kira M ')
    await wrapper.get('form[role="search"]').trigger('submit')
    await flushPromises()
    expect(lastOf(requests)?.url).toBe(`${base}/auctions?nickname=Kira%20M`)
    expect(wrapper.get('[data-test="nicknames-off"]').text()).toContain('doesn’t show nicknames')
  })

  it('has no participants tab and no nickname search while nicknames are off', async () => {
    const { wrapper } = await open({
      [`GET ${base}`]: () => json(200, publicStreamer({ showNicknames: false })),
    })
    const tabs = wrapper.findAll('[role="tab"]').map((tab) => tab.text())
    expect(tabs).toEqual(['Auctions', 'Popular lots'])
    expect(wrapper.find('input[data-test="filter-nickname"]').exists()).toBe(false)
  })

  it('loads participants and popular lots when their tabs open', async () => {
    const { wrapper, requests } = await open({
      [`GET ${base}/participants`]: () => json(200, publicParticipants()),
      [`GET ${base}/lots?type=games`]: () => {
        const lots = publicPopularLots()
        return json(200, {
          ...lots,
          items: [{ ...lots.items[0], exclusive: 'xbox' }, lots.items[1]],
        })
      },
      [`GET ${base}/lots?type=movies`]: () => json(200, { type: 'movies', items: [] }),
    })
    expect(requests.some((r) => r.url.includes('/participants'))).toBe(false)
    const tabs = wrapper.findAll('[role="tab"]')
    await tabs[1]?.trigger('click')
    await flushPromises()
    const names = wrapper.findAll('[data-test="participant-name"]').map((n) => n.text())
    expect(names).toEqual(['viewer_one', 'night_owl_ru', 'kira_m'])
    expect(wrapper.get('[data-test="participants"]').text()).toContain('214 bids')
    expect(wrapper.get('[data-test="participants"]').text()).toContain('4 wins')

    await tabs[2]?.trigger('click')
    await flushPromises()
    const popular = wrapper.get('[data-test="popular-lots"]')
    expect(popular.text()).toContain('Elden Ring')
    const logos = popular.findAll('[data-test="console-logo"] svg')
    expect(logos.map((l) => l.attributes('aria-label'))).toEqual(['Xbox exclusive'])
    expect(popular.text()).toContain('in 14 auctions')
    expect(popular.text()).toContain('52 bidders')
    expect(popular.text()).toContain('won 1 time')
    const steam = popular.get('a[href^="https://store.steampowered.com"]')
    expect(steam.attributes('rel')).toContain('noopener')
    expect(steam.attributes('aria-label')).toBe('Open Elden Ring on store.steampowered.com')

    const movies = wrapper.findAll('[role="tab"]').find((tab) => tab.text() === 'Movies')
    await movies?.trigger('click')
    await flushPromises()
    expect(lastOf(requests)?.url).toBe(`${base}/lots?type=movies`)
    expect(wrapper.text()).toContain('No lots of this type yet')
  })

  it('pages with the cursor', async () => {
    const { wrapper } = await open({
      [`GET ${base}/auctions`]: () => json(200, { items: [publicAuction()], nextCursor: 'c2' }),
      [`GET ${base}/auctions?cursor=c2`]: () =>
        json(200, { items: [publicAuction({ id: 'a-9', name: 'Older' })] }),
    })
    await wrapper.get('[data-test="auctions-more"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-test="public-auction"]')).toHaveLength(2)
    expect(wrapper.find('[data-test="auctions-more"]').exists()).toBe(false)
  })

  it('says a private page is private and asks search engines not to index it', async () => {
    const { wrapper, requests } = await open({
      [`GET ${base}`]: () => json(200, publicStreamer({ private: true })),
    })
    expect(wrapper.get('[data-test="public-failure"]').attributes('data-failure')).toBe('private')
    expect(wrapper.text()).toContain('This page is private')
    expect(requests.some((r) => r.url.includes('/auctions'))).toBe(false)
    expect(document.head.querySelector('meta[name="robots"]')?.getAttribute('content')).toBe(
      'noindex',
    )
  })

  it('tells an unavailable (blocked) streamer and an unknown handle apart', async () => {
    const blocked = await open({
      [`GET ${base}`]: () => json(404, { code: 'streamer_unavailable', message: 'x' }),
    })
    expect(blocked.wrapper.text()).toContain('This page isn’t available')
    blocked.wrapper.unmount()
    const unknown = await open({
      [`GET ${base}`]: () => json(404, { code: 'not_found', message: 'x' }),
    })
    expect(unknown.wrapper.text()).toContain('No such streamer')
  })

  it('offers a retry when the server cannot be reached', async () => {
    let fail = true
    const { wrapper } = await open({
      [`GET ${base}`]: () =>
        fail ? json(503, { code: 'unavailable', message: 'x' }) : json(200, publicStreamer()),
    })
    expect(wrapper.text()).toContain('Couldn’t load this page.')
    fail = false
    await wrapper.get('[data-test="public-failure"] button').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="public-name"]').text()).toBe('Carlic')
  })

  it('speaks Russian with Russian plurals', async () => {
    const { wrapper } = await open({}, 'ru')
    const card = wrapper.findAll('[data-test="public-auction"]')[0]
    expect(card?.text()).toContain('127 участников')
    expect(card?.text()).toContain('42 лота')
    expect(card?.text()).toContain('2 ч 10 мин')
  })
})
