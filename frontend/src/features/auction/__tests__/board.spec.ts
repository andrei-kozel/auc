import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type DOMWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { cleanup, commands, mountBoard, page } from './boardHarness'
import { bid, lot, sampleState, state } from '../__fixtures__/builders'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

function names(wrapper: { findAll: (s: string) => DOMWrapper<Element>[] }) {
  return wrapper.findAll('[data-test="lot-name"]').map((n) => n.text())
}

describe('auction board', () => {
  it('lists lots pinned first, then by effective amount, with chances', async () => {
    const { wrapper } = await mountBoard()
    expect(names(wrapper)).toEqual(['Hades II', 'Elden Ring', 'Frieren', 'Dune: Part Two'])
    const chances = wrapper.findAll('[data-test="lot-chance"]').map((c) => c.text())
    // 6420 / 23000 = 27.91 %
    expect(chances[0]).toBe('27.91%')
  })

  it('marks games exclusive to one console with its logo', async () => {
    const { wrapper } = await mountBoard({
      state: state({
        lots: [
          lot('l1', 1, 'Bloodborne', [], { exclusive: 'playstation' }),
          lot('l2', 2, 'Halo 5: Guardians', [], { exclusive: 'xbox' }),
          lot('l3', 3, 'Hades'),
        ],
      }),
    })
    const labels = wrapper
      .findAll('[data-test="lot-row"]')
      .map((row) => row.find('[data-test="console-logo"]'))
      .map((logo) => (logo.exists() ? logo.get('svg').attributes('aria-label') : ''))
    expect([...labels].sort()).toEqual(['', 'PlayStation exclusive', 'Xbox exclusive'])
  })

  it('filters by name and #number', async () => {
    const { wrapper } = await mountBoard()
    await wrapper.get('input[data-test="lot-search"]').setValue('#3')
    expect(names(wrapper)).toEqual(['Frieren'])
    await wrapper.get('input[data-test="lot-search"]').setValue('el')
    expect(names(wrapper)).toEqual(['Elden Ring'])
    await wrapper.get('input[data-test="lot-search"]').setValue('zzz')
    expect(wrapper.text()).toContain('No lots match “zzz”')
  })

  it('follows the pinning and lot sort settings', async () => {
    const { wrapper } = await mountBoard({
      settings: {
        display: {
          showChances: false,
          hideAmounts: false,
          pinning: false,
          queueSort: 'oldest',
          lotSort: 'number',
        },
      },
    })
    expect(names(wrapper)).toEqual(['Elden Ring', 'Hades II', 'Frieren', 'Dune: Part Two'])
    expect(wrapper.find('[data-test="lot-chance"]').exists()).toBe(false)
  })

  it('adds a lot with an amount', async () => {
    const { wrapper, api } = await mountBoard()
    await wrapper.get('input[data-test="add-lot-name"]').setValue('Silksong')
    await wrapper.get('input[data-test="add-lot-amount"]').setValue('1 500')
    await wrapper.get('[data-test="add-lot-form"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lot.add', payload: { name: 'Silksong', amount: 1500 } },
    ])
    expect((wrapper.get('input[data-test="add-lot-name"]').element as HTMLInputElement).value).toBe(
      '',
    )
  })

  it('does not send a lot without a name', async () => {
    const { wrapper, api } = await mountBoard()
    await wrapper.get('[data-test="add-lot-form"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([])
    expect(wrapper.text()).toContain('Give the lot a name.')
  })

  it('renames a lot inline and pins it', async () => {
    const { wrapper, api } = await mountBoard()
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="lot-rename"]').trigger('click')
    await row.get('input').setValue('Elden Ring: Nightreign')
    await row.get('form').trigger('submit')
    await row.get('[data-test="lot-pin"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lot.rename', payload: { lotId: 'lot-1', name: 'Elden Ring: Nightreign' } },
      { type: 'lot.pin', payload: { lotId: 'lot-1', pinned: true } },
    ])
  })

  it('adds cost, sets a total and deletes a lot (with confirmation)', async () => {
    const { wrapper, api } = await mountBoard()
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="lot-actions"]').trigger('click')
    await page().get('[data-test="lot-add-cost"] input').setValue('50')
    await page().get('[data-test="lot-add-cost"]').trigger('submit')
    await flushPromises()
    await row.get('[data-test="lot-actions"]').trigger('click')
    await page().get('[data-test="lot-set-amount"] input').setValue('120')
    await page().get('[data-test="lot-set-amount"]').trigger('submit')
    await flushPromises()
    await row.get('[data-test="lot-actions"]').trigger('click')
    await page().get('[data-test="lot-delete"]').trigger('click')
    expect(commands(api.requests)).toHaveLength(2)
    await page().get('[data-test="lot-delete"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lot.addCost', payload: { lotId: 'lot-1', amount: 50 } },
      { type: 'lot.setAmount', payload: { lotId: 'lot-1', amount: 120 } },
      { type: 'lot.delete', payload: { lotId: 'lot-1' } },
    ])
  })

  it('shows contributors with per-person sums', async () => {
    const { wrapper } = await mountBoard()
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    expect(row.get('[data-test="contributors"]').text()).toContain('viewer_one')
    expect(row.get('[data-test="contributors"]').text()).toContain('+2')
    await row.get('[data-test="contributors"]').trigger('click')
    const items = page()
      .findAll('[data-test="contributors-list"] li')
      .map((li) => `${li.get('.contrib__nick').text()} ${li.get('.contrib__amount').text()}`)
    expect(items).toEqual(['viewer_one 4,200', 'night_owl_ru 2,500', 'streamer 300'])
  })

  it('names only viewers in the row; what the streamer added is in the list (DT-10)', async () => {
    const own = bid('b-own', 900, { nickname: 'streamer', participantId: 'p-own', staff: true })
    const viewer = bid('b-v', 100, { nickname: 'viewer_one', participantId: 'p-v' })
    const { wrapper } = await mountBoard({
      state: state({
        lots: [lot('lot-1', 1, 'Own', [own]), lot('lot-2', 2, 'Both', [own, viewer])],
      }),
    })
    const cell = (id: string) => wrapper.get(`[data-lot-id="${id}"] .lot-row__contributors`)
    expect(cell('lot-1').text()).toBe('')
    expect(cell('lot-2').get('strong').text()).toBe('viewer_one')
    expect(cell('lot-2').text()).not.toContain('+')
    await cell('lot-2').get('[data-test="contributors"]').trigger('click')
    expect(
      page()
        .findAll('.contrib__nick')
        .map((n) => n.text()),
    ).toEqual(['streamer', 'viewer_one'])
    // The empty cell's list is one click away, in the lot's menu.
    await wrapper.get('[data-lot-id="lot-1"] [data-test="lot-actions"]').trigger('click')
    expect(page().find('[data-test="lot-bids"]').exists()).toBe(true)
  })

  it('locks a lot at a percentage (basis points) and unlocks it', async () => {
    const { wrapper, api } = await mountBoard()
    const row = wrapper.findAll('[data-test="lot-row"]')[2]!
    await row.get('[data-test="lot-lock"]').trigger('click')
    await page().get('input[data-test="lock-percent"]').setValue('25,5')
    await page().get('[data-test="lock-form"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lot.lock', payload: { lotId: 'lot-3', lockedBp: 2550 } },
    ])
  })

  it('unlocking sends lockedBp: null on the wire (the key is required, strict decode)', async () => {
    const locked = state({
      seq: 3,
      lots: [lot('a', 1, 'A', [bid('b1', 100)], { lockedBp: 2500 })],
    })
    const { wrapper, api } = await mountBoard({ state: locked })
    await wrapper.get('[data-test="lot-lock"]').trigger('click')
    await page().get('[data-test="lock-unlock"]').trigger('click')
    await flushPromises()
    const sent = api.requests.find((r) => r.url.endsWith('/commands'))?.body as {
      type: string
      payload: Record<string, unknown>
    }
    expect(sent.type).toBe('lot.lock')
    expect(Object.keys(sent.payload).sort()).toEqual(['lockedBp', 'lotId'])
    expect(sent.payload.lockedBp).toBeNull()
  })

  it('refuses a lock whose sum would reach 100 %', async () => {
    const locked = state({
      seq: 3,
      lots: [
        lot('a', 1, 'A', [bid('b1', 100)], { lockedBp: 6000, effective: 150 }),
        lot('b', 2, 'B', [bid('b2', 100)]),
      ],
    })
    const { wrapper, api } = await mountBoard({ state: locked })
    const rowB = wrapper.findAll('[data-test="lot-row"]').find((r) => r.text().includes('B'))!
    await rowB.get('[data-test="lot-lock"]').trigger('click')
    await page().get('input[data-test="lock-percent"]').setValue('40')
    await page().get('[data-test="lock-form"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([])
    expect(page().get('[data-test="lock-form"]').text()).toContain('less than 100%')
  })

  it('opens the bids of a lot and removes one', async () => {
    const { wrapper, api } = await mountBoard()
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="lot-actions"]').trigger('click')
    const bidsButton = page()
      .findAll('button')
      .find((b) => b.text() === 'Bids…')!
    await bidsButton.trigger('click')
    await flushPromises()
    const rows = document.querySelectorAll('[data-test="lot-bid"]')
    expect(rows).toHaveLength(3)
    rows[2]?.querySelector<HTMLButtonElement>('[data-test="lot-bid-remove"]')?.click()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'bid.remove', payload: { lotId: 'lot-1', bidId: 'b-3' } },
    ])
  })

  it('merges lots into a target', async () => {
    const { wrapper, api } = await mountBoard()
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="lot-actions"]').trigger('click')
    await page().get('[data-test="lot-merge"]').trigger('click')
    await flushPromises()
    const options = document.querySelectorAll<HTMLInputElement>(
      '[data-test="merge-option"] input, input[data-test="merge-option"]',
    )
    expect(options.length).toBe(3)
    options[0]!.click()
    options[2]!.click()
    await flushPromises()
    ;(document.querySelector('[data-test="merge-apply"]') as HTMLButtonElement).click()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lot.merge', payload: { targetLotId: 'lot-1', sourceLotIds: ['lot-2', 'lot-4'] } },
    ])
  })

  it('hides amounts when the setting is on', async () => {
    const { wrapper } = await mountBoard({
      settings: {
        display: {
          showChances: true,
          hideAmounts: true,
          pinning: true,
          queueSort: 'oldest',
          lotSort: 'amount',
        },
      },
    })
    expect(wrapper.get('[data-test="lot-total"]').classes()).toContain('a-hidden-amount')
  })

  it('shows the ended state read-only', async () => {
    const ended = sampleState()
    ended.auction = {
      ...ended.auction,
      status: 'ended',
      endedAt: '2026-11-21T20:00:00Z',
      winner: {
        lotId: 'lot-1',
        lotName: 'Elden Ring',
        total: 7000,
        effective: 7000,
        method: 'topBid',
      },
    }
    const { wrapper } = await mountBoard({ state: ended })
    expect(wrapper.get('[data-test="ended-winner"]').text()).toBe('Elden Ring')
    expect(wrapper.get('[data-test="ended-facts"]').text()).toContain('7,000 pts')
    expect(wrapper.find('[data-test="add-lot-form"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="lot-actions"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="bid-delete"]').exists()).toBe(false)
  })

  it('changes the auction type to a custom one (with its label)', async () => {
    const { wrapper, api } = await mountBoard({
      settings: { auctionTypes: [{ id: 'board-games', name: 'Board games' }] },
    })
    await wrapper.get('[data-test="auction-type"]').trigger('click')
    await page().get('form.top-bar__type-form select').setValue('custom:board-games')
    await page().get('form.top-bar__type-form').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      {
        type: 'auction.setType',
        payload: { type: 'custom:board-games', typeLabel: 'Board games' },
      },
    ])
  })

  it('renames the auction', async () => {
    const { wrapper, api } = await mountBoard()
    await wrapper.get('[data-test="auction-rename"]').trigger('click')
    await wrapper.get('[data-test="auction-rename-form"] input').setValue('Saturday')
    await wrapper.get('[data-test="auction-rename-form"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'auction.rename', payload: { name: 'Saturday' } },
    ])
  })

  it('shows a custom type label in the top bar', async () => {
    const custom = sampleState()
    custom.auction = { ...custom.auction, type: 'custom:board-games', typeLabel: 'Board games' }
    const { wrapper } = await mountBoard({ state: custom })
    expect(wrapper.get('[data-test="auction-type"]').text()).toBe('Board games')
  })

  it('warns when the bid or lot limit is reached (M1-12)', async () => {
    const limited = sampleState()
    limited.limits = { maxBids: 9, maxLots: 4 }
    const { wrapper } = await mountBoard({ state: limited })
    expect(wrapper.get('[data-test="limit-bids"]').text()).toContain('limit of 9 bids')
    expect(wrapper.get('[data-test="limit-lots"]').text()).toContain('limit of 4 lots')
  })

  it('no limit banners below the limits', async () => {
    const { wrapper } = await mountBoard()
    expect(wrapper.find('[data-test="limit-bids"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="limit-lots"]').exists()).toBe(false)
  })
})
