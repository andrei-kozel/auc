import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { deferred, json, lastOf, stubLocalStorage } from '@/__tests__/fetchMock'
import { defaultSettings } from '@/features/settings/store'
import type { AuctionState, AuctionSummary } from '@/shared/api/contract'
import { bidAction, cleanup, commands, mountBoard, page } from './boardHarness'
import { bid, lot, meta, sampleState, state, timer } from '../__fixtures__/builders'
import { checkAmount } from '../amountInput'
import { resetLocalSettingsCache, useLocalSettings } from '@/features/settings/local'
import { useAuctionStore } from '../store'
import { emitAuctionAnnouncement } from '@/shared/api/ws'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

const hidden = {
  display: {
    showChances: true,
    hideAmounts: true,
    pinning: true,
    queueSort: 'oldest',
    lotSort: 'amount',
  },
}

function ended(winner = true) {
  const s = sampleState()
  s.auction = {
    ...s.auction,
    status: 'ended',
    endedAt: '2026-11-21T20:00:00Z',
    winner: winner
      ? { lotId: 'lot-1', lotName: 'Elden Ring', total: 7000, effective: 7000, method: 'topBid' }
      : { total: 0, effective: 0, method: 'none' },
  }
  return s
}

describe('timer (BUG-05)', () => {
  it('shows time’s up when the timer stopped at 0 after running (TimerEnded)', async () => {
    const s = sampleState()
    s.timer = timer({ state: 'stopped', remainingMs: 0, runMs: 600_000 })
    const { wrapper } = await mountBoard({ state: s })
    expect(wrapper.get('[data-test="timer-status"]').text()).toBe('Time’s up')
  })

  it('a reset (initial time) or a fresh timer is just stopped', async () => {
    const s = sampleState()
    s.timer = timer({ state: 'stopped', remainingMs: 600_000, runMs: 600_000 })
    const { wrapper } = await mountBoard({ state: s })
    expect(wrapper.get('[data-test="timer-status"]').text()).toBe('Stopped')
  })
})

describe('custom type labels (BUG-06)', () => {
  it('lot chips show the auction’s custom label, not the id', async () => {
    const s = state({
      seq: 3,
      auction: meta({ type: 'custom:board-games', typeLabel: 'Board games' }),
      lots: [
        lot('l1', 1, 'Catan', [bid('b1', 10)], { type: 'custom:board-games' }),
        lot('l2', 2, 'Dune', [bid('b2', 5)], { type: 'movies' }),
      ],
    })
    const { wrapper } = await mountBoard({ state: s })
    expect(wrapper.get('[data-test="lot-row"]').text()).toContain('Board games')
    expect(wrapper.get('[data-test="lot-row"]').text()).not.toContain('board-games')
  })

  /** The auction went from one custom type to another; its first lot keeps the former type. */
  const retyped = (viewer?: AuctionState['viewer']) =>
    state({
      seq: 3,
      auction: meta({ type: 'custom:c-2', typeLabel: 'Board games' }),
      lots: [lot('l1', 1, 'Catan', [bid('b1', 10)], { type: 'custom:type-4' })],
      ...(viewer ? { viewer } : {}),
    })
  const type = (wrapper: Awaited<ReturnType<typeof mountBoard>>['wrapper']) =>
    wrapper.get('[data-test="lot-row"] .a-chip')

  it('a lot of a former type has the name from the streamer’s settings, in full as its title', async () => {
    const { wrapper } = await mountBoard({
      state: retyped(),
      settings: { auctionTypes: [{ id: 'type-4', name: 'Puzzles' }] },
    })
    expect(type(wrapper).text()).toBe('Puzzles')
    expect(type(wrapper).attributes('title')).toBe('Puzzles')
  })

  it('a former type nobody can name is "Other", never its id', async () => {
    const { wrapper } = await mountBoard({ state: retyped() })
    expect(type(wrapper).text()).toBe('Other')
  })

  it('a moderator’s own type with the same id does not name the streamer’s lot', async () => {
    const { wrapper } = await mountBoard({
      state: retyped({ role: 'moderator', permissions: [] }),
      settings: { auctionTypes: [{ id: 'type-4', name: 'My own type' }] },
    })
    expect(type(wrapper).text()).toBe('Other')
  })
})

