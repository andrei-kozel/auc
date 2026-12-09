import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { json, lastOf, type Handler } from '@/__tests__/fetchMock'
import { disposeStores } from '@/__tests__/pinia'
import type { AuctionState, Bid } from '@/shared/api/contract'
import { cleanup, commands, mountBoard, page } from './boardHarness'
import { bid, lot, meta, state } from '../__fixtures__/builders'
import { fromState } from '../ops'
import { affectedPaid, paidCountOf } from '../paidBids'
import { usePaidPromptStore } from '../usePaidRemoval'

afterEach(() => {
  cleanup()
  disposeStores()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  useToast().clearAll()
})

/** A channel-point bid (one record, or one part of a split redemption). */
function paid(id: string, amount: number, nickname: string, overrides: Partial<Bid> = {}): Bid {
  return bid(id, amount, {
    nickname,
    participantId: `p-${nickname}`,
    source: 'twitch',
    fromQueue: true,
    placedBy: 'auto',
    redemptionId: overrides.redemptionId ?? `r-${id}`,
    ...overrides,
  })
}

/**
 * Lot 1 holds a manual bid, a whole paid bid and part one of a split redemption; lot 2 holds
 * part two; lot 3 only manual bids; the queue holds a paid and a manual bid.
 */
function paidState(): AuctionState {
  return state({
    seq: 20,
    lots: [
      lot('lot-1', 1, 'Elden Ring', [
        bid('m-1', 300),
        paid('t-1', 500, 'viewer_one'),
        paid('t-2a', 600, 'kira_m', { redemptionId: 'r-split', splitGroupId: 'r-split' }),
      ]),
      lot('lot-2', 2, 'Hades II', [
        paid('t-2b', 400, 'kira_m', { redemptionId: 'r-split', splitGroupId: 'r-split' }),
      ]),
      lot('lot-3', 3, 'Frieren', [bid('m-2', 1000)]),
    ],
    pending: [
      paid('q-paid', 1000, 'night_owl_ru', { message: 'Silksong' }),
      bid('q-manual', 200, { fromQueue: true, nickname: 'pixel_pete' }),
    ],
  })
}

describe('affected paid set (m3-design §2.2)', () => {
  const live = fromState(paidState())

  it('one queued paid bid is the whole redemption; a manual one is nothing', () => {
    expect(affectedPaid(live, { kind: 'queueBid', bidId: 'q-paid' })).toMatchObject({
      count: 1,
      points: 1000,
      wholeAction: false,
      redemptions: [{ nickname: 'night_owl_ru', points: 1000, parts: 1, refundable: true }],
    })
    expect(affectedPaid(live, { kind: 'queueBid', bidId: 'q-manual' }).count).toBe(0)
  })

  it('removing one part of a split bid takes all its parts, in any lot', () => {
    expect(affectedPaid(live, { kind: 'lotBid', lotId: 'lot-2', bidId: 't-2b' })).toMatchObject({
      count: 1,
      points: 1000,
      redemptions: [{ key: 'r-split', nickname: 'kira_m', parts: 2 }],
    })
    expect(affectedPaid(live, { kind: 'lotBid', lotId: 'lot-1', bidId: 'm-1' }).count).toBe(0)
  })

  it('deleting a lot: every redemption with a part in it; the whole action counts', () => {
    expect(affectedPaid(live, { kind: 'lot', lotId: 'lot-1' })).toMatchObject({
      count: 2,
      points: 1500,
      wholeAction: true,
    })
    // Paid bids only: the lot itself still goes, so the whole action can't be undone either.
    expect(affectedPaid(live, { kind: 'lot', lotId: 'lot-2' })).toMatchObject({
      count: 1,
      points: 1000,
      wholeAction: true,
    })
    expect(affectedPaid(live, { kind: 'lot', lotId: 'lot-3' })).toMatchObject({
      count: 0,
      wholeAction: true,
    })
  })

  it('clear and replace: redemptions with a part in any lot; the queue is not touched', () => {
    for (const kind of ['clear', 'replace'] as const)
      expect(affectedPaid(live, { kind })).toMatchObject({
        count: 2,
        points: 1500,
        wholeAction: true,
      })
  })

  it('counts paid records per lot for the lot marker', () => {
    expect(live.lotOrder.map((id) => paidCountOf(live.lots[id]!))).toEqual([2, 1, 0])
  })

  it('without redemptionId, split parts still group by their split group', () => {
    const old = paidState()
    for (const l of old.lots) for (const b of l.bids) delete (b as Bid).redemptionId
    const result = affectedPaid(fromState(old), { kind: 'lotBid', lotId: 'lot-1', bidId: 't-2a' })
    expect(result.redemptions[0]).toMatchObject({ parts: 2, points: 1000 })
  })
})

