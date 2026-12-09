import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { lastOf } from '@/__tests__/fetchMock'
import { maskedAmount } from '@/shared/i18n/format'
import type { AuctionState, TeamMember, Viewer } from '@/shared/api/contract'
import type { PermissionName } from '@/shared/api/generated/commands'
import { presetPermissions } from '@/features/moderators/presets'
import { cleanup, commands, mountBoard, page } from './boardHarness'
import { bid, lot, masked, maskedState, sampleState, state } from '../__fixtures__/builders'
import { bidAmountsHidden, seesBidAmounts } from '../capabilities'
import { contributorsOf } from '../derive'
import { affectedPaid } from '../paidBids'
import { fromState } from '../ops'
import { splitModes } from '../split'

/**
 * M4 PR 7 (m4-design §6.3, PD-15): a moderator without View amounts gets every bid without its
 * amount. Per-bid amounts read as hidden, never as 0; lot totals and chances stay.
 */

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

const team: TeamMember[] = [
  { userId: 'u-alice', name: 'Alice', role: 'streamer' },
  { userId: 'u-1', name: 'Carlic', role: 'moderator' },
]

function moderator(permissions: readonly PermissionName[]): Viewer {
  return { role: 'moderator', permissions: [...permissions] }
}

/** The Moderator preset with View amounts taken away (every preset has it, PD-25). */
const moderatorWithoutAmounts = presetPermissions.moderator.filter((p) => p !== 'viewAmounts')

/** `base` as a moderator without View amounts receives it. */
function maskedFor(
  permissions: readonly PermissionName[] = moderatorWithoutAmounts,
  base: AuctionState = sampleState(),
): AuctionState {
  return { ...maskedState(base), viewer: moderator(permissions), team }
}

describe('per-bid amount visibility', () => {
  it('follows View amounts; the streamer and a missing viewer see them', () => {
    expect(seesBidAmounts(undefined)).toBe(true)
    expect(seesBidAmounts({ role: 'streamer', permissions: [] })).toBe(true)
    expect(seesBidAmounts(moderator(presetPermissions.cohost))).toBe(true)
    // Every preset sees amounts (PD-25); a streamer can take View amounts away.
    expect(seesBidAmounts(moderator(presetPermissions.moderator))).toBe(true)
    expect(seesBidAmounts(moderator(presetPermissions.helper))).toBe(true)
    expect(seesBidAmounts(moderator(moderatorWithoutAmounts))).toBe(false)
  })

  it('is hidden by Hide amounts or by a missing View amounts', () => {
    expect(bidAmountsHidden(undefined, false)).toBe(false)
    expect(bidAmountsHidden(undefined, true)).toBe(true)
    expect(bidAmountsHidden(moderator(['viewAmounts']), false)).toBe(false)
    expect(bidAmountsHidden(moderator(['placeBids']), false)).toBe(true)
  })
})

describe('splitModes', () => {
  it('offers points and percent with the amount, percent only with Hide amounts', () => {
    expect(splitModes(600, false)).toEqual(['points', 'percent'])
    expect(splitModes(600, true)).toEqual(['percent'])
  })

  it('offers nothing without the amount: every part is sent in points', () => {
    expect(splitModes(undefined, false)).toEqual([])
    expect(splitModes(undefined, true)).toEqual([])
  })
})

