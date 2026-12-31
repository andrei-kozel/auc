import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { emitAccess } from '@/shared/api/ws'
import type { AuctionState, TeamMember, Viewer } from '@/shared/api/contract'
import type { PermissionName } from '@/shared/api/generated/commands'
import { presetPermissions } from '@/features/moderators/presets'
import {
  bidAction,
  bidActions,
  cleanup,
  commands,
  menuItems,
  mountBoard,
  page,
} from './boardHarness'
import { bid, lot, sampleState, state } from '../__fixtures__/builders'

/** M4-03: the board hides every control the viewer may not use (m4-design §3.1, §3.3, §8). */

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

const team: TeamMember[] = [
  { userId: 'u-alice', name: 'Alice', role: 'streamer' },
  { userId: 'u-1', name: 'Carlic', role: 'moderator' },
]

/** Every permission a moderator can be granted. */
const allPermissions: PermissionName[] = [
  'placeBids',
  'editLots',
  'split',
  'delete',
  'changeAmounts',
  'reviewAI',
  'timer',
  'pickWinner',
  'refunds',
  'viewAmounts',
  'undoOthers',
  'groupLots',
  'editSettings',
  'rollback',
]

function moderator(permissions: PermissionName[]): Viewer {
  return { role: 'moderator', permissions: [...permissions] }
}

/** The sample board as seen by `viewer` (undefined = Grants off = the streamer). */
function boardFor(viewer: Viewer | undefined, base: AuctionState = sampleState()): AuctionState {
  return viewer ? { ...base, viewer, team } : base
}

function has(wrapper: VueWrapper, test: string): boolean {
  return wrapper.find(`[data-test="${test}"]`).exists()
}

/** Which of `tests` the board shows (the names appear in a failure message). */
function shown(wrapper: VueWrapper, tests: string[]): string[] {
  return tests.filter((test) => has(wrapper, test))
}

/** Opens the first lot's actions menu (teleported) and lists what it offers. */
async function lotMenu(wrapper: VueWrapper) {
  await wrapper.get('[data-test="lot-actions"]').trigger('click')
  await flushPromises()
  const menu = page()
  return {
    addCost: menu.find('[data-test="lot-add-cost"]').exists(),
    setAmount: menu.find('[data-test="lot-set-amount"]').exists(),
    merge: menu.find('[data-test="lot-merge"]').exists(),
    delete: menu.find('[data-test="lot-delete"]').exists(),
  }
}

const streamerControls = [
  'add-lot-form',
  'add-lot-amount',
  'queue-add-toggle',
  'lot-rename',
  'lot-pin',
  'lot-lock',
  'lot-actions',
  'timer-toggle',
  'timer-reset',
  'timer-plus',
  'timer-minus',
  'timer-plus2',
  'auction-rename',
  'auction-type',
  'top-spin-wheel',
  'top-end-auction',
  'tools-saves',
  'tools-import',
  'tools-export',
  'tools-clear',
]

/** Behind the header's "⋯". */
const streamerMenu = ['top-log', 'top-new-auction']

/** The first card's, in order: its button, then its "⋯". */
const streamerBidActions = [
  'bid-to-lot',
  'bid-new-lot',
  'bid-place',
  'bid-random',
  'bid-split',
  'bid-delete',
]