describe('another tab created an auction (BUG-07)', () => {
  const next: AuctionSummary = {
    id: 'auc-2',
    name: 'Saturday',
    type: 'games',
    typeLabel: '',
    status: 'live',
    createdAt: '2026-11-21T21:00:00Z',
  }

  it('follows the new live auction when the server announces it', async () => {
    const first = ended()
    let calls = 0
    const { fake } = await mountBoard({
      state: first,
      routes: {
        'GET /api/v1/auctions/current': () => {
          calls += 1
          return calls === 1
            ? json(200, {
                auction: { ...next, id: 'auc-1', name: first.auction.name, status: 'live' },
              })
            : json(200, { auction: next })
        },
      },
    })
    expect(useAuctionStore().phase).toBe('ended')
    emitAuctionAnnouncement({ auctionId: 'auc-2', status: 'live' })
    await flushPromises()
    expect(fake.subscriptions.has('auc-2')).toBe(true)
    expect(useAuctionStore().current?.id).toBe('auc-2')
  })

  it('ignores announcements about the auction it already shows', async () => {
    const { fake } = await mountBoard()
    emitAuctionAnnouncement({ auctionId: 'auc-1', status: 'live' })
    emitAuctionAnnouncement({ auctionId: 'auc-9', status: 'ended' })
    await flushPromises()
    expect([...fake.subscriptions.keys()]).toEqual(['auc-1'])
  })
})

describe('long names (BUG-08)', () => {
  it('the name cell carries the full name as a title', async () => {
    const long = 'x'.repeat(200)
    const { wrapper } = await mountBoard({
      state: state({ seq: 2, lots: [lot('l1', 1, long, [bid('b1', 1)])] }),
    })
    expect(wrapper.get('[data-test="lot-name"]').attributes('title')).toBe(long)
  })
})

describe('bids dialog focus (BUG-10)', () => {
  it('keeps focus in the dialog after a bid is removed', async () => {
    const { wrapper, fake } = await mountBoard()
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="lot-actions"]').trigger('click')
    await page()
      .findAll('button')
      .find((b) => b.text() === 'Bids…')!
      .trigger('click')
    await flushPromises()
    const remove = document.querySelectorAll<HTMLButtonElement>('[data-test="lot-bid-remove"]')[0]!
    remove.focus()
    fake.events('auc-1', [
      {
        seq: 13,
        type: 'BidRemoved',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'bid.remove', bidId: 'b-1' }],
      },
    ])
    await flushPromises()
    const dialog = document.querySelector('[role="dialog"][aria-modal="true"]')!
    expect(dialog.contains(document.activeElement)).toBe(true)
  })
})

describe('split target deleted elsewhere (BUG-11)', () => {
  it('marks the row and disables Apply', async () => {
    const s = state({
      seq: 5,
      lots: [lot('a', 1, 'Game A', [bid('b1', 10)]), lot('b', 2, 'Game B')],
      pending: [bid('q1', 100, { message: '30 Game A, 70 Game B', fromQueue: true })],
    })
    const { wrapper, fake } = await mountBoard({ state: s })
    await bidAction(wrapper, 'bid-split')
    await flushPromises()
    const apply = document.querySelector<HTMLButtonElement>('[data-test="split-apply"]')!
    expect(apply.disabled).toBe(false)
    fake.events('auc-1', [
      {
        seq: 6,
        type: 'LotDeleted',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'lot.remove', lotId: 'b' }],
      },
    ])
    await flushPromises()
    expect(apply.disabled).toBe(true)
    expect(document.body.textContent).toContain('This lot was deleted. Pick another one.')
  })
})

describe('hide amounts hides standings (BUG-12)', () => {
  it('masks chances and bars', async () => {
    const { wrapper } = await mountBoard({ settings: hidden })
    expect(wrapper.findAll('[data-test="lot-chance"]').map((c) => c.text())).toEqual([
      '•••',
      '•••',
      '•••',
      '•••',
    ])
    expect(wrapper.find('.lot-row__bar').exists()).toBe(false)
  })
})

