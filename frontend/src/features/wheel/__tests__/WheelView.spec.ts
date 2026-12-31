import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { setRealtimeClient, emitWheelMessage } from '@/shared/api/ws'
import { deferred, json, mockApi, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type { AuctionState, LiveEvent, Settings, Spin } from '@/shared/api/contract'
import { defaultSettings } from '@/features/settings/store'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import {
  T0,
  T0_MS,
  bid,
  lot,
  spin as buildSpin,
  state as buildState,
  timer,
} from '@/features/auction/__fixtures__/builders'
import { commands, me, summaryOf } from '@/features/auction/__tests__/boardHarness'
import WheelView from '../views/WheelView.vue'
import { useOwnWheelStore } from '../store'
import { useSettleStore } from '@/features/redemptions/settle'
import { useAuctionStore } from '@/features/auction/store'
import { useToast } from '@/shared/ui'

const lots = [
  lot('l1', 1, 'Elden Ring', [bid('b1', 100)]),
  lot('l2', 2, 'Hades II', [bid('b2', 200)]),
  lot('l3', 3, 'Frieren', [bid('b3', 700)]),
]

/** Participant names in the sidebar, top to bottom. */
const slotNames = (wrapper: { findAll: (s: string) => { text: () => string }[] }) =>
  wrapper.findAll('[data-test="wheel-slots"] .slots__name').map((n) => n.text())

let clock = T0_MS
const mounted: { unmount: () => void }[] = []

function spinEvent(seq: number, spin: Spin): LiveEvent {
  return {
    seq,
    type: 'WheelSpun',
    at: T0,
    actor: { kind: 'streamer' },
    ops: [{ op: 'spin', spin }],
  }
}

async function mountWheel(
  options: {
    state?: AuctionState
    settings?: Partial<Settings>
    path?: string
    routes?: Record<string, Handler>
    noAuction?: boolean
    attach?: boolean
  } = {},
) {
  const state = options.state ?? buildState({ seq: 10, lots })
  const fake = createFakeRealtime(() => clock)
  setRealtimeClient(fake)
  let seq = state.seq
  const api = mockApi({
    'GET /api/v1/auctions/current': () =>
      json(200, { auction: options.noAuction ? null : summaryOf(state) }),
    'GET /api/v1/settings': () => json(200, { ...defaultSettings(), ...options.settings }),
    'GET /api/v1/wheel': () => json(200, { version: 0, items: [], spin: null, game: null }),
    [`POST /api/v1/auctions/${state.auction.id}/commands`]: () => {
      seq += 1
      return json(200, { seq, firstSeq: seq })
    },
    ...options.routes,
  })
  const view = await mountView(WheelView, options.path ?? '/wheel', {
    me,
    attach: options.attach ?? true,
  })
  mounted.push(view.wrapper)
  await flushPromises()
  if (!options.noAuction) fake.snapshot(state.auction.id, state)
  await flushPromises()
  return { ...view, fake, api, state }
}

const page = () => new DOMWrapper(document.body)

/** The result dialog opens by itself on a live reveal; a spin that ended before load needs the toolbar button. */
async function openResult(wrapper: { find: (s: string) => DOMWrapper<Element> }) {
  if (page().find('[data-test="wheel-winner"]').exists()) return
  await wrapper.find('[data-test="wheel-show-result"]').trigger('click')
  await flushPromises()
}

beforeEach(() => {
  clock = T0_MS
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
})

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
  useToast().clearAll()
  setRealtimeClient(undefined)
  document.body.innerHTML = ''
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('WheelView — auction wheel', () => {
  it('lists the lots with their chances and spins on the server', async () => {
    const { wrapper, api } = await mountWheel()
    const rows = wrapper.findAll('[data-test="wheel-slots"] li')
    expect(rows.map((r) => r.text())).toEqual([
      expect.stringContaining('Frieren'),
      expect.stringContaining('Hades II'),
      expect.stringContaining('Elden Ring'),
    ])
    expect(rows[0]?.text()).toContain('70.00%')
    expect(wrapper.find('canvas').attributes('aria-label')).toBe('Wheel with 3 slices')
    await wrapper.find('[data-test="wheel-spin"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'wheel.spin', payload: {} }])
  })

  it('explains why it cannot spin: timer running (with a pause action), then queued bids', async () => {
    const queued = bid('q1', 50, { fromQueue: true, nickname: 'kira' })
    const state = buildState({
      seq: 10,
      lots,
      timer: timer({ state: 'running', endsAtMs: T0_MS + 60_000, runningSinceMs: T0_MS }),
      pending: [queued, { ...queued, id: 'q2' }],
    })
    const { wrapper, api, fake } = await mountWheel({ state })
    const reason = () => wrapper.find('[data-test="wheel-spin-reason"]')
    expect(reason().text()).toContain('Stop the timer first')
    // The main button does what helps (WH-05); the hub still says why it does nothing.
    expect(wrapper.find('[data-test="wheel-spin"]').exists()).toBe(false)
    await wrapper.find('[data-test="wheel-hub"]').trigger('click')
    const pause = wrapper.find('[data-test="wheel-pause-timer"]')
    expect(pause.attributes('aria-describedby')).toBe(reason().attributes('id'))
    await pause.trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'timer.pause', payload: {} }])

    fake.events(state.auction.id, [
      {
        seq: 11,
        type: 'TimerPaused',
        at: T0,
        actor: { kind: 'streamer' },
        ops: [{ op: 'timer', timer: timer({ state: 'paused' }) }],
      },
    ])
    await flushPromises()
    expect(reason().text()).toContain('2 bids are waiting')
    expect(wrapper.find('[data-test="wheel-go-queue"]').exists()).toBe(true)
  })

  it('plays a spin, reveals the winner once and confirms it', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] })
    const { wrapper, fake, state, api } = await mountWheel()
    const spun = buildSpin(lots, 500, { seq: 11, startAtMs: clock + 500, durationMs: 4000 })
    fake.events(state.auction.id, [spinEvent(11, spun)])
    await flushPromises()
    expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="wheel-spin"]').attributes('aria-busy')).toBe('true')
    expect(wrapper.find('[data-test="wheel-subtitle"]').text()).toContain('spinning…')

    // The server clock passes the end; the next frame stops the wheel.
    clock += 4500
    vi.advanceTimersByTime(20)
    await flushPromises()
    // The wheel celebrates first: the dialog and the toolbar button wait.
    expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
    const showResult = () => wrapper.get('[data-test="wheel-show-result"]')
    expect(showResult().attributes('disabled')).toBeDefined()
    vi.advanceTimersByTime(900)
    await flushPromises()
    // It keeps its place under the dialog, so nothing moves when that opens or closes.
    expect(showResult().attributes('disabled')).toBeUndefined()
    // The result opens as a dialog by itself.
    expect(page().find('[data-test="wheel-winner-name"]').text()).toBe('Frieren')
    expect(page().find('[data-test="wheel-winner-chance"]').text()).toBe('70.00%')
    expect(page().find('[data-test="wheel-winner-at-or-below"]').text()).toBe('100.00%')
    expect(page().find('[data-test="wheel-winner"]').text()).toContain('Spin #11')
    expect(wrapper.find('[data-test="wheel-announcer"]').text()).toBe('The wheel picked Frieren.')
    expect(wrapper.find('[data-test="wheel-subtitle"]').text()).toContain('winner: Frieren')

    await page().find('[data-test="wheel-confirm"]').trigger('click')
    await flushPromises()
    await page().find('[data-test="wheel-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toContainEqual({
      type: 'wheel.confirm',
      payload: { spinSeq: 11 },
    })
  })

  it('shows a stale spin and does not offer Confirm', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000, current: false })
    const { wrapper } = await mountWheel({ state: buildState({ seq: 10, lots, spin: spun }) })
    // Joined after the end: the dialog stays closed until asked for.
    expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
    await openResult(wrapper)
    expect(page().find('[data-test="wheel-winner-stale"]').exists()).toBe(true)
    expect(page().find('[data-test="wheel-confirm"]').exists()).toBe(false)
    // Joined after the end: the result is shown but not announced again.
    expect(wrapper.find('[data-test="wheel-announcer"]').text()).toBe('')
  })

  it('lists the participants largest first without Hide amounts', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const { wrapper } = await mountWheel({ state: buildState({ seq: 10, lots, spin: spun }) })
    expect(slotNames(wrapper)).toEqual(['Frieren', 'Hades II', 'Elden Ring'])
  })

  it('hides chances with Hide amounts', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const { wrapper } = await mountWheel({
      state: buildState({ seq: 10, lots, spin: spun }),
      settings: { display: { ...defaultSettings().display, hideAmounts: true } },
    })
    expect(wrapper.find('[data-test="wheel-slots"]').text()).not.toContain('%')
    expect(wrapper.find('[data-test="wheel-slots"]').text()).not.toContain('pts')
    // The order is a standing too (M3 review H8): the wheel's own order, not largest first.
    expect(slotNames(wrapper)).toEqual(['Elden Ring', 'Hades II', 'Frieren'])
    await openResult(wrapper)
    expect(page().find('[data-test="wheel-winner-chance"]').text()).toBe('•••••')
    expect(page().find('[data-test="wheel-winner-points"]').exists()).toBe(false)
  })

  it('refuses confirm while bids wait and links to the queue', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const state = buildState({
      seq: 10,
      lots,
      spin: spun,
      pending: [bid('q1', 5, { fromQueue: true })],
    })
    const { wrapper, router } = await mountWheel({ state })
    await openResult(wrapper)
    await page().find('[data-test="wheel-confirm"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="wheel-confirm-queue"]').text()).toContain('1 bid is still')
    const go = page()
      .findAll('[data-test="wheel-confirm-queue"] button')
      .find((b) => b.text().includes('Go to the queue'))
    await go?.trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/?focus=queue')
  })
})

