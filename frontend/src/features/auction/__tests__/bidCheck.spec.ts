import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { reloadThrottle } from '@/shared/lib/reloader'
import { json, lastOf, type Handler } from '@/__tests__/fetchMock'
import { aiStatus } from '@/features/ai/__fixtures__/ai'
import type { AuctionState, Bid, BidCheck } from '@/shared/api/contract'
import type { PermissionName } from '@/shared/api/generated/commands'
import { bid, lot, state } from '../__fixtures__/builders'
import { checkItem, rejectedCheck, reviewCheck, unsureCheck } from '../__fixtures__/checks'
import { bidAction, bidActions, cleanup, commands, mountBoard, page } from './boardHarness'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  useToast().clearAll()
})

const paid = (id: string, check?: BidCheck, overrides: Partial<Bid> = {}): Bid =>
  bid(id, 500, {
    nickname: `nick-${id}`,
    message: 'сталкер 2 давай',
    source: 'twitch',
    fromQueue: true,
    ...(check ? { check } : {}),
    ...overrides,
  })

function board(pending: Bid[], overrides: Partial<AuctionState> = {}) {
  return state({ lots: [lot('lot-1', 1, 'Hades II', [bid('b-1', 100)])], pending, ...overrides })
}

const rules =
  (hash: string): Handler =>
  () =>
    json(200, { kind: 'games', version: 1, rules: [], hash })

async function open(
  pending: Bid[],
  options: { permissions?: PermissionName[]; routes?: Record<string, Handler> } = {},
) {
  const viewer = options.permissions
    ? { viewer: { role: 'moderator', permissions: options.permissions } }
    : {}
  const mounted = await mountBoard({
    state: board(pending, viewer),
    routes: {
      'GET /api/v1/ai/status': () => json(200, aiStatus()),
      'GET /api/v1/ai/rules/games': rules('hash-1'),
      ...options.routes,
    },
  })
  await flushPromises()
  const find = (name: string) => mounted.wrapper.find(`[data-test="${name}"]`)
  return { ...mounted, find }
}