describe('ended board (BUG-13)', () => {
  it('no live pill, no import or saves; export stays', async () => {
    const { wrapper } = await mountBoard({ state: ended() })
    expect(wrapper.get('[data-test="board-ended"]').text()).toContain(
      'This auction has ended. Winner: Elden Ring with 7,000 pts.',
    )
    expect(wrapper.find('[data-test="connection-pill"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="tools-import"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="tools-saves"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="tools-export"]').exists()).toBe(true)
  })

  it('“no winner” is not styled as a success', async () => {
    const { wrapper } = await mountBoard({ state: ended(false) })
    const banner = wrapper.get('[data-test="board-ended"]')
    expect(banner.classes()).not.toContain('a-banner--success')
    expect(banner.text()).toContain('Ended without a winner.')
  })
})

describe('end auction needs an empty queue (product rule)', () => {
  it('blocks ending while bids wait and offers to go to the queue', async () => {
    const { wrapper, api } = await mountBoard()
    await wrapper.get('[data-test="top-end-auction"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-test="end-queue"]')?.textContent).toContain(
      '3 bids are still waiting in the queue: place or delete them first.',
    )
    expect(document.querySelector<HTMLButtonElement>('[data-test="end-confirm"]')?.disabled).toBe(
      true,
    )
    document.querySelector<HTMLButtonElement>('[data-test="end-go-queue"]')?.click()
    await flushPromises()
    expect(document.querySelector('[data-test="end-queue"]')).toBeNull()
    expect(commands(api.requests)).toEqual([])
  })

  it('maps a server queue_not_empty refusal (a bid arrived meanwhile)', async () => {
    const empty = state({ seq: 4, lots: [lot('a', 1, 'A', [bid('b1', 100)])] })
    const { wrapper } = await mountBoard({
      state: empty,
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          json(409, { code: 'queue_not_empty', message: 'x', count: 1 }),
      },
    })
    await wrapper.get('[data-test="top-end-auction"]').trigger('click')
    await flushPromises()
    document
      .querySelector('[data-test="end-auction-form"]')
      ?.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe(
      'Bids are still waiting in the queue: place or delete them first.',
    )
    expect(document.querySelector('[data-test="end-queue"]')?.textContent).toContain(
      '1 bid is still waiting in the queue',
    )
  })
})

describe('small things (BUG-14 and open questions)', () => {
  const t = (key: string, named?: Record<string, unknown>) =>
    `${key}${named ? JSON.stringify(named) : ''}`

  it('negative amounts say so; the maximum is formatted', () => {
    expect(checkAmount('-5', t, { min: 1 }).error).toBe('lots.amountPositive')
    expect(checkAmount('-5', t, { min: 0 }).error).toBe('lots.amountNotNegative')
    const big = checkAmount('2000000000', t, { min: 1, num: (n) => n.toLocaleString('en') })
    expect(big.error).toBe('lots.amountTooLarge{"max":"1,000,000,000"}')
  })

  it('hotkey changes made in another tab are picked up (storage event)', () => {
    stubLocalStorage()
    resetLocalSettingsCache()
    const { hotkeys } = useLocalSettings()
    localStorage.setItem('auc.hotkeys', JSON.stringify({ timerToggle: 'Alt+P' }))
    window.dispatchEvent(new StorageEvent('storage', { key: 'auc.hotkeys' }))
    expect(hotkeys.value.timerToggle).toBe('Alt+P')
  })

  it('a lot being renamed stays visible when it stops matching the search', async () => {
    const { wrapper } = await mountBoard()
    await wrapper.get('input[data-test="lot-search"]').setValue('elden')
    const row = wrapper.get('[data-test="lot-row"]')
    await row.get('[data-test="lot-rename"]').trigger('click')
    await wrapper.get('input[data-test="lot-search"]').setValue('hades')
    await flushPromises()
    const rows = wrapper.findAll('[data-test="lot-row"]')
    expect(rows.some((r) => r.find('form').exists())).toBe(true)
  })
})