describe('WheelView — own list', () => {
  it('starts on the own list without a live auction, imports pasted text and spins it', async () => {
    let saved: unknown
    const drawn: Spin = {
      ...buildSpin(
        [
          { id: '', name: 'Alice', effective: 5 },
          { id: '', name: 'Bob', effective: 1 },
        ],
        0,
      ),
      id: 'own-1',
      seq: undefined,
      startAtMs: T0_MS - 60_000,
    }
    const { wrapper, api } = await mountWheel({
      noAuction: true,
      routes: {
        'PUT /api/v1/wheel': (request) => {
          saved = request.body
          return json(200, {
            version: 1,
            items: (request.body as { items: unknown }).items,
            spin: null,
          })
        },
        'POST /api/v1/wheel/spin': () => json(200, { spin: drawn, game: null }),
      },
    })
    expect(wrapper.find('[data-test="own-list"]').exists()).toBe(true)
    await wrapper.find('textarea').setValue('Alice,5\nBob')
    await wrapper.find('[data-test="own-paste-add"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-test="own-table"] tbody tr')).toHaveLength(2)

    await wrapper.find('[data-test="wheel-spin"]').trigger('click')
    await flushPromises()
    expect(saved).toEqual({
      version: 0,
      items: [
        { name: 'Alice', amount: 5 },
        { name: 'Bob', amount: 1 },
      ],
    })
    const post = api.requests.find((r) => r.url === '/api/v1/wheel/spin')
    expect(post?.body).toMatchObject({ version: 1 })
    await openResult(wrapper)
    expect(page().find('[data-test="wheel-winner-name"]').text()).toBe('Alice')
  })

  it('plays an own spin from another tab', async () => {
    const { wrapper, router } = await mountWheel({ noAuction: true })
    expect(router.currentRoute.value.path).toBe('/wheel')
    emitWheelMessage({
      version: 0,
      spin: {
        ...buildSpin([{ id: '', name: 'Zed', effective: 3 }], 0),
        id: 'other-tab',
        seq: undefined,
        startAtMs: T0_MS - 60_000,
      },
    })
    await flushPromises()
    // The list is empty (version 0) while the spin was drawn on it: still shown as the result.
    await openResult(wrapper)
    expect(page().find('[data-test="wheel-winner-name"]').text()).toBe('Zed')
  })
})

