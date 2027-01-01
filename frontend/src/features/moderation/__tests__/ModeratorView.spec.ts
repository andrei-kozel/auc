import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, type VueWrapper } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { emitAccess, emitModeratedChange, setRealtimeClient } from '@/shared/api/ws'
import { reloadThrottle } from '@/shared/lib/reloader'
import { json, mockApi, noContent, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { Me } from '@/shared/api/generated/dto'
import type { AuctionState, Moderating, TeamMember } from '@/shared/api/contract'
import type { PermissionName } from '@/shared/api/generated/commands'
import { presetPermissions } from '@/features/moderators/presets'
import { aiStatus } from '@/features/ai/__fixtures__/ai'
import { useSettingsStore } from '@/features/settings/store'
import {
  bidAction,
  bidActions,
  commands,
  menuAction,
  menuItems,
  summaryOf,
} from '@/features/auction/__tests__/boardHarness'
import {
  createFakeRealtime,
  type FakeRealtimeClient,
} from '@/features/auction/__fixtures__/fakeRealtime'
import { maskedState, sampleState } from '@/features/auction/__fixtures__/builders'
import { rejectedCheck, reviewCheck } from '@/features/auction/__fixtures__/checks'
import { moderating } from '../__fixtures__/moderating'
import ModeratorView from '../ModeratorView.vue'

/** M4-08: `/mod/:handle`, desktop and phone (m4-design §8). */

const me: Me = { user: { id: 'u-bob', displayName: 'Bob', role: 'user' }, streamer: null }
const team: TeamMember[] = [
  { userId: 'u-alice', name: 'Alice', role: 'streamer' },
  { userId: 'u-bob', name: 'Bob', role: 'moderator' },
]

const throttle = reloadThrottle.ms
const mounted: VueWrapper[] = []
let fake: FakeRealtimeClient

/** The phone layout (< 900 px) when `wide` is false; jsdom has no matchMedia otherwise. */
function screen(wide: boolean) {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query.includes('min-width') ? wide : false,
    media: query,
    addEventListener() {},
    removeEventListener() {},
  }))
}

function stateFor(permissions: PermissionName[], base: AuctionState = sampleState()): AuctionState {
  return { ...base, viewer: { role: 'moderator', permissions: [...permissions] }, team }
}

async function open(
  options: {
    me?: Me
    permissions?: PermissionName[]
    item?: Partial<Moderating>
    state?: AuctionState
    items?: () => Moderating[]
    routes?: Record<string, Handler>
    snapshot?: boolean
  } = {},
) {
  const permissions = options.permissions ?? presetPermissions.helper
  const state = options.state ?? stateFor(permissions)
  const item = moderating({ permissions, liveAuction: summaryOf(state), ...options.item })
  let seq = state.seq
  const api = mockApi({
    'GET /api/v1/moderating': () => json(200, { items: options.items ? options.items() : [item] }),
    'GET /api/v1/ai/status': () => json(200, aiStatus()),
    [`GET /api/v1/auctions/${state.auction.id}`]: () => json(200, state),
    [`POST /api/v1/auctions/${state.auction.id}/commands`]: () => {
      seq += 1
      return json(200, { seq, firstSeq: seq })
    },
    ...options.routes,
  })
  const view = await mountView(ModeratorView, '/mod/alice', {
    me: options.me ?? me,
    props: { handle: 'alice' },
  })
  mounted.push(view.wrapper)
  await flushPromises()
  if (options.snapshot !== false) {
    fake.snapshot(state.auction.id, state)
    await flushPromises()
  }
  return { ...view, api, state }
}

function page() {
  return new DOMWrapper(document.body)
}

function has(wrapper: VueWrapper, test: string): boolean {
  return wrapper.find(`[data-test="${test}"]`).exists()
}

async function tab(wrapper: VueWrapper, name: string) {
  const button = wrapper.findAll('[role="tab"]').find((b) => b.text().startsWith(name))
  await button!.trigger('click')
}