describe('QA round 2', () => {
  it('N1: the queue message agrees in number (it/them)', async () => {
    const one = state({
      seq: 4,
      lots: [lot('a', 1, 'A', [bid('b1', 100)])],
      pending: [bid('q1', 5, { fromQueue: true })],
    })
    const { wrapper } = await mountBoard({ state: one })
    await wrapper.get('[data-test="top-end-auction"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-test="end-queue"]')?.textContent).toContain(
      '1 bid is still waiting in the queue: place or delete it first.',
    )
  })

  it('N2: a refused bid removal keeps focus on its button in the dialog', async () => {
    const { wrapper } = await mountBoard({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () => json(409, { code: 'conflict', message: 'x' }),
      },
    })
    document.body.append(wrapper.element)
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="lot-actions"]').trigger('click')
    await page()
      .findAll('button')
      .find((b) => b.text() === 'Bids…')!
      .trigger('click')
    await flushPromises()
    const remove = document.querySelectorAll<HTMLButtonElement>('[data-test="lot-bid-remove"]')[2]!
    remove.focus()
    remove.click()
    await flushPromises()
    expect(document.activeElement).toBe(remove)
    expect(remove.disabled).toBe(false)
    expect(lastOf(useToast().toasts)?.message).toBe(
      'Removing this bid would make the lot’s total negative.',
    )
  })

  it('BUG-12: fixed-width masks; end dialog hides chances; New total not prefilled', async () => {
    const { wrapper } = await mountBoard({ settings: hidden })
    expect(wrapper.findAll('[data-test="lot-total"]').map((n) => n.text())).toEqual([
      '•••••',
      '•••••',
      '•••••',
      '•••••',
    ])
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="lot-actions"]').trigger('click')
    await flushPromises()
    expect(
      (page().get('[data-test="lot-set-amount"] input').element as HTMLInputElement).value,
    ).toBe('')
  })

  it('BUG-12: the end dialog masks amounts and chances', async () => {
    const s = state({ seq: 4, lots: [lot('a', 1, 'A', [bid('b1', 100)])] })
    const { wrapper } = await mountBoard({ state: s, settings: hidden })
    await wrapper.get('[data-test="top-end-auction"]').trigger('click')
    await flushPromises()
    const option = document.querySelector('[data-test="end-option"]')?.textContent ?? ''
    expect(option).not.toMatch(/\d/)
    expect(option).toContain('•••••')
  })

  it('the queue list scrolls inside its panel (header and sort stay outside)', async () => {
    const { wrapper } = await mountBoard()
    const scroller = wrapper.get('[data-test="queue-scroll"]')
    expect(scroller.find('[data-test="bid-card"]').exists()).toBe(true)
    expect(scroller.find('[data-test="queue-sort"]').exists()).toBe(false)
  })
})