describe('contributors without amounts', () => {
  it('has no sums and orders by number of bids, never by a 0', () => {
    const l = lot('l', 1, 'A', [
      masked(bid('1', 100, { nickname: 'solo', participantId: 'p-solo' })),
      masked(bid('2', 50, { nickname: 'twice', participantId: 'p-twice' })),
      masked(bid('3', 50, { nickname: 'twice', participantId: 'p-twice' })),
    ])
    expect(contributorsOf(l)).toEqual([
      { participantId: 'p-twice', nickname: 'twice', amount: undefined, bids: 2 },
      { participantId: 'p-solo', nickname: 'solo', amount: undefined, bids: 1 },
    ])
  })

  it('gives no partial sum when only some bids carry an amount', () => {
    const l = lot('l', 1, 'A', [
      bid('1', 100, { nickname: 'a', participantId: 'p-a' }),
      masked(bid('2', 50, { nickname: 'a', participantId: 'p-a' })),
    ])
    expect(contributorsOf(l)[0]?.amount).toBeUndefined()
  })

  it('orders a mixed list by number of bids alone (one key keeps the sort consistent)', () => {
    // A(100, 1 bid), B(unknown, 2 bids), C(50, 3 bids): comparing sums where both are known and
    // bids otherwise would make B < A < C < B.
    const l = lot('l', 1, 'A', [
      bid('1', 100, { nickname: 'A', participantId: 'p-a' }),
      masked(bid('2', 10, { nickname: 'B', participantId: 'p-b' })),
      masked(bid('3', 10, { nickname: 'B', participantId: 'p-b' })),
      bid('4', 20, { nickname: 'C', participantId: 'p-c' }),
      bid('5', 20, { nickname: 'C', participantId: 'p-c' }),
      bid('6', 10, { nickname: 'C', participantId: 'p-c' }),
    ])
    expect(contributorsOf(l).map((c) => c.nickname)).toEqual(['C', 'B', 'A'])
  })

  it('still sums known amounts', () => {
    const l = lot('l', 1, 'A', [
      bid('1', 100, { nickname: 'a', participantId: 'p-a' }),
      bid('2', 50, { nickname: 'a', participantId: 'p-a' }),
    ])
    expect(contributorsOf(l)[0]?.amount).toBe(150)
  })
})

describe('paid points without amounts', () => {
  it('are unknown, not 0', () => {
    const paid = masked(bid('q', 1000, { source: 'twitch', redemptionId: 'r-1', nickname: 'tw' }))
    const live = fromState(state({ pending: [paid] }))
    const summary = affectedPaid(live, { kind: 'queueBid', bidId: 'q' })
    expect(summary.count).toBe(1)
    expect(summary.redemptions[0]?.points).toBeUndefined()
    expect(summary.points).toBeUndefined()
  })
})

function cards(wrapper: VueWrapper) {
  return wrapper.findAll('[data-test="bid-card"]')
}

async function openBids(wrapper: VueWrapper, name: string) {
  const row = wrapper.findAll('[data-test="lot-row"]').find((r) => r.text().includes(name))!
  await row.get('[data-test="lot-actions"]').trigger('click')
  await flushPromises()
  await page()
    .findAll('button')
    .find((b) => b.text() === 'Bids…')!
    .trigger('click')
  await flushPromises()
}