describe('AI check on a queued bid (M6-07)', () => {
  it('shows nothing about AI on a bid without a check', async () => {
    const { find } = await open([paid('q-1')])
    expect(find('bid-check').exists()).toBe(false)
    expect(find('queue-filter').exists()).toBe(false)
  })

  it('says "Checking…" and keeps every button of the card working', async () => {
    const { find, wrapper, api } = await open([paid('q-1', { state: 'checking' })])
    expect(find('check-running').text()).toBe('Checking…')
    expect(await bidActions(wrapper)).toEqual([
      'bid-new-lot',
      'bid-place',
      'bid-random',
      'bid-delete',
    ])
    for (const name of ['bid-new-lot', 'bid-more'])
      expect(find(name).attributes('aria-disabled')).toBeUndefined()
    await bidAction(wrapper, 'bid-random')
    expect(commands(api.requests)[0]).toEqual({
      type: 'queue.place',
      payload: { bidId: 'q-1', lotId: 'lot-1' },
    })
  })

  it('shows title, facts, store links, the score in words and every reason', async () => {
    const { find, wrapper } = await open([paid('q-1', reviewCheck())])
    expect(find('check-item').text()).toContain('S.T.A.L.K.E.R. 2: Heart of Chornobyl')
    expect(find('check-item').text()).toContain('game · 2024')
    expect(wrapper.findAll('[data-test="check-link"]').map((a) => a.text())).toEqual([
      'Steam',
      'Epic Games',
      'GOG',
    ])
    expect(find('check-score').text()).toContain('5/10')
    expect(find('check-score').text()).toContain('Needs review')
    const reasons = find('check-reasons').findAll('li')
    expect(reasons.map((li) => li.get('[role="img"]').attributes('aria-label'))).toEqual([
      'Met',
      'Partly met',
      'Not met',
      'Not known',
    ])
    expect(reasons[0]?.text()).toBe('Available on Steam (must have)')
    expect(reasons[2]?.text()).toBe('Shorter than 20 h: about 40 h (AI estimate)')
  })

  it('puts the title in place of the message, which a hover or a tap shows', async () => {
    const { find } = await open([paid('q-1', reviewCheck())])
    expect(find('bid-message').exists()).toBe(false)
    const title = find('bid-title')
    const tip = find('bid-original').element.closest('[role="tooltip"]') as HTMLElement
    expect(title.attributes('aria-describedby')).toBe(tip.id)
    expect(tip.style.display).toBe('none')
    await title.trigger('click')
    expect(tip.style.display).toBe('')
    expect(tip.textContent).toContain('сталкер 2 давай')
    await title.trigger('blur')
    expect(tip.style.display).toBe('none')
  })

  it('marks a title that only AI knows, with a search instead of a store page', async () => {
    const { find } = await open([
      paid('q-1', {
        state: 'unavailable',
        reason: 'notFound',
        guess: { title: 'Grand Theft Auto VI', type: 'games' },
      }),
    ])
    expect(find('bid-title').text()).toBe('Grand Theft Auto VI')
    expect(find('check-guess').text()).toContain('Not confirmed')
    expect(find('check-link').text()).toBe('Search on Steam')
    expect(find('check-unavailable').exists()).toBe(false)
  })

  it('gives a bid without a check the links of its lot, or a search', async () => {
    const links = [{ kind: 'gog', url: 'https://www.gog.com/game/hades_ii' }]
    const own = lot('lot-1', 1, 'Hades II', [bid('b-1', 100)])
    const mounted = await mountBoard({
      state: state({
        lots: [{ ...own, links }],
        pending: [paid('q-1', undefined, { message: 'hades  ii' }), paid('q-2')],
      }),
    })
    const shown = mounted.wrapper.findAll('[data-test="check-link"]')
    expect(shown.map((a) => a.text())).toEqual(['GOG', 'Search on Steam'])
    expect(mounted.wrapper.find('[data-test="check-item"]').exists()).toBe(false)
  })

  it('folds the reasons on a phone and opens them on demand', async () => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
    }))
    const { find } = await open([paid('q-1', reviewCheck())])
    expect(find('check-toggle').attributes('aria-expanded')).toBe('false')
    expect((find('check-reasons').element as HTMLElement).style.display).toBe('none')
    await find('check-toggle').trigger('click')
    expect(find('check-toggle').attributes('aria-expanded')).toBe('true')
    expect((find('check-reasons').element as HTMLElement).style.display).toBe('')
  })

  it('says the score and the reason that decided on a desktop too; the rest on a click', async () => {
    const other = checkItem({ id: 'w-other', title: 'Call of Pripyat', year: 2009 })
    const candidates = [checkItem(), other]
    const { find, wrapper } = await open([
      paid('q-1', reviewCheck({ candidates })),
      paid('q-2', rejectedCheck()),
      paid('q-3', unsureCheck()),
    ])
    const card = (at: number) => wrapper.findAll('[data-test="bid-card"]')[at]!
    const shown = (at: number, name: string) =>
      (card(at).get(`[data-test="${name}"]`).element as HTMLElement).style.display !== 'none'
    // What is not met says more than what is met.
    expect(card(0).get('[data-test="check-short"]').text()).toBe(
      'Shorter than 20 h: about 40 h (AI estimate)',
    )
    expect(card(0).find('[data-test="check-link"]').exists()).toBe(true)
    expect(shown(0, 'check-reasons')).toBe(false)
    // Other titles than the one found fold too, and the toggle's name covers them.
    expect(find('check-toggle').text()).toBe('Details')
    expect(shown(0, 'check-titles')).toBe(false)
    // Without a title found, picking one is the next step: never folded.
    expect(shown(2, 'check-titles')).toBe(true)

    await find('check-toggle').trigger('click')
    expect(shown(0, 'check-reasons')).toBe(true)
    expect(shown(0, 'check-titles')).toBe(true)
    expect(card(0).find('[data-test="check-short"]').exists()).toBe(false)
    // The choice is that bid's, and stays when its card leaves the list and comes back.
    expect(shown(1, 'check-reasons')).toBe(false)
    const filter = find('queue-filter').findAll('[role="radio"]')
    await filter[2]!.trigger('click')
    expect(wrapper.findAll('[data-test="bid-card"]')).toHaveLength(1)
    await filter[0]!.trigger('click')
    expect(shown(0, 'check-reasons')).toBe(true)
  })

  it('never makes a link of anything but a web address, and shows markup as text', async () => {
    const item = checkItem({
      title: '<img src=x onerror=alert(1)>',
      links: [
        { kind: 'steam', url: 'javascript:alert(1)' },
        { kind: 'other', url: 'https://www.example.com/x' },
      ],
    })
    const { find, wrapper } = await open([paid('q-1', reviewCheck({ item }))])
    const links = wrapper.findAll('[data-test="check-link"]')
    expect(links.map((a) => a.attributes('href'))).toEqual(['https://www.example.com/x'])
    expect(links[0]?.text()).toBe('example.com')
    expect(find('check-item').find('img').exists()).toBe(false)
    expect(find('check-item').text()).toContain('<img src=x onerror=alert(1)>')
  })

  it('marks a title of another type than the auction, and a console exclusive', async () => {
    const { find } = await open([
      paid('q-1', reviewCheck({ item: checkItem({ type: 'movies', exclusive: 'xbox' }) })),
    ])
    expect(find('check-other-type').text()).toBe('Different type')
    expect(find('check-item').get('[data-test="console-logo"]').attributes('title')).toBe(
      'Xbox exclusive',
    )
  })

  it('shows only the title and its links without rules', async () => {
    const { find, wrapper } = await open([
      paid('q-1', { state: 'done', route: 'links', item: checkItem(), candidates: [checkItem()] }),
    ])
    expect(find('check-item').exists()).toBe(true)
    for (const name of ['check-score', 'check-toggle', 'check-titles'])
      expect(find(name).exists()).toBe(false)
    expect(await bidActions(wrapper)).not.toContain('check-set-score')
  })

  it('offers the candidates when AI was not sure, and sends the choice', async () => {
    const { find, wrapper, api } = await open([paid('q-1', unsureCheck())])
    expect(find('check-item').exists()).toBe(false)
    expect(find('check-titles').text()).toContain('Which title is it?')
    const titles = wrapper.findAll('[data-test="check-title"]')
    expect(titles.map((b) => b.text())).toEqual(['Dunefilm · 1984', 'Dune: Part Onefilm · 2021'])
    await titles[1]?.trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'ai.choose', payload: { bidId: 'q-1', itemId: 'w-dune-2021' } },
    ])
  })

  it('lists the other candidates only, next to the title taken', async () => {
    const other = checkItem({ id: 'w-other', title: 'Call of Pripyat', year: 2009 })
    const { wrapper } = await open([paid('q-1', reviewCheck({ candidates: [checkItem(), other] }))])
    const titles = wrapper.findAll('[data-test="check-title"]')
    expect(titles).toHaveLength(1)
    expect(titles[0]?.text()).toContain('Call of Pripyat')
  })

  it('puts the refund first on a bid AI rejected, and asks about the points', async () => {
    const { find, wrapper } = await open([paid('q-1', rejectedCheck())])
    expect(find('check-score').text()).toContain('Rejected by AI')
    const buttons = wrapper.get('.bid-card__actions').findAll('button')
    expect(buttons[0]?.attributes('data-test')).toBe('bid-refund')
    expect(buttons[0]?.text()).toBe('Refund…')
    expect(find('bid-delete').exists()).toBe(false)
    await buttons[0]?.trigger('click')
    await flushPromises()
    expect(page().find('[role="dialog"]').exists()).toBe(true)
  })

  it.each([
    ['timeout', 'AI took too long. This bid is yours to decide.'],
    ['provider', 'AI can’t be reached right now. This bid is yours to decide.'],
    ['allowance', 'No AI checks are left. This bid is yours to decide.'],
    ['notFound', 'No matching title found.'],
    ['refused', 'AI refused to check this message.'],
    ['off', 'AI checks were turned off.'],
  ] as const)('explains in one line why there is no result: %s', async (reason, text) => {
    const { find, wrapper } = await open([paid('q-1', { state: 'unavailable', reason })])
    expect(find('check-unavailable').text()).toBe(text)
    expect(find('check-score').exists()).toBe(false)
    const actions = await bidActions(wrapper)
    expect(actions).not.toContain('check-set-score')
    expect(actions).toContain('check-again')
  })

  it('shows a person’s score in place of the AI’s, and no longer as rejected', async () => {
    const { find, wrapper } = await open([paid('q-1', rejectedCheck({ override: 8 }))])
    expect(find('check-score').text()).toContain('8/10')
    expect(find('check-score').text()).toContain('Set by a person')
    expect(find('check-score').text()).not.toContain('Rejected')
    expect(find('bid-refund').exists()).toBe(false)
    expect(await bidActions(wrapper)).toContain('bid-delete')
  })

  it('sets a score from 1 to 10 and checks again', async () => {
    const { wrapper, api } = await open([paid('q-1', reviewCheck())])
    await bidAction(wrapper, 'check-set-score')
    await flushPromises()
    expect(page().findAll('[data-test^="check-score-"]')).toHaveLength(10)
    await page().get('[data-test="check-score-9"]').trigger('click')
    await flushPromises()
    await bidAction(wrapper, 'check-again')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'ai.override', payload: { bidId: 'q-1', score: 9 } },
      { type: 'ai.recheck', payload: { bidId: 'q-1' } },
    ])
  })

  it.each([
    [429, 'rate_limited', 'Too many requests. Try again in 20 s.'],
    [409, 'conflict', 'That doesn’t fit the auction any more. Look at the board and try again.'],
    [404, 'not_found', 'That lot or bid is gone: someone changed it a moment ago.'],
  ])('tells why checking again failed: %s %s', async (status, code, message) => {
    const { wrapper } = await open([paid('q-1', reviewCheck())], {
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          json(status, { code, message: 'x' }, { 'Retry-After': '20' }),
      },
    })
    await bidAction(wrapper, 'check-again')
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe(message)
  })

  it('shows a moderator without Review AI the result, but none of its actions', async () => {
    const { find, wrapper, api } = await open(
      [paid('q-1', reviewCheck({ candidates: unsureCheck().candidates }))],
      { permissions: ['placeBids'] },
    )
    expect(find('check-score').text()).toContain('5/10')
    expect(find('check-reasons').exists()).toBe(true)
    expect(find('check-titles').find('button').exists()).toBe(false)
    // Placing is all this moderator may do, whatever AI found.
    expect(await bidActions(wrapper)).toEqual(['bid-new-lot', 'bid-place', 'bid-random'])
    await wrapper.get('[data-test="check-title"]').trigger('click')
    expect(commands(api.requests)).toEqual([])
    // The rules belong to the streamer: a moderator's board does not ask for them.
    expect(api.requests.some((r) => r.url.includes('/ai/rules'))).toBe(false)
  })

  it('makes a lot of the title AI found, and a plain lot under another name', async () => {
    const { wrapper, api } = await open([paid('q-1', reviewCheck())])
    const create = async (name?: string) => {
      await bidAction(wrapper, 'bid-new-lot')
      await flushPromises()
      const form = page().get('[data-test="bid-new-lot-form"]')
      if (name) await form.get('input').setValue(name)
      await form.trigger('submit')
      await flushPromises()
    }
    await create()
    await create('Stalker for Friday')
    expect(commands(api.requests).map((c) => c.payload)).toEqual([
      { bidId: 'q-1', name: 'S.T.A.L.K.E.R. 2: Heart of Chornobyl', itemId: 'w-stalker2' },
      { bidId: 'q-1', name: 'Stalker for Friday' },
    ])
  })

  it('offers the lot of the title AI found when the message names none', async () => {
    const { find } = await open([
      paid('q-1', reviewCheck({ item: checkItem({ title: 'Hades II' }) })),
    ])
    expect(find('bid-to-lot').text()).toBe('To Hades II')
  })
})