beforeEach(() => {
  fake = createFakeRealtime(() => Date.parse('2026-11-21T19:00:00Z'))
  setRealtimeClient(fake)
  reloadThrottle.ms = 0
})

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
  setRealtimeClient(undefined)
  reloadThrottle.ms = throttle
  document.body.innerHTML = ''
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('ModeratorView on a phone', () => {
  beforeEach(() => screen(false))

  it('follows the streamer’s live auction in one column with Bids, Lots, Log and Team tabs', async () => {
    const { wrapper, api } = await open()
    expect(api.requests.map((r) => `${r.method} ${r.url}`)).toEqual([
      'GET /api/v1/moderating',
      'GET /api/v1/auctions/auc-1',
    ])
    expect(has(wrapper, 'phone-board')).toBe(true)
    expect(has(wrapper, 'moderator-desktop')).toBe(false)
    expect(wrapper.get('[data-test="auction-name"]').text()).toBe('Friday games night')
    expect(wrapper.findAll('[role="tab"]').map((t) => t.text())).toEqual([
      'Bids 3',
      'Lots 4',
      'Log',
      'Team',
    ])
    expect(wrapper.findAll('[data-test="bid-card"]')).toHaveLength(3)
    // Nothing on the phone drags.
    expect(wrapper.find('[draggable="true"]').exists()).toBe(false)
  })

  it('a Helper places bids and makes lots, but cannot split, delete or run the timer', async () => {
    const { wrapper } = await open({ permissions: presetPermissions.helper })
    // No split, no delete.
    expect(await bidActions(wrapper.findAll('[data-test="bid-card"]')[0]!)).toEqual([
      'bid-to-lot',
      'bid-new-lot',
      'bid-place',
      'bid-random',
    ])
    expect(has(wrapper, 'phone-timer')).toBe(true)
    expect(has(wrapper, 'phone-timer-toggle')).toBe(false)
  })

  it('places a bid through the lot picker instead of dragging', async () => {
    const { wrapper, api } = await open()
    const card = wrapper.findAll('[data-test="bid-card"]')[2]!
    await card.get('[data-test="bid-place"]').trigger('click')
    await flushPromises()
    const picker = page().get('[data-test="lot-picker"]')
    await picker.get('[data-test="lot-picker-search"]').setValue('#3')
    expect(picker.findAll('button[data-test^="lot-picker-"]').map((b) => b.text())).toEqual([
      expect.stringContaining('Frieren'),
    ])
    await picker.get('[data-test="lot-picker-3"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.place', payload: { bidId: 'q-3', lotId: 'lot-3' } },
    ])
  })

  it('makes a new lot from a bid in a sheet', async () => {
    const { wrapper, api } = await open()
    const card = wrapper.findAll('[data-test="bid-card"]')[2]!
    await card.get('[data-test="bid-new-lot"]').trigger('click')
    await flushPromises()
    const sheet = page().get('[data-test="prompt-sheet"]')
    expect((sheet.get('input').element as HTMLInputElement).value).toBe(
      'some indie horror idk, signalis?',
    )
    await sheet.get('input').setValue('Signalis')
    await sheet.trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.createLot', payload: { bidId: 'q-3', name: 'Signalis' } },
    ])
  })

  it('shows the AI check folded, makes the lot of its title and filters by result (M6-07)', async () => {
    const base = sampleState()
    base.pending = [
      { ...base.pending[0]!, source: 'twitch', check: rejectedCheck() },
      { ...base.pending[1]!, source: 'twitch', check: reviewCheck() },
      base.pending[2]!,
    ]
    const { wrapper, api } = await open({ state: stateFor(presetPermissions.cohost, base) })
    const cards = () => wrapper.findAll('[data-test="bid-card"]')
    expect(cards()[0]!.get('.bid-card__actions button').text()).toBe('Refund…')
    expect(cards()[1]!.get('[data-test="check-toggle"]').attributes('aria-expanded')).toBe('false')

    await cards()[1]!.get('[data-test="bid-new-lot"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="prompt-sheet"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      {
        type: 'queue.createLot',
        payload: {
          bidId: 'q-2',
          name: 'S.T.A.L.K.E.R. 2: Heart of Chornobyl',
          itemId: 'w-stalker2',
        },
      },
    ])

    await wrapper.findAll('[data-test="queue-filter"] [role="radio"]')[2]!.trigger('click')
    expect(cards()).toHaveLength(1)
    // The rules are the streamer's: a moderator's phone does not ask for them.
    expect(api.requests.some((r) => r.url.includes('/ai/rules'))).toBe(false)
  })

  it.each([
    ['phone', false],
    ['desktop', true],
  ])('shows nothing about AI while it is switched off (%s)', async (_name, wide) => {
    screen(wide)
    const base = sampleState()
    base.pending = [{ ...base.pending[0]!, source: 'twitch', check: rejectedCheck() }]
    const { wrapper } = await open({
      state: stateFor(presetPermissions.cohost, base),
      routes: { 'GET /api/v1/ai/status': () => json(200, aiStatus({ available: false })) },
    })
    expect(has(wrapper, 'bid-card')).toBe(true)
    const ofAI = ['bid-check', 'queue-filter', 'bid-refund']
    expect(ofAI.filter((name) => has(wrapper, name))).toEqual([])
  })

  it('a Moderator splits, deletes and runs the timer', async () => {
    const { wrapper, api } = await open({ permissions: presetPermissions.moderator })
    const card = wrapper.findAll('[data-test="bid-card"]')[0]!
    expect(await bidActions(card)).toContain('bid-split')
    await bidAction(card, 'bid-delete')
    await wrapper.get('[data-test="phone-timer-toggle"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'queue.delete', payload: { bidId: 'q-1' } },
      { type: 'timer.pause', payload: {} },
    ])
  })

  it('Lots: search by #number, rename and pin with Edit lots; no add points without Change amounts', async () => {
    const { wrapper, api } = await open({ permissions: presetPermissions.helper })
    await tab(wrapper, 'Lots')
    expect(wrapper.findAll('article[data-test^="phone-lot-"]')).toHaveLength(4)
    await wrapper.get('[data-test="phone-lot-search"]').setValue('#2')
    const cards = wrapper.findAll('article[data-test^="phone-lot-"]')
    expect(cards.map((c) => c.attributes('data-test'))).toEqual(['phone-lot-2'])
    const lot2 = cards[0]!
    expect(await menuItems(lot2, 'phone-lot-more')).toEqual([
      'phone-lot-bids',
      'phone-lot-people',
      'phone-lot-rename',
      'phone-lot-pin',
      'phone-lot-merge',
    ])

    await menuAction(lot2, 'phone-lot-more', 'phone-lot-pin')
    await menuAction(lot2, 'phone-lot-more', 'phone-lot-rename')
    const sheet = page().get('[data-test="prompt-sheet"]')
    await sheet.get('input').setValue('Hades 2')
    await sheet.trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'lot.pin', payload: { lotId: 'lot-2', pinned: false } },
      { type: 'lot.rename', payload: { lotId: 'lot-2', name: 'Hades 2' } },
    ])
  })

  it('the streamer’s Hide amounts masks totals, chances and bids (PD-15)', async () => {
    const { wrapper } = await open({
      item: { display: { hideAmounts: true, showChances: true, pinning: true } },
    })
    expect(wrapper.get('[data-test="bid-card"]').text()).toContain('•••••')
    await tab(wrapper, 'Lots')
    expect(wrapper.get('[data-test="phone-lot-total"]').text()).toBe('•••••')
    expect(wrapper.get('[data-test="phone-lot-chance"]').text()).toBe('•••')
  })

  it('without View amounts bids are masked while lot totals show', async () => {
    const permissions = presetPermissions.helper.filter((p) => p !== 'viewAmounts')
    const { wrapper } = await open({
      permissions,
      state: stateFor(permissions, maskedState(sampleState())),
    })
    expect(wrapper.get('[data-test="bid-card"]').text()).toContain('•••••')
    await tab(wrapper, 'Lots')
    expect(wrapper.findAll('[data-test="phone-lot-total"]').map((d) => d.text())).toContain('7,000')
  })

  it('offers the Dashboard only with View amounts (M5-05)', async () => {
    const { wrapper, router } = await open()
    await menuAction(wrapper, 'top-more', 'mod-tab-dashboard')
    expect(router.currentRoute.value.path).toBe('/mod/alice/dashboard')
    wrapper.unmount()
    const without = presetPermissions.helper.filter((p) => p !== 'viewAmounts')
    const second = await open({
      permissions: without,
      state: stateFor(without, maskedState(sampleState())),
    })
    expect(await menuItems(second.wrapper, 'top-more')).not.toContain('mod-tab-dashboard')
    expect(second.wrapper.find('[data-test="mod-tabs"]').exists()).toBe(false)
  })

  it('has one header, with Log out in it for a moderator without a channel', async () => {
    const { wrapper } = await open()
    expect(has(wrapper, 'mod-back')).toBe(true)
    expect(wrapper.find('.mod-frame__bar').exists()).toBe(false)
    expect(await menuItems(wrapper, 'top-more')).toContain('mod-logout')
  })

  it('Show chances off hides the chance column', async () => {
    const { wrapper } = await open({
      item: { display: { hideAmounts: false, showChances: false, pinning: true } },
    })
    await tab(wrapper, 'Lots')
    expect(has(wrapper, 'phone-lot-chance')).toBe(false)
  })

  it('Team lists the team and the user’s permissions; Leave removes the grant and goes to /mod', async () => {
    const { wrapper, api, router } = await open({
      routes: { 'DELETE /api/v1/moderating/u-alice': () => noContent() },
    })
    await tab(wrapper, 'Team')
    const panel = wrapper.get('[data-test="team-panel"]')
    expect(panel.text()).toContain('Alice')
    expect(panel.text()).toContain('Bob (you)')
    expect(panel.findAll('.team__member')[1]!.text()).toContain('Helper')
    expect(panel.get('[data-test="team-preset"]').text()).toBe('Helper')
    expect(panel.get('[data-test="team-permissions"]').text()).toContain('Place bids')
    expect(panel.get('[data-test="team-permissions"]').text()).not.toContain('Delete lots')

    await panel.get('[data-test="team-leave"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="leave-confirm"]').trigger('click')
    await flushPromises()
    expect(api.requests.some((r) => r.method === 'DELETE' && r.url.endsWith('/u-alice'))).toBe(true)
    expect(router.currentRoute.value.path).toBe('/mod')
    expect(fake.subscriptions.size).toBe(0)
  })

  it('the Log tab shows the event log', async () => {
    const { wrapper, api } = await open({
      routes: {
        'GET /api/v1/auctions/auc-1/events': () => json(200, { items: [], people: {}, lots: {} }),
      },
    })
    expect(api.requests.some((q) => q.url.includes('/events'))).toBe(false)
    await tab(wrapper, 'Log')
    await flushPromises()
    expect(wrapper.find('[data-test="event-log"]').exists()).toBe(true)
    expect(api.requests.some((q) => q.url.includes('/events'))).toBe(true)
  })

  it('drops the Log tab when the auction ends (PD-16: the log is the live auction’s)', async () => {
    const { wrapper, state } = await open()
    await tab(wrapper, 'Log')
    fake.events('auc-1', [
      {
        seq: state.seq + 1,
        type: 'AuctionEnded',
        at: '2026-11-21T20:00:00Z',
        actor: { kind: 'streamer', id: 'u-alice' },
        ops: [
          {
            op: 'auction',
            auction: { ...state.auction, status: 'ended', endedAt: '2026-11-21T20:00:00Z' },
          },
        ],
      },
    ])
    await flushPromises()
    expect(has(wrapper, 'moderated-ended')).toBe(true)
    expect(wrapper.findAll('[role="tab"]').map((t) => t.text())).toEqual([
      'Bids 3',
      'Lots 4',
      'Team',
    ])
    expect(wrapper.findAll('[data-test="bid-card"]')).toHaveLength(3)
  })
})