async function board(
  options: { routes?: Record<string, Handler>; hideAmounts?: boolean; attach?: boolean } = {},
) {
  const settings = options.hideAmounts
    ? {
        display: {
          showChances: true,
          hideAmounts: true,
          pinning: true,
          queueSort: 'oldest',
          lotSort: 'number',
        },
      }
    : {
        display: {
          showChances: true,
          hideAmounts: false,
          pinning: true,
          queueSort: 'oldest',
          lotSort: 'number',
        },
      }
  return mountBoard({
    state: paidState(),
    settings,
    routes: options.routes,
    attach: options.attach,
  })
}

const dialog = () => page().find('[data-test="paid-dialog"]')
const summary = () => page().get('[data-test="paid-summary"]').text()

async function click(selector: string) {
  await page().get(selector).trigger('click')
  await flushPromises()
}

type Board = Awaited<ReturnType<typeof board>>

function queueCard(wrapper: Board['wrapper'], nickname: string) {
  const card = wrapper.findAll('[data-test="bid-card"]').find((c) => c.text().includes(nickname))
  if (!card) throw new Error(`no card of ${nickname}`)
  return card
}

async function openLotMenu(wrapper: Board['wrapper'], name: string) {
  const row = wrapper.findAll('[data-test="lot-row"]').find((r) => r.text().includes(name))
  if (!row) throw new Error(`no lot ${name}`)
  await row.get('[data-test="lot-actions"]').trigger('click')
  await flushPromises()
}