describe('hide amounts covers every dialog and label (M1 review H9)', () => {
  const save = (id: string, name: string, kind: string) => ({
    id,
    kind,
    name,
    auctionType: 'games',
    typeLabel: '',
    lotCount: 2,
    total: 18_600,
    createdAt: '2026-11-21T18:00:00Z',
    updatedAt: '2026-11-21T18:00:00Z',
  })

  it('the lock popover starts empty and its label names no percentage', async () => {
    const s = sampleState()
    s.lots[1] = { ...s.lots[1]!, lockedBp: 2500 }
    const { wrapper } = await mountBoard({ state: s, settings: hidden })
    const triggers = wrapper.findAll('[data-test="lot-lock"]')
    for (const trigger of triggers) expect(trigger.attributes('aria-label')).not.toMatch(/\d/)
    for (const trigger of triggers) {
      await trigger.trigger('click')
      await flushPromises()
      const input = page().get('input[data-test="lock-percent"]').element as HTMLInputElement
      expect(input.value).toBe('')
      await trigger.trigger('click')
      await flushPromises()
    }
  })

  it('without hiding, the lock popover still offers the current chance', async () => {
    const { wrapper } = await mountBoard()
    await wrapper.findAll('[data-test="lot-lock"]')[0]!.trigger('click')
    await flushPromises()
    const input = page().get('input[data-test="lock-percent"]').element as HTMLInputElement
    expect(input.value).toMatch(/^\d+(\.\d+)?$/)
  })

  it('save totals are masked, the autosave of the blind table too', async () => {
    const { wrapper } = await mountBoard({
      settings: hidden,
      routes: {
        'GET /api/v1/saves': () =>
          json(200, {
            items: [save('s1', 'Friday', 'named'), save('auto', 'Autosave', 'autosave')],
          }),
      },
    })
    await wrapper.get('[data-test="tools-saves"]').trigger('click')
    await flushPromises()
    const items = [...document.querySelectorAll('[data-test="save-item"]')]
    expect(items).toHaveLength(2)
    for (const item of items) {
      expect(item.textContent).toContain('•••••')
      expect(item.textContent).not.toContain('18,600')
    }
  })

  it('the import preview masks amounts', async () => {
    const { wrapper } = await mountBoard({ settings: hidden })
    await wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    ;[...document.querySelectorAll<HTMLElement>('[role="tab"]')]
      .find((t) => t.textContent?.trim() === 'Pasted list')
      ?.click()
    await flushPromises()
    const list = document.querySelector<HTMLTextAreaElement>('textarea[data-test="import-list"]')!
    list.value = 'Elden Ring, 1 500\nHades II, 700'
    list.dispatchEvent(new Event('input'))
    await flushPromises()
    const preview = document.querySelector('[data-test="import-preview"]')?.textContent ?? ''
    expect(preview).toContain('2 lots')
    expect(preview).not.toMatch(/1,500|2,200|700/)
  })

  it('a CSV file read while hidden stays out of the visible text box (QA BUG-B)', async () => {
    const { wrapper } = await mountBoard({ settings: hidden })
    await wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    ;[...document.querySelectorAll<HTMLElement>('[role="tab"]')]
      .find((t) => t.textContent?.trim() === 'CSV')
      ?.click()
    await flushPromises()
    const input = document.querySelector<HTMLInputElement>('[data-test="import-csv-file"]')!
    Object.defineProperty(input, 'files', {
      value: [new File(['name,cost\nElden Ring,1500\nHades,700'], 'lots.csv')],
    })
    input.dispatchEvent(new Event('change'))
    await vi.waitFor(() =>
      expect(document.querySelector('[data-test="import-csv-loaded"]')).not.toBeNull(),
    )
    const box = document.querySelector<HTMLTextAreaElement>('textarea[data-test="import-csv"]')!
    expect(box.value).toBe('')
    expect(document.querySelector('[data-test="import-csv-loaded"]')?.textContent).toContain(
      'lots.csv (3 rows)',
    )
    const dialog = document.querySelector('[role="dialog"]')?.textContent ?? ''
    expect(dialog).not.toMatch(/1500|1,500|700/)
    expect(document.querySelector('[data-test="import-preview"]')?.textContent).toContain('2 lots')
  })

  it('queued bids keep the amount out of their label, the place menu and drag data', async () => {
    const { wrapper } = await mountBoard({ settings: hidden })
    const card = wrapper.findAll('[data-test="bid-card"]')[0]!
    expect(card.attributes('aria-label')).toBe('Bid from night_owl_ru')
    expect(card.get('[data-test="bid-more"]').attributes('aria-label')).not.toMatch(/\d/)
    await bidAction(card, 'bid-place')
    await flushPromises()
    const dialog = document.querySelector('[role="dialog"]')
    expect(dialog?.querySelector('h2')?.textContent).toBe(
      'Place the bid from night_owl_ru in a lot',
    )
    const data = new Map<string, string>()
    const event = new Event('dragstart', { bubbles: true }) as DragEvent
    Object.defineProperty(event, 'dataTransfer', {
      value: {
        setData: (type: string, value: string) => data.set(type, value),
        effectAllowed: 'none',
      },
    })
    card.element.dispatchEvent(event)
    expect(data.get('text/plain')).toBe('night_owl_ru')
  })
})