describe('ModeratorView on a desktop', () => {
  it('reuses the board components without the streamer-only parts', async () => {
    const { wrapper } = await open({
      permissions: presetPermissions.cohost,
      item: { preset: 'cohost' },
    })
    expect(has(wrapper, 'moderator-desktop')).toBe(true)
    expect(has(wrapper, 'phone-board')).toBe(false)
    expect(has(wrapper, 'auction-name')).toBe(true)
    expect(has(wrapper, 'lot-row')).toBe(true)
    // A Co-host may end the auction, but the wheel page and a new auction are the streamer's.
    expect(has(wrapper, 'top-end-auction')).toBe(true)
    expect(has(wrapper, 'top-spin-wheel')).toBe(false)
    expect(has(wrapper, 'twitch-pill')).toBe(false)
    // One header line (DT-03): whose auction, the way back, the dashboard; the rest behind "⋯".
    expect(wrapper.get('[data-test="mod-streamer"]').text()).toBe('Alice · you are Co-host')
    expect(has(wrapper, 'mod-back')).toBe(true)
    expect(has(wrapper, 'mod-tab-dashboard')).toBe(true)
    // Without a channel of their own there is no menu to log out from.
    expect(await menuItems(wrapper, 'top-more')).toEqual(['top-log', 'mod-leave', 'mod-logout'])
    await menuAction(wrapper, 'top-more', 'mod-leave')
    expect(page().text()).toContain('Stop moderating Alice?')
  })

  it('drops the Log button when the auction ends (PD-16: the log is the live auction’s)', async () => {
    const { wrapper, state } = await open()
    expect(await menuItems(wrapper, 'top-more')).toContain('top-log')
    fake.events('auc-1', [
      {
        seq: state.seq + 1,
        type: 'AuctionEnded',
        at: '2026-11-21T20:00:00Z',
        actor: { kind: 'streamer', id: 'u-alice' },
        ops: [
          {
            op: 'auction',
            auction: { ...state.auction, status: 'ended', endedAt: '2026-11-21T20:00:00Z' },
          },
        ],
      },
    ])
    await flushPromises()
    expect(has(wrapper, 'moderated-ended')).toBe(true)
    expect(await menuItems(wrapper, 'top-more')).not.toContain('top-log')
  })

  it('the board follows the viewer’s permissions', async () => {
    const { wrapper } = await open({ permissions: presetPermissions.helper })
    expect(has(wrapper, 'top-end-auction')).toBe(false)
    const actions = await bidActions(wrapper.get('[data-test="bid-card"]'))
    expect(actions).toContain('bid-place')
    expect(actions).not.toContain('bid-delete')
  })

  it('shows the main navigation rail with /mod active for a streamer', async () => {
    const streamer: Me = { ...me, streamer: { handle: 'bob' } }
    const { wrapper } = await open({ me: streamer, permissions: presetPermissions.helper })
    const rail = wrapper.get('nav.shell__rail')
    expect(rail.get('a[href="/mod"]').attributes('aria-current')).toBe('page')
    expect(wrapper.findAll('main')).toHaveLength(1)
  })
})