describe('WheelView — review regressions', () => {
  it('never reopens the confirm dialog for a newer spin; focus returns to Spin (M2)', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] })
    const { wrapper, fake, state } = await mountWheel()
    const a = buildSpin(lots, 500, { seq: 11, startAtMs: clock, durationMs: 4000 })
    fake.events(state.auction.id, [spinEvent(11, a)])
    clock += 4500
    vi.advanceTimersByTime(4500)
    await flushPromises()
    await openResult(wrapper)
    await page().find('[data-test="wheel-confirm"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="wheel-confirm-form"]').exists()).toBe(true)

    const b = { ...buildSpin(lots, 50, { seq: 12, startAtMs: clock, durationMs: 4000 }), id: 'b' }
    fake.events(state.auction.id, [spinEvent(12, b)])
    await flushPromises()
    expect(page().find('[data-test="wheel-confirm-form"]').exists()).toBe(false)
    expect(document.activeElement?.getAttribute('data-test')).toBe('wheel-spin')
    clock += 4500
    vi.advanceTimersByTime(4500)
    await flushPromises()
    expect(page().find('[data-test="wheel-confirm-form"]').exists()).toBe(false)
  })

  it('shows the result again, confirmed, once the auction ends with this spin', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const { wrapper, fake, state } = await mountWheel({
      state: buildState({ seq: 10, lots, spin: spun }),
    })
    expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
    const ended = {
      ...state.auction,
      status: 'ended',
      winner: {
        lotId: 'l1',
        lotName: 'Elden Ring',
        total: 100,
        effective: 100,
        method: 'wheel',
        poolTotal: 1000,
        atOrBelow: 100,
        spinSeq: 9,
      },
    }
    fake.events(state.auction.id, [
      {
        seq: 11,
        type: 'AuctionEnded',
        at: T0,
        actor: { kind: 'streamer' },
        ops: [
          { op: 'auction', auction: ended },
          { op: 'spin.current', current: false },
        ],
      },
    ])
    await flushPromises()
    expect(page().find('[data-test="wheel-winner"]').text()).toContain('Confirmed')
    expect(page().find('[data-test="wheel-confirm"]').exists()).toBe(false)
    expect(document.activeElement?.getAttribute('data-test')).toBe('wheel-winner-close')
    void wrapper
  })

  it('the queue refusal goes away once the queue it was about is worked through (M3 review L21)', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const initial = buildState({ seq: 10, lots, spin: spun })
    const { wrapper, fake, state } = await mountWheel({
      state: initial,
      routes: {
        [`POST /api/v1/auctions/${initial.auction.id}/commands`]: () =>
          json(409, { code: 'queue_not_empty', message: 'x', count: 1 }),
      },
    })
    await openResult(wrapper)
    await page().find('[data-test="wheel-confirm"]').trigger('click')
    await flushPromises()
    await page().find('[data-test="wheel-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="wheel-confirm-queue"]').exists()).toBe(true)
    const queued = bid('q1', 5, { fromQueue: true })
    const at = { at: T0, actor: { kind: 'streamer' as const } }
    fake.events(state.auction.id, [
      {
        seq: 11,
        type: 'BidQueued',
        ...at,
        ops: [{ op: 'bid.add', where: 'pending', bid: queued }],
      },
    ])
    await flushPromises()
    expect(page().find('[data-test="wheel-confirm-queue"]').exists()).toBe(true)
    fake.events(state.auction.id, [
      { seq: 12, type: 'BidRejected', ...at, ops: [{ op: 'bid.remove', bidId: 'q1' }] },
    ])
    await flushPromises()
    expect(page().find('[data-test="wheel-confirm-queue"]').exists()).toBe(false)
  })

  it('leaving the page while a confirm is out still offers to settle that auction (M3 review M25)', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const initial = buildState({ seq: 10, lots, spin: spun })
    const answer = deferred<Response>()
    const { wrapper, api } = await mountWheel({
      state: initial,
      routes: {
        [`POST /api/v1/auctions/${initial.auction.id}/commands`]: () => answer.promise,
        [`GET /api/v1/auctions/${initial.auction.id}/redemptions`]: () =>
          json(200, {
            auctionId: initial.auction.id,
            count: 0,
            limit: 10_000,
            hasWinner: true,
            groups: [],
            modes: [],
          }),
      },
    })
    await openResult(wrapper)
    await page().find('[data-test="wheel-confirm"]').trigger('click')
    await flushPromises()
    await page().find('[data-test="wheel-confirm-submit"]').trigger('click')
    await flushPromises()
    useAuctionStore().leave() // back to the board: the wheel page leaves the auction
    await flushPromises()
    answer.resolve(json(200, { seq: 11, firstSeq: 11 }))
    await flushPromises()
    expect(api.requests.map((r) => `${r.method} ${r.url}`)).toContain(
      `GET /api/v1/auctions/${initial.auction.id}/redemptions`,
    )
  })

  it('explains a list that failed to load in own-list words (M3 review L20)', async () => {
    const { wrapper } = await mountWheel({
      noAuction: true,
      routes: { 'GET /api/v1/wheel': () => json(503, { code: 'unavailable', message: 'x' }) },
    })
    const reason = wrapper.find('[data-test="wheel-spin-reason"]').text()
    expect(reason).toContain('Your list didn’t load')
    expect(reason).not.toContain('auction')
  })

  describe('M3 review M19: one result dialog, for the wheel on screen', () => {
    const endedBy = (state: AuctionState): LiveEvent => ({
      seq: 11,
      type: 'AuctionEnded',
      at: T0,
      actor: { kind: 'streamer' },
      ops: [
        {
          op: 'auction',
          auction: {
            ...state.auction,
            status: 'ended',
            winner: {
              lotId: 'l1',
              lotName: 'Elden Ring',
              total: 100,
              effective: 100,
              method: 'wheel',
              poolTotal: 1000,
              atOrBelow: 100,
              spinSeq: 9,
            },
          },
        },
        { op: 'spin.current', current: false },
      ],
    })
    const ownWithSpin = () =>
      json(200, {
        version: 1,
        items: [{ name: 'Zed', amount: 3 }],
        spin: {
          ...buildSpin([{ id: '', name: 'Zed', effective: 3 }], 0),
          id: 'own-done',
          seq: undefined,
          startAtMs: T0_MS - 60_000,
        },
      })

    it('waits for the settle dialog to close before showing the confirmed result', async () => {
      const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
      const { fake, state } = await mountWheel({
        state: buildState({ seq: 10, lots, spin: spun }),
      })
      const settle = useSettleStore()
      settle.open = true // offered right after the confirm
      fake.events(state.auction.id, [endedBy(state)])
      await flushPromises()
      expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
      settle.open = false
      await flushPromises()
      expect(page().find('[data-test="wheel-winner"]').text()).toContain('Confirmed')
    })

    it('closes the result when the settle dialog opens over it', async () => {
      const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
      const { fake, state } = await mountWheel({
        state: buildState({ seq: 10, lots, spin: spun }),
      })
      fake.events(state.auction.id, [endedBy(state)])
      await flushPromises()
      expect(page().find('[data-test="wheel-winner"]').exists()).toBe(true)
      const settle = useSettleStore()
      settle.open = true
      await flushPromises()
      expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
      settle.open = false
      await flushPromises()
      expect(page().find('[data-test="wheel-winner"]').text()).toContain('Confirmed')
    })

    it('an auction confirmed in another tab does not open the own list result', async () => {
      const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
      const { fake, state } = await mountWheel({
        state: buildState({ seq: 10, lots, spin: spun }),
        path: '/wheel?source=own',
        routes: { 'GET /api/v1/wheel': ownWithSpin },
      })
      expect(page().get('[data-test="wheel-show-result"]').attributes('disabled')).toBeUndefined()
      fake.events(state.auction.id, [endedBy(state)])
      await flushPromises()
      expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
    })

    it("switching wheels closes the other wheel's result", async () => {
      const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
      const { wrapper, router } = await mountWheel({
        state: buildState({ seq: 10, lots, spin: spun }),
        path: '/wheel?source=own',
        routes: { 'GET /api/v1/wheel': ownWithSpin },
      })
      await openResult(wrapper)
      expect(page().find('[data-test="wheel-winner-name"]').text()).toBe('Zed')
      await router.replace({ query: { source: 'auction' } })
      await flushPromises()
      expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
    })
  })

  it('does not announce an own result after the list changed mid-spin; the editor is read-only while spinning (M3)', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] })
    const items = [
      { name: 'Alice', amount: 1 },
      { name: 'Bob', amount: 3 },
    ]
    const { wrapper } = await mountWheel({
      noAuction: true,
      routes: {
        'GET /api/v1/wheel': () => json(200, { version: 1, items, spin: null }),
        'PUT /api/v1/wheel': () =>
          json(200, { version: 2, items: [{ name: 'Alice', amount: 2 }, items[1]], spin: null }),
      },
    })
    const s = buildSpin(
      [
        { id: '', name: 'Alice', effective: 1 },
        { id: '', name: 'Bob', effective: 3 },
      ],
      2,
      { startAtMs: clock, durationMs: 4000, current: true },
    )
    emitWheelMessage({ version: 1, spin: s })
    await flushPromises()
    expect(wrapper.find('[data-test="own-locked"]').exists()).toBe(true)
    const name = wrapper.find('[data-test="own-table"] input')
    expect(name.attributes('readonly')).toBeDefined()
    // A change that still gets through (another tab, the store) hides the result: no card, no announcement.
    useOwnWheelStore().setItems([{ name: 'Alice', amount: 2 }, items[1]!])
    clock += 4500
    vi.advanceTimersByTime(4500)
    await flushPromises()
    expect(page().find('[data-test="wheel-winner"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="wheel-show-result"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-test="wheel-announcer"]').text()).toBe('')
    expect(wrapper.find('[data-test="own-locked"]').exists()).toBe(false)
  })

  it('keeps focus when a name is renamed and Tab moves to the amount (M4)', async () => {
    const { wrapper } = await mountWheel({
      noAuction: true,
      routes: {
        'GET /api/v1/wheel': () =>
          json(200, {
            version: 1,
            items: [
              { name: 'Alice', amount: 1 },
              { name: 'Bob', amount: 2 },
            ],
            spin: null,
          }),
        'PUT /api/v1/wheel': () =>
          json(200, {
            version: 2,
            items: [
              { name: 'Alicia', amount: 1 },
              { name: 'Bob', amount: 2 },
            ],
            spin: null,
          }),
      },
    })
    const inputs = wrapper.findAll('[data-test="own-table"] input')
    expect(inputs).toHaveLength(4)
    const name = inputs[0]!.element as HTMLInputElement
    const amount = inputs[1]!.element as HTMLInputElement
    name.value = 'Alicia'
    amount.focus()
    name.dispatchEvent(new Event('change'))
    await flushPromises()
    expect(document.activeElement).toBe(amount)
    await useOwnWheelStore().flush()
    await flushPromises()
    expect(document.activeElement).toBe(amount)
    expect(wrapper.findAll('[data-test="own-table"] input')[0]!.element).toBe(name)
  })

  it('after removing a row, focus goes to the row that took its place (M4)', async () => {
    const { wrapper } = await mountWheel({
      noAuction: true,
      routes: {
        'GET /api/v1/wheel': () =>
          json(200, {
            version: 1,
            items: [
              { name: 'A', amount: 1 },
              { name: 'B', amount: 1 },
              { name: 'C', amount: 1 },
            ],
            spin: null,
          }),
      },
    })
    const rowsBefore = wrapper.findAll('[data-test="own-table"] tbody tr')
    const bRow = rowsBefore[1]!.element
    const remove = () => wrapper.findAll('[data-test="own-remove"]')
    await remove()[0]!.trigger('click')
    await flushPromises()
    // Row B kept its element (stable keys) and its remove button has focus.
    expect(wrapper.findAll('[data-test="own-table"] tbody tr')[0]!.element).toBe(bRow)
    expect(document.activeElement).toBe(remove()[0]!.element)
    await remove()[1]!.trigger('click') // the last row: focus moves to the new last row
    await flushPromises()
    expect(document.activeElement).toBe(remove()[0]!.element)
  })

  it('the debug overlay shows a spin that finished before the page loaded (nit)', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const { wrapper } = await mountWheel({
      path: '/wheel?wheelDebug=1',
      state: buildState({ seq: 10, lots, spin: spun }),
    })
    expect(wrapper.find('[data-test="wheel-debug"]').text()).toContain('p 1.0000')
  })

  it('shows the debug overlay only in dev builds and drops the flag when switching source', async () => {
    const dev = await mountWheel({ path: '/wheel?wheelDebug=1' })
    expect(dev.wrapper.find('[data-test="wheel-debug"]').exists()).toBe(true)
    const own = dev.wrapper.findAll('[data-test="wheel-source"] [role="radio"]')[1]
    await own?.trigger('click')
    await flushPromises()
    expect(dev.router.currentRoute.value.query).toEqual({ source: 'own' })
    for (const wrapper of mounted.splice(0)) wrapper.unmount()
    setRealtimeClient(undefined)

    vi.stubEnv('DEV', false)
    const prod = await mountWheel({ path: '/wheel?wheelDebug=1' })
    expect(prod.wrapper.find('[data-test="wheel-debug"]').exists()).toBe(false)
    vi.unstubAllEnvs()
  })

  it('own list: a conflict says so in own-list words; a failed save before a spin toasts once', async () => {
    let putCalls = 0
    const { wrapper } = await mountWheel({
      noAuction: true,
      routes: {
        'GET /api/v1/wheel': () =>
          json(200, { version: 1, items: [{ name: 'A', amount: 1 }], spin: null }),
        'PUT /api/v1/wheel': () => {
          putCalls += 1
          return json(400, { code: 'invalid', message: '' })
        },
        'POST /api/v1/wheel/spin': () => json(409, { code: 'conflict', message: '', seq: 2 }),
      },
    })
    const toasts = useToast()
    useOwnWheelStore().setItems([{ name: 'B', amount: 1 }])
    await wrapper.find('[data-test="wheel-spin"]').trigger('click')
    await flushPromises()
    expect(putCalls).toBe(1)
    expect(toasts.toasts.filter((x) => x.tone === 'danger')).toHaveLength(1)
    expect(toasts.toasts[0]?.message).toContain('Couldn’t save your list.')
    toasts.clearAll()

    // Now the list is clean (reloaded) and the spin itself conflicts.
    await useOwnWheelStore().load()
    useOwnWheelStore().$patch({ dirty: false })
    await wrapper.find('[data-test="wheel-spin"]').trigger('click')
    await flushPromises()
    expect(toasts.toasts.map((x) => x.message)).toContain(
      'Your list was changed in another tab. Showing the latest version.',
    )
  })

  it('warns before copying when lot amounts are cut to 10⁹ (minor 4)', async () => {
    const big = lot('l9', 9, 'Huge', [bid('b9', 1_000_000_000), bid('b10', 500_000_000)])
    const { wrapper } = await mountWheel({
      path: '/wheel?source=own',
      state: buildState({ seq: 10, lots: [...lots, big] }),
    })
    await wrapper.find('[data-test="own-copy"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="own-copy-clamped"]').text()).toContain(
      '1 lot has more than 1,000,000,000 points',
    )
    await page().find('[data-test="own-ask-confirm"]').trigger('click')
    expect(useOwnWheelStore().items).toContainEqual({ name: 'Huge', amount: 1_000_000_000 })
  })

  it('shows a neutral loading state, not the own list, until the auction is found (QA BUG-02)', async () => {
    const fake = createFakeRealtime(() => clock)
    setRealtimeClient(fake)
    let answer!: (r: Response) => void
    mockApi({
      'GET /api/v1/auctions/current': () => new Promise<Response>((r) => (answer = r)),
      'GET /api/v1/settings': () => json(200, defaultSettings()),
      'GET /api/v1/wheel': () =>
        json(200, { version: 1, items: [{ name: 'Alice', amount: 1 }], spin: null }),
    })
    const view = await mountView(WheelView, '/wheel', { me, attach: true })
    mounted.push(view.wrapper)
    await flushPromises()
    expect(view.wrapper.find('[data-test="wheel-loading"]').exists()).toBe(true)
    expect(view.wrapper.find('[data-test="own-list"]').exists()).toBe(false)
    expect(view.wrapper.find('[data-test="wheel-subtitle"]').exists()).toBe(false)
    const state = buildState({ seq: 10, lots })
    answer(json(200, { auction: summaryOf(state) }))
    await flushPromises()
    fake.snapshot(state.auction.id, state)
    await flushPromises()
    expect(view.wrapper.find('[data-test="wheel-loading"]').exists()).toBe(false)
    expect(view.wrapper.find('[data-test="wheel-subtitle"]').text()).toContain('3 lots')
    expect(view.wrapper.find('[data-test="own-list"]').exists()).toBe(false)
  })

  it('says the own list is full when adding at 2,000 entries', async () => {
    const full = Array.from({ length: 2000 }, (_, i) => ({ name: `p${i}`, amount: 1 }))
    const { wrapper } = await mountWheel({
      noAuction: true,
      routes: { 'GET /api/v1/wheel': () => json(200, { version: 1, items: full, spin: null }) },
    })
    expect(wrapper.find('[data-test="own-full"]').text()).toContain('at most 2,000 entries')
    await wrapper.find('[data-test="own-add"] input').setValue('One more')
    await wrapper.find('[data-test="own-add"]').trigger('submit')
    expect(wrapper.find('[data-test="own-add-error"]').text()).toContain('The list is full')
    // QA M2 NEW-01: the message is shown once, not as hint and alert together.
    expect(wrapper.find('[data-test="own-full"]').exists()).toBe(false)
    expect(wrapper.text().split('The list is full').length - 1).toBe(1)
    expect(useOwnWheelStore().items).toHaveLength(2000)
  })
})