describe('board state across auctions and endings (M1 review M28, L36)', () => {
  const next: AuctionSummary = {
    id: 'auc-2',
    name: 'Saturday',
    type: 'games',
    typeLabel: '',
    status: 'live',
    createdAt: '2026-11-21T21:00:00Z',
  }
  const endedOp = (seq: number) => ({
    seq,
    type: 'AuctionEnded',
    at: '',
    actor: { kind: 'streamer' as const },
    ops: [
      {
        op: 'auction' as const,
        auction: meta({ status: 'ended', endedAt: '2026-11-21T20:00:00Z' }),
      },
    ],
  })

  it('a new auction closes dialogs, clears the search and the clear-all confirmation', async () => {
    let calls = 0
    const { wrapper, fake } = await mountBoard({
      routes: {
        'GET /api/v1/auctions/current': () => {
          calls += 1
          return calls === 1
            ? json(200, {
                auction: { ...next, id: 'auc-1', name: 'Friday games night' },
              })
            : json(200, { auction: next })
        },
      },
    })
    await wrapper.get('input[data-test="lot-search"]').setValue('elden')
    await wrapper.get('[data-test="tools-clear"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-test="clear-confirm"]')).not.toBeNull()
    emitAuctionAnnouncement({ auctionId: 'auc-2', status: 'live' })
    await flushPromises()
    expect(useAuctionStore().current?.id).toBe('auc-2')
    expect(document.querySelector('[data-test="clear-confirm"]')).toBeNull()
    const second = sampleState()
    second.auction = meta({ id: 'auc-2', name: 'Saturday' })
    fake.snapshot('auc-2', second)
    await flushPromises()
    expect((wrapper.get('input[data-test="lot-search"]').element as HTMLInputElement).value).toBe(
      '',
    )
  })

  it('a save name taken in another tab still offers the overwrite (M28)', async () => {
    let lists = 0
    const save = {
      id: 's9',
      kind: 'named',
      name: 'Friday',
      auctionType: 'games',
      typeLabel: '',
      lotCount: 1,
      total: 1,
      createdAt: '2026-11-21T18:00:00Z',
      updatedAt: '2026-11-21T18:00:00Z',
    }
    const { wrapper } = await mountBoard({
      routes: {
        'GET /api/v1/saves': () => json(200, { items: (lists += 1) === 1 ? [] : [save] }),
        'POST /api/v1/saves': () => json(409, { code: 'save_name_taken', message: 'x' }),
      },
    })
    await wrapper.get('[data-test="tools-saves"]').trigger('click')
    await flushPromises()
    const input = document.querySelector<HTMLInputElement>('[data-test="save-create"] input')!
    input.value = 'friday'
    input.dispatchEvent(new Event('input'))
    document
      .querySelector('[data-test="save-create"]')
      ?.dispatchEvent(new Event('submit', { cancelable: true }))
    await flushPromises()
    expect(document.querySelector('[data-test="save-overwrite-taken"]')?.textContent).toContain(
      'Friday',
    )
  })

  it('the import dialog forgets a too-big file when reopened (M28)', async () => {
    const { wrapper } = await mountBoard()
    await wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    const input = document.querySelector<HTMLInputElement>('[data-test="import-file"]')!
    const file = new File(['{}'], 'big.json')
    Object.defineProperty(file, 'size', { value: 3 * 1024 * 1024 })
    Object.defineProperty(input, 'files', { value: [file], configurable: true })
    input.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(document.querySelector('[data-test="import-too-big"]')).not.toBeNull()
    ;(document.querySelector('[data-test="modal-close"]') as HTMLButtonElement).click()
    await flushPromises()
    await wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    expect(document.querySelector('[data-test="import-too-big"]')).toBeNull()
  })

  it('an ending closes inline rename and timer forms (L36)', async () => {
    const { wrapper, fake } = await mountBoard()
    await wrapper.get('[data-test="auction-rename"]').trigger('click')
    await wrapper.findAll('[data-test="lot-rename"]')[0]!.trigger('click')
    await wrapper.get('[data-test="timer-digits"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="auction-rename-form"]').exists()).toBe(true)
    expect(wrapper.find('.lot-row__rename').exists()).toBe(true)
    expect(wrapper.find('[data-test="timer-edit"]').exists()).toBe(true)
    fake.events('auc-1', [endedOp(13)])
    await flushPromises()
    expect(wrapper.find('[data-test="auction-rename-form"]').exists()).toBe(false)
    expect(wrapper.find('.lot-row__rename').exists()).toBe(false)
    expect(wrapper.find('[data-test="timer-edit"]').exists()).toBe(false)
  })

  it('the timer field does not ask for a digits-only keyboard (L36)', async () => {
    const { wrapper } = await mountBoard()
    await wrapper.get('[data-test="timer-digits"]').trigger('click')
    await flushPromises()
    expect(wrapper.get('[data-test="timer-edit"] input').attributes('inputmode')).toBeUndefined()
  })

  it('Escape and Cancel give focus back to the control that opened the form (nit)', async () => {
    const { wrapper } = await mountBoard()
    document.body.append(wrapper.element)
    await wrapper.get('[data-test="auction-rename"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-test="auction-rename-form"]').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('[data-test="auction-rename"]').element)

    await wrapper.findAll('[data-test="lot-rename"]')[0]!.trigger('click')
    await flushPromises()
    await wrapper.get('.lot-row__rename').trigger('keydown', { key: 'Escape' })
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.findAll('[data-test="lot-rename"]')[0]!.element)

    await wrapper.get('[data-test="timer-digits"]').trigger('click')
    await flushPromises()
    const cancel = wrapper
      .findAll('[data-test="timer-edit"] button')
      .find((b) => b.text() === 'Cancel')!
    await cancel.trigger('click')
    await flushPromises()
    expect(document.activeElement).toBe(wrapper.get('[data-test="timer-digits"]').element)
  })
})