describe('the board for a moderator without View amounts', () => {
  it('masks every queued bid amount, in the card, its label and its place menu', async () => {
    const { wrapper } = await mountBoard({ state: maskedFor() })
    expect(cards(wrapper)).toHaveLength(3)
    for (const card of cards(wrapper)) {
      const amount = card.get('.bid-card__amount')
      expect(amount.text()).toBe(maskedAmount)
      expect(amount.classes()).toContain('a-hidden-amount')
      expect(card.attributes('aria-label')).toMatch(/^Bid from /)
    }
    await cards(wrapper)[0]!.get('[data-test="bid-place"]').trigger('click')
    await flushPromises()
    const html = page().html()
    expect(html).toContain('Place the bid from night_owl_ru in a lot')
    expect(html).not.toContain('Place 0 pts')
  })

  it('keeps lot totals visible', async () => {
    const { wrapper } = await mountBoard({ state: maskedFor() })
    const totals = wrapper.findAll('[data-test="lot-total"]').map((t) => t.text())
    expect(totals).toEqual(['6,420', '7,000', '5,200', '4,380'])
  })

  it('lists contributors by nickname, without sums', async () => {
    const { wrapper } = await mountBoard({ state: maskedFor() })
    const row = wrapper.findAll('[data-test="lot-row"]')[1]!
    await row.get('[data-test="contributors"]').trigger('click')
    const items = page().findAll('[data-test="contributors-list"] li')
    expect(items.map((li) => li.get('.contrib__nick').text())).toEqual([
      'viewer_one',
      'night_owl_ru',
      'streamer',
    ])
    expect(items.some((li) => li.find('.contrib__amount').exists())).toBe(false)
  })

  it('shows a lot’s bids masked and the lot total as the sum', async () => {
    const { wrapper } = await mountBoard({ state: maskedFor() })
    await openBids(wrapper, 'Elden Ring')
    const cells = page()
      .findAll('[data-test="lot-bid-amount"]')
      .map((c) => c.text())
    expect(cells).toEqual([maskedAmount, maskedAmount, maskedAmount])
    expect(page().get('[data-test="lot-bids-sum"]').text()).toBe('7,000')
  })

  it('the lot bids sum is the lot total for the streamer too', async () => {
    const { wrapper } = await mountBoard()
    await openBids(wrapper, 'Elden Ring')
    expect(
      page()
        .findAll('[data-test="lot-bid-amount"]')
        .map((c) => c.text()),
    ).toEqual(['4,200', '2,500', '300'])
    expect(page().get('[data-test="lot-bids-sum"]').text()).toBe('7,000')
  })

  it('says why a bid cannot be split and offers no split form', async () => {
    const { wrapper, api } = await mountBoard({ state: maskedFor() })
    await cards(wrapper)[1]!.get('[data-test="bid-split"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="split-unavailable"]').text()).toContain(
      'You can’t see this bid’s amount',
    )
    expect(page().find('[data-test="split-row"]').exists()).toBe(false)
    expect(page().find('[data-test="split-apply"]').exists()).toBe(false)
    expect(page().get('[data-test="split-total"]').text()).toBe(maskedAmount)
    expect(commands(api.requests)).toEqual([])
  })

  it('keeps the split total masked while View amounts arrives ahead of the amounts', async () => {
    const { wrapper, fake, state } = await mountBoard({ state: maskedFor() })
    await cards(wrapper)[1]!.get('[data-test="bid-split"]').trigger('click')
    await flushPromises()
    // `access` and the full snapshot travel separately: the permission first, bids still masked.
    fake.snapshot(state.auction.id, { ...state, viewer: moderator(presetPermissions.moderator) })
    await flushPromises()
    expect(page().get('[data-test="split-total"]').text()).toBe(maskedAmount)
    expect(page().find('[data-test="split-row"]').exists()).toBe(false)
  })

  it('builds the split form once the amount arrives while the dialog is open', async () => {
    const full = sampleState()
    const { wrapper, fake } = await mountBoard({ state: maskedFor(moderatorWithoutAmounts, full) })
    await cards(wrapper)[1]!.get('[data-test="bid-split"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="split-row"]').exists()).toBe(false)
    fake.snapshot(full.auction.id, { ...full, viewer: moderator(presetPermissions.moderator), team })
    await flushPromises()
    expect(page().find('[data-test="split-unavailable"]').exists()).toBe(false)
    expect(page().get('[data-test="split-total"]').text()).not.toBe(maskedAmount)
    expect(page().findAll('[data-test="split-row"]').length).toBeGreaterThanOrEqual(2)
    // Points mode, not the percent mode the unavailable dialog had fallen back to.
    const radios = page().findAll('.split__mode [role="radio"]')
    expect(radios.map((r) => r.attributes('aria-checked'))).toEqual(['true', 'false'])
  })

  it('places a bid with the hidden-amount toast, never "0 pts"', async () => {
    const { wrapper, api } = await mountBoard({ state: maskedFor() })
    await cards(wrapper)[0]!.get('[data-test="bid-to-lot"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.place', payload: { bidId: 'q-1', lotId: 'lot-1' } },
    ])
    expect(lastOf(useToast().toasts)?.message).toBe('Added to Elden Ring')
  })

  it('asks about a paid bid without its points', async () => {
    const base = state({
      seq: 3,
      pending: [
        bid('q-paid', 1000, {
          source: 'twitch',
          redemptionId: 'r-1',
          nickname: 'night_owl_ru',
          participantId: 'p-n',
        }),
      ],
    })
    const { wrapper } = await mountBoard({
      state: maskedFor(['delete', 'refunds', 'placeBids'], base),
    })
    await cards(wrapper)[0]!.get('[data-test="bid-delete"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="paid-summary"]').text()).toBe(
      'night_owl_ru’s bid leaves the auction.',
    )
  })

  it('shows amounts to a moderator with View amounts', async () => {
    const { wrapper } = await mountBoard({
      state: { ...sampleState(), viewer: moderator(presetPermissions.cohost), team },
    })
    expect(cards(wrapper)[0]!.get('.bid-card__amount').text()).toBe('1,500')
  })
})