describe('board controls follow the viewer’s permissions (M4-03)', () => {
  it('a Helper places, adds and renames lots, pins and merges; nothing else', async () => {
    const { wrapper } = await mountBoard({
      state: boardFor(moderator(presetPermissions.helper)),
    })
    const allowed = [
      'add-lot-form',
      'add-lot-name',
      'lot-rename',
      'lot-pin',
      'lot-actions',
      'tools-export',
      'timer-panel',
    ]
    expect(shown(wrapper, allowed)).toEqual(allowed)
    const refused = [
      // changeAmounts: the lot's first amount, queued bids, lock
      'add-lot-amount',
      'queue-add-toggle',
      'lot-lock',
      // delete
      'tools-clear',
      // timer
      'timer-toggle',
      'timer-reset',
      'timer-plus',
      'timer-minus',
      'timer-plus2',
      // pickWinner
      'top-spin-wheel',
      'top-end-auction',
      // editSettings
      'auction-rename',
      'auction-type',
      // lots.replace needs changeAmounts; saves and New auction are the streamer's (§3.3)
      'tools-import',
      'tools-saves',
      'top-new-auction',
    ]
    expect(shown(wrapper, refused)).toEqual([])
    expect(await menuItems(wrapper, 'top-more')).toEqual(['top-log'])
    const card = wrapper.get('[data-test="bid-card"]')
    expect(card.attributes('draggable')).toBe('true')
    // No split, no delete.
    expect(await bidActions(card)).toEqual(['bid-to-lot', 'bid-new-lot', 'bid-place', 'bid-random'])
    expect(await lotMenu(wrapper)).toEqual({
      addCost: false,
      setAmount: false,
      merge: true,
      delete: false,
    })
  })

  it('a Helper’s lot goes without an amount; the timer digits are not editable', async () => {
    const { wrapper, api } = await mountBoard({
      state: boardFor(moderator(presetPermissions.helper)),
    })
    await wrapper.get('input[data-test="add-lot-name"]').setValue('Silksong')
    await wrapper.get('[data-test="add-lot-form"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'lot.add', payload: { name: 'Silksong' } }])
    expect(wrapper.get('[data-test="timer-digits"]').element.tagName).not.toBe('BUTTON')
  })

  it('without placeBids a bid is not draggable and a lot is no drop target', async () => {
    const { wrapper, api } = await mountBoard({ state: boardFor(moderator(['editLots'])) })
    const card = wrapper.get('[data-test="bid-card"]')
    expect(card.attributes('draggable')).toBe('false')
    expect(await bidActions(card)).toEqual([])
    // A drop from elsewhere (another tab's drag) is not accepted either.
    const row = wrapper.get('[data-test="lot-row"]')
    const dataTransfer = {
      types: ['application/x-auc-bid'],
      getData: () => 'q-1',
      dropEffect: 'none',
    }
    await row.trigger('drop', { dataTransfer })
    await flushPromises()
    expect(commands(api.requests)).toEqual([])
  })

  it('the timer hotkey does nothing without the timer permission', async () => {
    const { api } = await mountBoard({ state: boardFor(moderator(presetPermissions.helper)) })
    window.dispatchEvent(new KeyboardEvent('keydown', { code: 'KeyS', key: 's', altKey: true }))
    await flushPromises()
    expect(commands(api.requests)).toEqual([])
  })

  it('the timer hotkey works with it', async () => {
    const { api } = await mountBoard({ state: boardFor(moderator(['timer'])) })
    window.dispatchEvent(new KeyboardEvent('keydown', { code: 'KeyS', key: 's', altKey: true }))
    await flushPromises()
    expect(commands(api.requests).map((c) => c.type)).toEqual(['timer.pause'])
  })

  it('every permission still shows no saves and no New auction (streamer-only)', async () => {
    const { wrapper } = await mountBoard({ state: boardFor(moderator(allPermissions)) })
    const streamerOnly = ['tools-saves']
    expect(await menuItems(wrapper, 'top-more')).toEqual(['top-log'])
    expect(shown(wrapper, streamerControls)).toEqual(
      streamerControls.filter((test) => !streamerOnly.includes(test)),
    )
    expect(await bidActions(wrapper.get('[data-test="bid-card"]'))).toEqual(streamerBidActions)
    expect(await lotMenu(wrapper)).toEqual({
      addCost: true,
      setAmount: true,
      merge: true,
      delete: true,
    })
  })

  it.each([
    ['no viewer (Grants off)', undefined],
    ['the streamer role', { role: 'streamer' } as Viewer],
  ])('%s sees every control as before', async (_name, viewer) => {
    const { wrapper } = await mountBoard({ state: boardFor(viewer) })
    expect(shown(wrapper, streamerControls)).toEqual(streamerControls)
    expect(await menuItems(wrapper, 'top-more')).toEqual(streamerMenu)
    expect(await bidActions(wrapper.get('[data-test="bid-card"]'))).toEqual(streamerBidActions)
    expect(await lotMenu(wrapper)).toEqual({
      addCost: true,
      setAmount: true,
      merge: true,
      delete: true,
    })
  })

  it('channel-point bids need refunds to be removed', async () => {
    const paid = bid('q-paid', 500, { source: 'twitch', nickname: 'tw', redemptionId: 'r-1' })
    const base = state({
      lots: [lot('lot-1', 1, 'Paid lot', [bid('b-paid', 700, { source: 'twitch' })])],
      pending: [paid],
    })
    const { wrapper } = await mountBoard({
      state: boardFor(moderator([...presetPermissions.moderator]), base),
    })
    expect(await bidActions(wrapper.get('[data-test="bid-card"]'))).not.toContain('bid-delete')
    expect(has(wrapper, 'tools-clear')).toBe(false)
    expect((await lotMenu(wrapper)).delete).toBe(false)
  })

  it('channel-point bids can be removed with refunds', async () => {
    const paid = bid('q-paid', 500, { source: 'twitch', nickname: 'tw', redemptionId: 'r-1' })
    const base = state({
      lots: [lot('lot-1', 1, 'Paid lot', [bid('b-paid', 700, { source: 'twitch' })])],
      pending: [paid],
    })
    const { wrapper } = await mountBoard({
      state: boardFor(moderator([...presetPermissions.moderator, 'refunds']), base),
    })
    expect(await bidActions(wrapper.get('[data-test="bid-card"]'))).toContain('bid-delete')
    expect(has(wrapper, 'tools-clear')).toBe(true)
    expect((await lotMenu(wrapper)).delete).toBe(true)
  })

  it('removing a lot’s bid follows delete, and refunds for a channel-point bid', async () => {
    const base = state({
      lots: [
        lot('lot-1', 1, 'Mixed', [
          bid('b-manual', 300),
          bid('b-paid', 700, { source: 'twitch', nickname: 'tw' }),
        ]),
      ],
    })
    const { wrapper } = await mountBoard({
      state: boardFor(moderator(presetPermissions.moderator), base),
    })
    await wrapper.get('[data-test="lot-actions"]').trigger('click')
    await flushPromises()
    const bidsButton = page()
      .findAll('button')
      .find((b) => b.text() === 'Bids…')
    await bidsButton!.trigger('click')
    await flushPromises()
    const rows = page().findAll('[data-test="lot-bid"]')
    expect(rows).toHaveLength(2)
    const removable = rows.map((r) => r.find('[data-test="lot-bid-remove"]').exists())
    // Manual first (oldest first by the builder's order), the paid one without a remove button.
    expect(removable).toEqual([true, false])
  })

  it('import offers a moderator only what the grant allows, never a save', async () => {
    const { wrapper } = await mountBoard({
      state: boardFor(moderator(['editLots', 'changeAmounts'])),
    })
    await wrapper.get('[data-test="tools-import"]').trigger('click')
    await flushPromises()
    const options = page()
      .findAll('[role="radio"]')
      .map((r) => ({
        label: r.text(),
        disabled:
          r.attributes('aria-disabled') === 'true' || r.attributes('disabled') !== undefined,
        checked: r.attributes('aria-checked') === 'true',
      }))
    expect(options).toEqual([
      { label: 'Add', disabled: false, checked: true },
      // Replacing deletes the lots there: it needs delete as well.
      { label: 'Replace', disabled: true, checked: false },
    ])
  })

  it('an access message taking editLots away hides rename at once', async () => {
    const { wrapper } = await mountBoard({
      state: boardFor(moderator(presetPermissions.helper)),
    })
    expect(has(wrapper, 'lot-rename')).toBe(true)
    emitAccess({
      streamerId: 'u-alice',
      role: 'moderator',
      permissions: ['placeBids', 'groupLots'],
      preset: 'custom',
    })
    await flushPromises()
    expect(has(wrapper, 'lot-rename')).toBe(false)
    expect(has(wrapper, 'lot-pin')).toBe(false)
    expect(has(wrapper, 'add-lot-form')).toBe(false)
    expect(has(wrapper, 'bid-place')).toBe(true)
  })

  it('losing split closes the split dialog it opened', async () => {
    const { wrapper } = await mountBoard({
      state: boardFor(moderator(presetPermissions.moderator)),
    })
    await bidAction(wrapper, 'bid-split')
    await flushPromises()
    expect(page().find('[data-test="split-total"]').exists()).toBe(true)
    emitAccess({
      streamerId: 'u-alice',
      role: 'moderator',
      permissions: presetPermissions.helper,
      preset: 'helper',
    })
    await flushPromises()
    expect(page().find('[data-test="split-total"]').exists()).toBe(false)
    expect(has(wrapper, 'bid-split')).toBe(false)
  })

  it('access removed: the board gives way to the access-removed message, without retry', async () => {
    const { wrapper } = await mountBoard({
      state: boardFor(moderator(presetPermissions.helper)),
    })
    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    await flushPromises()
    expect(has(wrapper, 'lot-row')).toBe(false)
    expect(has(wrapper, 'board-error')).toBe(false)
    const removed = wrapper.get('[data-test="board-access-removed"]')
    expect(removed.text()).toContain('Your access to this auction was removed.')
    expect(removed.findAll('button').some((b) => b.text() === 'Retry')).toBe(false)
  })

  it('access removed reads in Russian too', async () => {
    const { wrapper } = await mountBoard({
      state: boardFor(moderator(presetPermissions.helper)),
      locale: 'ru',
    })
    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    await flushPromises()
    expect(wrapper.get('[data-test="board-access-removed"]').text()).toContain(
      'Ваш доступ к этому аукциону отозван.',
    )
  })
})
