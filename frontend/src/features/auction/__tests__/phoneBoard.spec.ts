import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json } from '@/__tests__/fetchMock'
import { defaultSettings } from '@/features/settings/store'
import { bid, lot, sampleState, state } from '../__fixtures__/builders'
import {
  bidAction,
  cleanup,
  commands,
  menuAction,
  menuItems,
  mountBoard,
  page,
} from './boardHarness'

/** The streamer's board in windows too narrow for the table (UX-04, UX-05, UX-07). */

/** A window `width` px wide, with touch below 900. */
function screen(width: number) {
  vi.stubGlobal('matchMedia', (query: string) => {
    const min = /min-width: (\d+)px/.exec(query)
    const fine = !query.includes('pointer: fine') || width >= 900
    return {
      matches: min ? width >= Number(min[1]) && fine : false,
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
    }
  })
}

const has = (wrapper: VueWrapper, name: string) => wrapper.find(`[data-test="${name}"]`).exists()

async function tab(wrapper: VueWrapper, name: string) {
  const button = wrapper.findAll('[role="tab"]').find((b) => b.text().startsWith(name))
  await button!.trigger('click')
  await flushPromises()
}

function openTab(wrapper: VueWrapper): string {
  return wrapper.get('[role="tab"][aria-selected="true"]').text()
}

function hotkey(code: string) {
  window.dispatchEvent(new KeyboardEvent('keydown', { code, key: code, altKey: true }))
}

/** Hotkeys wait while a sheet is open. */
async function closeSheet() {
  await page().get('.a-modal [aria-label="Close"]').trigger('click')
  await flushPromises()
  ;(document.activeElement as HTMLElement).blur()
}