describe('AI checks switched off by the operator', () => {
  const status =
    (available: () => boolean): Handler =>
    () =>
      json(200, aiStatus({ available: available() }))
  const partsOfAI = (find: (name: string) => { exists: () => boolean }) =>
    ['bid-check', 'queue-filter'].filter((n) => find(n).exists())

  it('hides results, filter and actions; the bid is an ordinary one', async () => {
    const hades = checkItem({ title: 'Hades II' })
    const { find, wrapper, api } = await open(
      [paid('q-1', rejectedCheck()), paid('q-2', reviewCheck({ item: hades }))],
      { routes: { 'GET /api/v1/ai/status': status(() => false) } },
    )
    expect(partsOfAI(find)).toEqual([])
    expect(wrapper.findAll('[data-test="bid-card"]')).toHaveLength(2)
    expect(await bidActions(wrapper.get('[data-test="bid-card"]'))).toEqual([
      'bid-new-lot',
      'bid-place',
      'bid-random',
      'bid-delete',
    ])
    // No refund first, no lot and no name suggested by AI.
    expect(find('bid-refund').exists()).toBe(false)
    expect(find('bid-to-lot').exists()).toBe(false)
    expect(api.requests.some((r) => r.url.includes('/ai/rules/'))).toBe(false)
  })

  it('shows nothing about AI while the switch is unknown', async () => {
    const { find } = await open([paid('q-1', reviewCheck())], {
      routes: { 'GET /api/v1/ai/status': () => json(503, { code: 'unavailable' }) },
    })
    expect(partsOfAI(find)).toEqual([])
  })

  it('follows the switch when the person returns to the tab', async () => {
    const throttle = reloadThrottle.ms
    reloadThrottle.ms = 0
    let on = true
    const { find } = await open([paid('q-1', reviewCheck())], {
      routes: { 'GET /api/v1/ai/status': status(() => on) },
    })
    expect(find('bid-check').exists()).toBe(true)
    on = false
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(partsOfAI(find)).toEqual([])
    on = true
    document.dispatchEvent(new Event('visibilitychange'))
    await flushPromises()
    expect(find('bid-check').exists()).toBe(true)
    reloadThrottle.ms = throttle
  })

  it('does not ask about AI while no queued bid has a result', async () => {
    const { api } = await open([paid('q-1')])
    expect(api.requests.some((r) => r.url.includes('/ai/'))).toBe(false)
  })
})