describe('WheelView — design update (wheel page)', () => {
  it('spins from the hub in the middle of the wheel', async () => {
    const { wrapper, api } = await mountWheel()
    await wrapper.find('[data-test="wheel-hub"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'wheel.spin', payload: {} }])
  })

  it('the hub does nothing while spinning is blocked and points at the reason', async () => {
    const state = buildState({
      seq: 10,
      lots,
      timer: timer({ state: 'running', endsAtMs: T0_MS + 60_000, runningSinceMs: T0_MS }),
    })
    const { wrapper, api } = await mountWheel({ state })
    const hub = wrapper.find('[data-test="wheel-hub"]')
    expect(hub.attributes('aria-disabled')).toBe('true')
    expect(hub.attributes('aria-describedby')).toBe(
      wrapper.find('[data-test="wheel-spin-reason"]').attributes('id'),
    )
    await hub.trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([])
  })

  it('opens spin settings from the toolbar and saves them to the account', async () => {
    let saved: Settings | undefined
    const { wrapper } = await mountWheel({
      routes: {
        'PUT /api/v1/settings': (request) => {
          saved = request.body as Settings
          return json(200, { ...saved, version: saved.version + 1 })
        },
      },
    })
    const chip = wrapper.find('[data-test="wheel-settings-open"]')
    expect(chip.text()).toBe('Normal · 12 s')
    await chip.trigger('click')
    await flushPromises()
    const form = page().find('[data-test="wheel-settings-form"]')
    expect(form.exists()).toBe(true)
    const random = form.findAll('[role="radio"]').find((r) => r.text() === 'Random')
    await random?.trigger('click')
    await page().find('[data-test="wheel-settings-form"]').trigger('submit')
    await flushPromises()
    expect(saved?.wheel.duration.mode).toBe('random')
    expect(page().find('[data-test="wheel-settings-form"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="wheel-settings-open"]').text()).toBe('Normal · 8–16 s')
  })
})

describe('WheelView — Hide amounts everywhere (review)', () => {
  const hidden = { display: { ...defaultSettings().display, hideAmounts: true } }

  it('masks chances while the settings failed to load', async () => {
    const { wrapper } = await mountWheel({
      routes: { 'GET /api/v1/settings': () => json(503, { code: 'unavailable', message: 'x' }) },
    })
    expect(wrapper.find('[data-test="wheel-slots"]').text()).not.toContain('%')
    expect(wrapper.get('[data-test="settings-failed"]').text()).toContain(
      'amounts and chances stay hidden',
    )
  })

  it('a copied blind auction stays masked in the own list and on the own wheel', async () => {
    const { wrapper } = await mountWheel({ path: '/wheel?source=own', settings: hidden })
    await wrapper.find('[data-test="own-copy"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="own-copy-hidden"]').text()).toContain('stay masked')
    await page().find('[data-test="own-ask-confirm"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-test="own-amount-masked"]').map((n) => n.text())).toEqual([
      '•••••',
      '•••••',
      '•••••',
    ])
    expect(wrapper.find('[data-test="own-table"] input[inputmode="numeric"]').exists()).toBe(false)
    expect(wrapper.get('[data-test="own-total"]').text()).toContain('•••••')
    expect(wrapper.get('[data-test="own-total"]').text()).not.toContain('1,000')
    expect(wrapper.find('[data-test="wheel-slots"]').text()).not.toContain('%')

    // "Show amounts" unmasks the editor only, for editing.
    await wrapper.get('[data-test="own-show-amounts"] button').trigger('click')
    expect(wrapper.findAll('[data-test="own-amount-masked"]')).toHaveLength(0)
    expect(wrapper.get('[data-test="own-total"]').text()).toContain('1,000')
    expect(wrapper.find('[data-test="wheel-slots"]').text()).not.toContain('%')
  })

  it('"Show amounts" is off again when the page is opened again', async () => {
    const first = await mountWheel({ path: '/wheel?source=own', settings: hidden })
    await first.wrapper.find('[data-test="own-copy"]').trigger('click')
    await flushPromises()
    await page().find('[data-test="own-ask-confirm"]').trigger('click')
    await flushPromises()
    await first.wrapper.get('[data-test="own-show-amounts"] button').trigger('click')
    expect(first.wrapper.findAll('[data-test="own-amount-masked"]')).toHaveLength(0)
    first.wrapper.unmount()
    const second = await mountWheel({
      path: '/wheel?source=own',
      settings: hidden,
      routes: {
        'GET /api/v1/wheel': () =>
          json(200, { version: 1, items: [{ name: 'A', amount: 5 }], spin: null }),
      },
    })
    expect(second.wrapper.findAll('[data-test="own-amount-masked"]')).toHaveLength(1)
  })
})