describe('focus after deleting a lot from its own menu (review follow-up to M27)', () => {
  it('moves focus to the row now in its place, not to the page', async () => {
    const { wrapper, fake } = await mountBoard({
      settings: {
        display: {
          showChances: true,
          hideAmounts: false,
          pinning: false,
          queueSort: 'oldest',
          lotSort: 'number',
        },
      },
    })
    document.body.append(wrapper.element)
    const rows = () => wrapper.findAll('[data-test="lot-row"]')
    const trigger = rows()[1]!.get('[data-test="lot-actions"]').element as HTMLButtonElement
    trigger.focus()
    trigger.click()
    await flushPromises()
    const panel = document.querySelector<HTMLElement>('[role="dialog"][data-owner]')!
    expect(panel.contains(document.activeElement)).toBe(true)
    // The delete's WebSocket event arrives before the HTTP reply closes the menu.
    fake.events('auc-1', [
      {
        seq: 13,
        type: 'LotDeleted',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'lot.remove', lotId: 'lot-2' }],
      },
    ])
    await flushPromises()
    expect(document.activeElement).not.toBe(document.body)
    expect(rows()[1]!.element.contains(document.activeElement)).toBe(true)
    expect(rows()[1]!.attributes('data-lot-id')).toBe('lot-3')
  })
})

describe('amounts stay hidden until the settings are known (review)', () => {
  it('a board whose settings failed to load masks amounts and chances', async () => {
    const { wrapper } = await mountBoard({
      routes: { 'GET /api/v1/settings': () => json(503, { code: 'unavailable', message: 'x' }) },
    })
    expect(wrapper.findAll('[data-test="lot-total"]').map((n) => n.text())).toEqual([
      '•••••',
      '•••••',
      '•••••',
      '•••••',
    ])
    expect(wrapper.findAll('[data-test="lot-chance"]').every((c) => c.text() === '•••')).toBe(true)
  })

  it('explains the masking and retries the settings (review)', async () => {
    let fail = true
    const { wrapper } = await mountBoard({
      routes: {
        'GET /api/v1/settings': () =>
          fail ? json(503, { code: 'unavailable', message: 'x' }) : json(200, defaultSettings()),
      },
    })
    expect(wrapper.get('[data-test="settings-failed"]').text()).toContain(
      'amounts and chances stay hidden',
    )
    fail = false
    await wrapper.get('[data-test="settings-failed"] button').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="settings-failed"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-test="lot-total"]')[0]?.text()).not.toBe('•••••')
  })

  it('shows them once the settings say amounts are visible', async () => {
    const settings = deferred<Response>()
    const { wrapper } = await mountBoard({
      routes: { 'GET /api/v1/settings': () => settings.promise },
    })
    expect(wrapper.findAll('[data-test="lot-total"]')[0]?.text()).toBe('•••••')
    settings.resolve(json(200, defaultSettings()))
    await flushPromises()
    expect(wrapper.findAll('[data-test="lot-total"]')[0]?.text()).not.toBe('•••••')
  })
})