describe('Older rules (M6-07)', () => {
  it('reads the rules once and marks results of other rules', async () => {
    const { wrapper, api } = await open([
      paid('q-1', reviewCheck({ rulesHash: 'hash-old' })),
      paid('q-2', reviewCheck({ rulesHash: 'hash-1' })),
    ])
    const cards = wrapper.findAll('[data-test="bid-card"]')
    expect(cards[0]?.find('[data-test="check-older-rules"]').exists()).toBe(true)
    expect(cards[1]?.find('[data-test="check-older-rules"]').exists()).toBe(false)
    expect(api.requests.filter((r) => r.url.includes('/ai/rules/'))).toHaveLength(1)
  })

  it('judges a film by the film rules, in a games auction too', async () => {
    const { find, api } = await open(
      [paid('q-1', reviewCheck({ item: checkItem({ type: 'movies' }), rulesHash: 'hash-movies' }))],
      { routes: { 'GET /api/v1/ai/rules/movies': rules('hash-movies') } },
    )
    expect(find('check-older-rules').exists()).toBe(false)
    expect(api.requests.filter((r) => r.url.includes('/ai/rules/')).map((r) => r.url)).toEqual([
      '/api/v1/ai/rules/movies',
    ])
  })

  it('reads them again when a result names newer rules', async () => {
    let hash = 'hash-1'
    const {
      find,
      fake,
      state: s,
      api,
    } = await open([paid('q-1', reviewCheck())], {
      routes: { 'GET /api/v1/ai/rules/games': (r) => rules(hash)(r) },
    })
    hash = 'hash-2'
    fake.snapshot(s.auction.id, {
      ...s,
      pending: [paid('q-1', reviewCheck({ rulesHash: 'hash-2' }))],
    })
    await flushPromises()
    expect(find('check-older-rules').exists()).toBe(false)
    expect(api.requests.filter((r) => r.url.includes('/ai/rules/'))).toHaveLength(2)
  })

  it('stays silent when the rules cannot be read', async () => {
    const { find } = await open([paid('q-1', reviewCheck())], {
      routes: { 'GET /api/v1/ai/rules/games': () => json(500, { code: 'internal' }) },
    })
    expect(find('check-older-rules').exists()).toBe(false)
    expect(useToast().toasts).toHaveLength(0)
  })
})