describe('ModeratorView states', () => {
  beforeEach(() => screen(false))

  it('without a live auction it waits, and opens the next one the streamer starts', async () => {
    let live: Moderating['liveAuction'] = null
    const state = stateFor(presetPermissions.helper)
    const { wrapper } = await open({
      items: () => [moderating({ liveAuction: live })],
      snapshot: false,
    })
    expect(has(wrapper, 'mod-no-auction')).toBe(true)
    expect(wrapper.text()).toContain('Alice has no live auction')
    expect(has(wrapper, 'mod-leave-phone')).toBe(true)

    live = summaryOf(state)
    emitModeratedChange({
      streamerId: 'u-alice',
      type: 'auction',
      auctionId: 'auc-1',
      status: 'live',
    })
    await flushPromises()
    fake.snapshot('auc-1', state)
    await flushPromises()
    expect(has(wrapper, 'phone-board')).toBe(true)
  })

  it('shows "access ended" when the grant ends while open', async () => {
    const { wrapper } = await open()
    emitAccess({ streamerId: 'u-alice', role: 'none', permissions: [] })
    await flushPromises()
    expect(has(wrapper, 'mod-access-ended')).toBe(true)
    expect(has(wrapper, 'phone-board')).toBe(false)
  })

  it('a handle the user does not moderate says so', async () => {
    const { wrapper } = await open({ items: () => [], snapshot: false })
    expect(has(wrapper, 'mod-not-moderator')).toBe(true)
    expect(wrapper.text()).toContain('You don’t moderate @alice')
  })

  it('applies the streamer’s display only while open', async () => {
    const { wrapper } = await open({
      item: { display: { hideAmounts: true, showChances: true, pinning: true } },
    })
    const settings = useSettingsStore()
    expect(settings.effectiveHideAmounts).toBe(true)
    wrapper.unmount()
    mounted.splice(0)
    expect(settings.moderatedDisplay).toBeNull()
  })
})