describe('PaidBidsDialog (M3-05)', () => {
  it('delete a queued paid bid → Refund points sends paidBids=refund', async () => {
    const { wrapper, api, router } = await board()
    await queueCard(wrapper, 'night_owl_ru').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    expect(dialog().exists()).toBe(true)
    expect(page().text()).toContain('Delete a channel-point bid?')
    expect(summary()).toBe('night_owl_ru’s bid of 1,000 points leaves the auction.')
    expect(page().get('[data-test="paid-final"]').text()).toBe(
      'This can’t be undone — Twitch is updated now.',
    )
    expect(page().find('[data-test="paid-whole"]').exists()).toBe(false)
    expect(commands(api.requests)).toEqual([])

    await click('[data-test="paid-refund"]')
    expect(commands(api.requests)).toEqual([
      { type: 'queue.delete', payload: { bidId: 'q-paid', paidBids: 'refund' } },
    ])
    expect(dialog().exists()).toBe(false)
    // A refund is a request to Twitch (it may have been settled there already, QA-8): the toast
    // says so and links to the result.
    const toast = lastOf(useToast().toasts)
    expect(toast?.message).toBe('Removed 1 bid and asked Twitch to refund it.')
    expect(toast?.actionLabel).toBe('See result')
    toast?.onAction?.()
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/redemptions?tab=recent')
  })

  it('Cancel changes nothing', async () => {
    const { wrapper, api } = await board()
    await queueCard(wrapper, 'night_owl_ru').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    await click('[data-test="paid-cancel"]')
    expect(dialog().exists()).toBe(false)
    expect(commands(api.requests)).toEqual([])
  })

  it('a manual queued bid is deleted at once, as before', async () => {
    const { wrapper, api } = await board()
    await queueCard(wrapper, 'pixel_pete').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    expect(dialog().exists()).toBe(false)
    expect(commands(api.requests)).toEqual([
      { type: 'queue.delete', payload: { bidId: 'q-manual' } },
    ])
  })

  it('remove one part of a split bid from a lot: "all 2 parts", Remove without refund', async () => {
    const { wrapper, api } = await board()
    await openLotMenu(wrapper, 'Hades II')
    const bidsButton = page()
      .findAll('button')
      .find((b) => b.text() === 'Bids…')
    await bidsButton?.trigger('click')
    await flushPromises()
    await click('[data-test="lot-bid-remove"]')
    expect(page().text()).toContain('Remove a channel-point bid?')
    expect(summary()).toBe(
      'kira_m’s bid of 1,000 points leaves the auction.It was split, so all 2 parts are removed.',
    )
    await click('[data-test="paid-accept"]')
    expect(commands(api.requests)).toEqual([
      { type: 'bid.remove', payload: { lotId: 'lot-2', bidId: 't-2b', paidBids: 'accept' } },
    ])
    expect(lastOf(useToast().toasts)?.message).toBe('1 bid removed without refund.')
  })

  it('delete a lot with paid and manual bids: the dialog is the confirmation', async () => {
    const { wrapper, api } = await board()
    await openLotMenu(wrapper, 'Elden Ring')
    await click('[data-test="lot-delete"]')
    expect(page().text()).toContain('Delete Elden Ring?')
    expect(summary()).toBe('2 Twitch channel-point bids (1,500 points) leave the auction.')
    expect(page().get('[data-test="paid-whole"]').text()).toBe('The whole action can’t be undone.')
    await click('[data-test="paid-cancel"]')
    expect(commands(api.requests)).toEqual([])

    await openLotMenu(wrapper, 'Elden Ring')
    await click('[data-test="lot-delete"]')
    await click('[data-test="paid-refund"]')
    expect(commands(api.requests)).toEqual([
      { type: 'lot.delete', payload: { lotId: 'lot-1', paidBids: 'refund' } },
    ])
  })

  it('a lot with only manual bids keeps the two-step confirm and sends no choice', async () => {
    const { wrapper, api } = await board()
    await openLotMenu(wrapper, 'Frieren')
    await click('[data-test="lot-delete"]')
    expect(dialog().exists()).toBe(false)
    await click('[data-test="lot-delete"]')
    expect(commands(api.requests)).toEqual([{ type: 'lot.delete', payload: { lotId: 'lot-3' } }])
  })

  it('clear all with paid bids: no undo toast afterwards', async () => {
    const { wrapper, api } = await board()
    await wrapper.get('[data-test="tools-clear"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="clear-confirm"]').exists()).toBe(false)
    expect(page().text()).toContain('Clear all lots?')
    await click('[data-test="paid-accept"]')
    expect(commands(api.requests)).toEqual([
      { type: 'lots.clear', payload: { paidBids: 'accept' } },
    ])
    const toast = lastOf(useToast().toasts)
    expect(toast?.message).toBe('All lots cleared. 2 bids removed without refund.')
    expect(toast?.actionLabel).toBeUndefined()
  })

  it('load a save replacing the table asks; appending does not', async () => {
    const save = {
      id: 's1',
      kind: 'named',
      name: 'Friday',
      auctionType: 'games',
      typeLabel: '',
      lotCount: 1,
      total: 100,
      createdAt: '2026-11-21T18:00:00Z',
      updatedAt: '2026-11-21T18:00:00Z',
    }
    const { wrapper, api, router } = await board({
      routes: {
        'GET /api/v1/saves': () => json(200, { items: [save] }),
        'GET /api/v1/saves/s1': () => json(200, { ...save, lots: [{ name: 'A', amount: 100 }] }),
      },
    })
    await wrapper.get('[data-test="tools-saves"]').trigger('click')
    await flushPromises()
    await click('[data-test="save-load"]')
    await click('[data-test="save-load-replace"]')
    expect(page().text()).toContain('Replace the lot table?')
    await click('[data-test="paid-refund"]')
    expect(commands(api.requests)).toEqual([
      {
        type: 'lots.replace',
        payload: {
          mode: 'replace',
          reason: 'load',
          sourceName: 'Friday',
          lots: [{ name: 'A', amount: 100 }],
          paidBids: 'refund',
        },
      },
    ])
    const toast = lastOf(useToast().toasts)
    expect(toast?.message).toBe('Loaded “Friday”. Removed 2 bids and asked Twitch to refund them.')
    // The refund links to its result, as for a single bid (review L30).
    expect(toast?.actionLabel).toBe('See result')
    toast?.onAction?.()
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/redemptions?tab=recent')

    // Appending keeps the paid bids: no dialog, no choice (the test's title, review weak
    // assertion).
    useToast().clearAll()
    await wrapper.get('[data-test="tools-saves"]').trigger('click')
    await flushPromises()
    await click('[data-test="save-load"]')
    await click('[data-test="save-load-append"]')
    expect(dialog().exists()).toBe(false)
    expect(commands(api.requests)[1]).toEqual({
      type: 'lots.replace',
      payload: {
        mode: 'append',
        reason: 'load',
        sourceName: 'Friday',
        lots: [{ name: 'A', amount: 100 }],
      },
    })
    expect(lastOf(useToast().toasts)?.actionLabel).toBeUndefined()
  })

  it('import replacing the table asks too', async () => {
    const { wrapper, api } = await board()
    await wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    page()
      .findAll('[role="tab"]')
      .find((t) => t.text() === 'Pasted list')
      ?.element.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flushPromises()
    await page().get('textarea[data-test="import-list"]').setValue('Silksong, 100')
    const replace = page()
      .findAll('button')
      .find((b) => b.text() === 'Replace the table')
    await replace?.trigger('click')
    await flushPromises()
    await click('[data-test="import-submit"]')
    expect(page().text()).toContain('Replace the lot table?')
    await click('[data-test="paid-accept"]')
    expect(commands(api.requests)).toEqual([
      {
        type: 'lots.replace',
        payload: {
          mode: 'replace',
          reason: 'import',
          lots: [{ name: 'Silksong', amount: 100 }],
          paidBids: 'accept',
        },
      },
    ])
    // Removed without refund: nothing to follow up on Twitch, so no "See result".
    expect(lastOf(useToast().toasts)?.actionLabel).toBeUndefined()
  })

  it('import and clear with Refund points link the toast to the result (review L30)', async () => {
    const { wrapper } = await board()
    await wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    page()
      .findAll('[role="tab"]')
      .find((t) => t.text() === 'Pasted list')
      ?.element.dispatchEvent(new MouseEvent('click', { bubbles: true }))
    await flushPromises()
    await page().get('textarea[data-test="import-list"]').setValue('Silksong, 100')
    await page()
      .findAll('button')
      .find((b) => b.text() === 'Replace the table')
      ?.trigger('click')
    await flushPromises()
    await click('[data-test="import-submit"]')
    await click('[data-test="paid-refund"]')
    expect(lastOf(useToast().toasts)?.actionLabel).toBe('See result')

    useToast().clearAll()
    await wrapper.get('[data-test="tools-clear"]').trigger('click')
    await flushPromises()
    await click('[data-test="paid-refund"]')
    const toast = lastOf(useToast().toasts)
    expect(toast?.message).toContain('All lots cleared.')
    expect(toast?.actionLabel).toBe('See result')
  })

  it('paid_choice_required (a paid bid arrived meanwhile) opens the dialog with the server count', async () => {
    let calls = 0
    const { wrapper, api } = await board({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () => {
          calls += 1
          return calls === 1
            ? json(409, { code: 'paid_choice_required', message: 'x', count: 1 })
            : json(200, { seq: 30, firstSeq: 30 })
        },
      },
    })
    await openLotMenu(wrapper, 'Frieren')
    await click('[data-test="lot-delete"]')
    await click('[data-test="lot-delete"]')
    expect(dialog().exists()).toBe(true)
    // The lot menu closed first: the dialog does not open behind it (review L31).
    expect(page().find('[data-test="lot-delete"]').exists()).toBe(false)
    expect(summary()).toBe('The auction changed meanwhile: 1 channel-point bid is affected now.')
    // No error toast for the refusal itself: the dialog is the answer.
    expect(useToast().toasts.some((t) => t.tone === 'danger')).toBe(false)
    await click('[data-test="paid-refund"]')
    expect(commands(api.requests)).toEqual([
      { type: 'lot.delete', payload: { lotId: 'lot-3' } },
      { type: 'lot.delete', payload: { lotId: 'lot-3', paidBids: 'refund' } },
    ])
  })

  it('without the Refunds permission offers neither choice, only Cancel (M4, PD-5)', async () => {
    await board()
    const prompts = usePaidPromptStore()
    void prompts.ask({ target: { kind: 'queueBid', bidId: 'q-paid' }, canRefund: false })
    await flushPromises()
    expect(page().find('[data-test="paid-refund"]').exists()).toBe(false)
    expect(page().find('[data-test="paid-accept"]').exists()).toBe(false)
    expect(page().get('[data-test="paid-not-allowed"]').text()).toContain('Refund redemptions')
    expect(page().find('[data-test="paid-cancel"]').exists()).toBe(true)
    prompts.answer(null)
  })

  it('a refused refund (Refunds missing) says so', async () => {
    const { wrapper } = await board({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          json(403, { code: 'forbidden', message: 'x' }),
      },
    })
    await queueCard(wrapper, 'night_owl_ru').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    await click('[data-test="paid-refund"]')
    expect(lastOf(useToast().toasts)?.message).toBe(
      'You’re not allowed to refund points. Remove without refund instead.',
    )
  })

  it('Hide amounts masks the points', async () => {
    const { wrapper } = await board({ hideAmounts: true })
    await queueCard(wrapper, 'night_owl_ru').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    expect(summary()).toBe('night_owl_ru’s bid leaves the auction.')
    await click('[data-test="paid-cancel"]')
    await openLotMenu(wrapper, 'Elden Ring')
    await click('[data-test="lot-delete"]')
    expect(summary()).toBe('2 Twitch channel-point bids leave the auction.')
    expect(summary()).not.toMatch(/\d{3}/)
  })

  it('marks lots that hold channel-point bids', async () => {
    const { wrapper } = await board()
    const marks = wrapper
      .findAll('[data-test="lot-row"]')
      .map((row) => row.find('[data-test="lot-paid"]').exists())
    expect(marks).toEqual([true, true, false])
  })

  it('deleting a lot with only paid bids also says the whole action can’t be undone (review L3)', async () => {
    const { wrapper } = await board()
    await openLotMenu(wrapper, 'Hades II')
    await click('[data-test="lot-delete"]')
    expect(page().get('[data-test="paid-whole"]').text()).toBe('The whole action can’t be undone.')
  })

  it('closes without sending when its bids leave the auction meanwhile', async () => {
    const { wrapper, api, fake } = await board()
    await queueCard(wrapper, 'night_owl_ru').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    expect(dialog().exists()).toBe(true)
    // Cancelled on Twitch while the streamer decides.
    fake.events('auc-1', [
      {
        seq: 21,
        type: 'PaidBidsRemoved',
        at: '2026-11-21T19:01:00Z',
        actor: { kind: 'integration', id: 'conn-1' },
        ops: [{ op: 'bid.remove', bidId: 'q-paid' }],
      },
    ])
    await flushPromises()
    expect(dialog().exists()).toBe(false)
    expect(commands(api.requests)).toEqual([])
    expect(lastOf(useToast().toasts)?.message).toBe(
      'Those channel-point bids left the auction meanwhile. Nothing was changed.',
    )
  })

  it('after deleting a lot with paid bids, focus lands on the next row, not the page (review N5)', async () => {
    const { wrapper, fake } = await board({ attach: true })
    await openLotMenu(wrapper, 'Elden Ring')
    await click('[data-test="lot-delete"]')
    await click('[data-test="paid-accept"]')
    fake.events('auc-1', [
      {
        seq: 21,
        type: 'LotDeleted',
        at: '2026-11-21T19:01:00Z',
        actor: { kind: 'streamer', id: 'u-1' },
        ops: [{ op: 'lot.remove', lotId: 'lot-1' }],
      },
    ])
    await flushPromises()
    await flushPromises()
    const active = document.activeElement
    expect(active).not.toBe(document.body)
    expect(active?.closest('[data-test="lot-row"]')?.textContent).toContain('Hades II')
  })

  it('closes without sending when the auction ends meanwhile, e.g. in another tab (review L32)', async () => {
    const { wrapper, api, fake } = await board()
    let answered: unknown = 'pending'
    const prompts = usePaidPromptStore()
    void prompts
      .ask({ target: { kind: 'queueBid', bidId: 'q-paid' }, canRefund: true })
      .then((choice) => (answered = choice))
    await flushPromises()
    expect(dialog().exists()).toBe(true)
    fake.events('auc-1', [
      {
        seq: 21,
        type: 'AuctionEnded',
        at: '',
        actor: { kind: 'streamer' },
        ops: [
          { op: 'auction', auction: meta({ status: 'ended', endedAt: '2026-11-21T20:00:00Z' }) },
        ],
      },
    ])
    await flushPromises()
    expect(answered).toBeNull()
    expect(dialog().exists()).toBe(false)
    expect(commands(api.requests)).toEqual([])
    expect(wrapper.exists()).toBe(true)
  })

  it('a refund that would take a lot below zero says what to do (CodeConflict)', async () => {
    const { wrapper } = await board({
      routes: {
        'POST /api/v1/auctions/auc-1/commands': () =>
          json(409, { code: 'conflict', message: 'x', seq: 20 }),
      },
    })
    await queueCard(wrapper, 'night_owl_ru').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    await click('[data-test="paid-refund"]')
    expect(lastOf(useToast().toasts)?.message).toBe(
      'A lot’s total would go below zero. Lower that lot’s manual correction first.',
    )
  })

  it('a paid bid from a source that cannot refund offers only removal', async () => {
    const paidOnly = state({
      seq: 20,
      lots: [lot('lot-1', 1, 'Elden Ring', [])],
      pending: [paid('q-don', 700, 'donor', { source: 'donationalerts' })],
    })
    const { wrapper } = await mountBoard({ state: paidOnly })
    await queueCard(wrapper, 'donor').get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    expect(dialog().exists()).toBe(true)
    expect(page().find('[data-test="paid-refund"]').exists()).toBe(false)
    expect(page().find('[data-test="paid-accept"]').exists()).toBe(true)
  })
})