beforeEach(() => screen(360))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('the board on a phone', () => {
  it('has the timer and the tabs Bids, Lots and Log; no table and nothing to drag', async () => {
    const { wrapper } = await mountBoard()
    expect(wrapper.findAll('[role="tab"]').map((b) => b.text())).toEqual([
      'Bids 3',
      'Lots 4',
      'Log',
    ])
    expect(has(wrapper, 'phone-timer')).toBe(true)
    expect(has(wrapper, 'timer-panel')).toBe(false)
    expect(has(wrapper, 'lot-row')).toBe(false)
    expect(wrapper.find('[draggable="true"]').exists()).toBe(false)
  })

  it('keeps one action in the header and the rest behind "⋯"', async () => {
    const { wrapper, api } = await mountBoard()
    expect(has(wrapper, 'top-spin-wheel')).toBe(true)
    expect(has(wrapper, 'top-end-auction')).toBe(false)
    expect(await menuItems(wrapper, 'top-more')).toEqual([
      'auction-type',
      'auction-rename',
      'top-new-auction',
      'top-end-auction',
    ])
    await menuAction(wrapper, 'top-more', 'auction-rename')
    const sheet = page().get('[data-test="prompt-sheet"]')
    await sheet.get('input').setValue('Saturday')
    await sheet.trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'auction.rename', payload: { name: 'Saturday' } },
    ])
    expect(page().find('[data-test="prompt-sheet"]').exists()).toBe(false)
  })

  it('changes the type in a sheet', async () => {
    const { wrapper, api } = await mountBoard()
    await menuAction(wrapper, 'top-more', 'auction-type')
    const form = page().get('[data-test="auction-type-form"]')
    await form.get('select').setValue('movies')
    await form.trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'auction.setType', payload: { type: 'movies' } },
    ])
  })

  it('an auction without lots has the wheel behind "⋯", and real buttons in the empty list', async () => {
    const { wrapper } = await mountBoard({ state: state({ lots: [] }) })
    expect(has(wrapper, 'top-spin-wheel')).toBe(false)
    expect(await menuItems(wrapper, 'top-more')).toContain('top-spin-wheel')
    await tab(wrapper, 'Lots')
    await wrapper.get('[data-test="lots-empty-import"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="import-file"]').exists()).toBe(true)
  })

  it('an ended auction shows the winner and the lots: no timer, no empty queue', async () => {
    const s = sampleState()
    s.pending = []
    s.auction = {
      ...s.auction,
      status: 'ended',
      winner: {
        lotId: 'lot-1',
        lotName: 'Elden Ring',
        total: 7000,
        effective: 7000,
        method: 'topBid',
      },
    }
    const { wrapper } = await mountBoard({ state: s })
    expect(wrapper.get('[data-test="ended-winner"]').text()).toBe('Elden Ring')
    expect(wrapper.get('[data-test="ended-facts"]').text()).toContain('7,000 pts')
    expect(has(wrapper, 'ended-new-auction')).toBe(true)
    expect(has(wrapper, 'phone-timer')).toBe(false)
    expect(wrapper.findAll('[role="tab"]').map((b) => b.text())).toEqual(['Lots 4', 'Log'])
  })

  it('runs the timer; the time is typed in a sheet', async () => {
    const { wrapper, api } = await mountBoard()
    await wrapper.get('[data-test="phone-timer-toggle"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="phone-timer-plus"]').trigger('click')
    await flushPromises()
    await menuAction(wrapper, 'phone-timer-more', 'phone-timer-reset')
    await wrapper.get('[data-test="phone-timer-digits"]').trigger('click')
    await flushPromises()
    const sheet = page().get('[data-test="prompt-sheet"]')
    await sheet.get('input').setValue('nonsense')
    await sheet.trigger('submit')
    expect(sheet.text()).toContain('Type a time like')
    await sheet.get('input').setValue('1:30')
    await sheet.trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'timer.pause', payload: {} },
      { type: 'timer.add', payload: { deltaMs: defaultSettings().timer.stepMs } },
      { type: 'timer.reset', payload: {} },
      { type: 'timer.set', payload: { remainingMs: 90_000 } },
    ])
    expect(page().find('[data-test="prompt-sheet"]').exists()).toBe(false)
  })

  it('every action of the lot table is on the card', async () => {
    const { wrapper, api } = await mountBoard()
    await tab(wrapper, 'Lots')
    const card = wrapper.get('[data-test="phone-lot-2"]')
    expect(await menuItems(card, 'phone-lot-more')).toEqual([
      'phone-lot-bids',
      'phone-lot-people',
      'phone-lot-rename',
      'phone-lot-pin',
      'phone-lot-add-cost',
      'phone-lot-set-amount',
      'phone-lot-lock',
      'phone-lot-merge',
      'phone-lot-delete',
    ])
    await menuAction(card, 'phone-lot-more', 'phone-lot-people')
    expect(page().find('.a-modal .contrib__list').exists()).toBe(true)
    await page().get('.a-modal [aria-label="Close"]').trigger('click')
    await flushPromises()
    const fill = async (name: string, value: string) => {
      await menuAction(card, 'phone-lot-more', name)
      const sheet = page().get('[data-test="prompt-sheet"], [data-test="lock-form"]')
      await sheet.get('input').setValue(value)
      await sheet.trigger('submit')
      await flushPromises()
    }
    await fill('phone-lot-rename', 'Hades 2')
    await fill('phone-lot-add-cost', '50')
    await fill('phone-lot-set-amount', '900')
    await fill('phone-lot-lock', '25')
    await menuAction(card, 'phone-lot-more', 'phone-lot-delete')
    expect(commands(api.requests)).toHaveLength(4)
    await page().get('[data-test="phone-lot-confirm-delete"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lot.rename', payload: { lotId: 'lot-2', name: 'Hades 2' } },
      { type: 'lot.addCost', payload: { lotId: 'lot-2', amount: 50 } },
      { type: 'lot.setAmount', payload: { lotId: 'lot-2', amount: 900 } },
      { type: 'lot.lock', payload: { lotId: 'lot-2', lockedBp: 2500 } },
      { type: 'lot.delete', payload: { lotId: 'lot-2' } },
    ])
  })

  it('the bids of a lot have the message under the name', async () => {
    const { wrapper } = await mountBoard()
    await tab(wrapper, 'Lots')
    await menuAction(wrapper.get('[data-test="phone-lot-1"]'), 'phone-lot-more', 'phone-lot-bids')
    const rows = page().findAll('[data-test="lot-bid"]')
    expect(rows[0]!.get('td').text()).toContain('elden ring pls')
    expect(rows[2]!.text()).not.toContain('No message')
  })

  it('adds a lot from the form behind "+", and has the table tools behind "⋯"', async () => {
    const { wrapper, api } = await mountBoard()
    await tab(wrapper, 'Lots')
    expect(has(wrapper, 'add-lot-form')).toBe(false)
    await wrapper.get('[data-test="phone-add-lot"]').trigger('click')
    await flushPromises()
    await page().get('input[data-test="add-lot-name"]').setValue('Silksong')
    await page().get('[data-test="add-lot-form"]').trigger('submit')
    await flushPromises()
    expect(page().find('[data-test="add-lot-form"]').exists()).toBe(false)
    expect(commands(api.requests)).toEqual([{ type: 'lot.add', payload: { name: 'Silksong' } }])
    expect(await menuItems(wrapper, 'tools-more')).toEqual([
      'tools-import',
      'tools-saves',
      'tools-export',
      'tools-clear',
    ])
    await menuAction(wrapper, 'tools-more', 'tools-import')
    expect(page().find('[data-test="import-file"]').exists()).toBe(true)
  })

  it('hotkeys open the tab they need', async () => {
    const { wrapper, api } = await mountBoard({ attach: true })
    hotkey('KeyN')
    await flushPromises()
    expect(openTab(wrapper)).toBe('Lots 4')
    expect(document.activeElement?.getAttribute('data-test')).toBe('add-lot-name')
    await closeSheet()
    hotkey('KeyQ')
    await flushPromises()
    expect(openTab(wrapper)).toBe('Bids 3')
    expect(page().find('[data-test="queue-add-form"]').exists()).toBe(true)
    await closeSheet()
    hotkey('KeyF')
    await flushPromises()
    expect(document.activeElement?.getAttribute('data-test')).toBe('phone-lot-search')
    ;(document.activeElement as HTMLElement).blur()
    hotkey('KeyS')
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'timer.pause', payload: {} }])
  })

  it('reads the log only once its tab is open', async () => {
    const { wrapper, api } = await mountBoard({
      routes: {
        'GET /api/v1/auctions/auc-1/events': () => json(200, { items: [], people: {}, lots: {} }),
      },
    })
    const asked = () => api.requests.filter((r) => r.url.includes('/events')).length
    expect(asked()).toBe(0)
    await tab(wrapper, 'Log')
    expect(asked()).toBe(1)
    expect(wrapper.get('[data-test="log-empty"]').isVisible()).toBe(true)
  })

  it('a deleted bid can be brought back from the message', async () => {
    const { wrapper, api } = await mountBoard()
    await bidAction(wrapper.get('[data-test="bid-card"]'), 'bid-delete')
    const toast = useToast().toasts.slice(-1)[0]
    expect(toast).toMatchObject({ message: 'Bid deleted.', actionLabel: 'Undo' })
    toast!.onAction!()
    await flushPromises()
    expect(commands(api.requests).map((c) => c.type)).toEqual(['queue.delete', 'undo'])
    expect(useToast().toasts.slice(-1)[0]?.message).toBe('The bid is back.')
  })

  it('names the type of a lot only when they differ', async () => {
    const lots = [lot('lot-1', 1, 'Hades', [bid('b-1', 10)]), lot('lot-2', 2, 'Celeste', [])]
    const same = await mountBoard({ state: state({ lots }) })
    await tab(same.wrapper, 'Lots')
    expect(same.wrapper.get('[data-test="phone-lot-1"]').find('.a-chip').exists()).toBe(false)
    const mixed = [lots[0]!, { ...lots[1]!, type: 'movies' }]
    const other = await mountBoard({ state: state({ lots: mixed }) })
    await tab(other.wrapper, 'Lots')
    expect(other.wrapper.get('[data-test="phone-lot-2"]').find('.a-chip').text()).toBe('Movies')
  })
})