describe('queue filter (M6-07)', () => {
  const mixed = () => [
    paid('q-1', reviewCheck()),
    paid('q-2', rejectedCheck()),
    paid('q-3', { state: 'unavailable', reason: 'timeout' }),
    paid('q-4', { state: 'checking' }),
    paid('q-5'),
  ]
  const nicks = (wrapper: Awaited<ReturnType<typeof open>>['wrapper']) =>
    wrapper.findAll('.bid-card__by strong').map((n) => n.text())

  it('filters with a count for each choice', async () => {
    const { wrapper, find } = await open(mixed())
    const radios = find('queue-filter').findAll('[role="radio"]')
    expect(radios.map((r) => r.text())).toEqual(['All 5', 'Needs review 2', 'Rejected 1'])
    await radios[1]?.trigger('click')
    expect(nicks(wrapper)).toEqual(['nick-q-1', 'nick-q-3'])
    await radios[2]?.trigger('click')
    expect(nicks(wrapper)).toEqual(['nick-q-2'])
  })

  it('offers all bids when the chosen filter is empty', async () => {
    const { wrapper, find } = await open([paid('q-1', reviewCheck()), paid('q-5')])
    await find('queue-filter').findAll('[role="radio"]')[2]?.trigger('click')
    expect(nicks(wrapper)).toEqual([])
    await find('queue-filter-empty').get('button').trigger('click')
    expect(nicks(wrapper)).toHaveLength(2)
  })

  it('shows every bid again once no queued bid has a check', async () => {
    const { wrapper, find, fake, state: s } = await open(mixed())
    await find('queue-filter').findAll('[role="radio"]')[2]?.trigger('click')
    fake.snapshot(s.auction.id, { ...s, pending: [paid('q-5'), paid('q-6')] })
    await flushPromises()
    expect(find('queue-filter').exists()).toBe(false)
    expect(nicks(wrapper)).toEqual(['nick-q-5', 'nick-q-6'])
  })
})