describe('the board between the phone and the table', () => {
  it('has two columns with one line per lot, and End behind the header’s "⋯"', async () => {
    screen(1000)
    const s = sampleState()
    const { wrapper } = await mountBoard({ state: s })
    expect(has(wrapper, 'timer-panel')).toBe(true)
    expect(has(wrapper, 'phone-board')).toBe(false)
    expect(has(wrapper, 'lot-row')).toBe(false)
    expect(wrapper.findAll('article[data-lot-id]')).toHaveLength(4)
    expect(await menuItems(wrapper, 'top-more')).toEqual([
      'top-log',
      'top-new-auction',
      'auction-type',
      'top-end-auction',
    ])
    // Who added to a lot is behind the lot's own "⋯".
    expect(await menuItems(wrapper.get('[data-test="phone-lot-1"]'), 'phone-lot-more')).toContain(
      'phone-lot-people',
    )
  })

  it('takes a dragged bid on a card', async () => {
    screen(1000)
    const { wrapper, api } = await mountBoard()
    const dataTransfer = {
      types: ['application/x-auc-bid'],
      getData: () => 'q-3',
      dropEffect: 'none',
    }
    await wrapper.get('[data-test="phone-lot-2"]').trigger('drop', { dataTransfer })
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.place', payload: { bidId: 'q-3', lotId: 'lot-2' } },
    ])
  })
})
