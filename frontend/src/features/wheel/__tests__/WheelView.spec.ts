import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises } from '@vue/test-utils'
import { setRealtimeClient, emitWheelMessage } from '@/shared/api/ws'
import { json, mockApi, type Handler } from '@/__tests__/fetchMock'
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

const lots = [
  lot('l1', 1, 'Elden Ring', [bid('b1', 100)]),
  lot('l2', 2, 'Hades II', [bid('b2', 200)]),
  lot('l3', 3, 'Frieren', [bid('b3', 700)]),
]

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
    'GET /api/v1/wheel': () => json(200, { version: 0, items: [], spin: null }),
    [`POST /api/v1/auctions/${state.auction.id}/commands`]: () => {
      seq += 1
      return json(200, { seq, firstSeq: seq })
    },
    ...options.routes,
  })
  const view = await mountView(WheelView, options.path ?? '/wheel', { me })
  mounted.push(view.wrapper)
  await flushPromises()
  if (!options.noAuction) fake.snapshot(state.auction.id, state)
  await flushPromises()
  return { ...view, fake, api, state }
}

const page = () => new DOMWrapper(document.body)

beforeEach(() => {
  clock = T0_MS
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null)
})

afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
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
    await wrapper.find('[data-test="wheel-spin"]').trigger('click')
    await wrapper.find('[data-test="wheel-pause-timer"]').trigger('click')
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'timer.pause', payload: {} }])
    expect(wrapper.find('[data-test="wheel-spin"]').attributes('aria-describedby')).toBe(
      reason().attributes('id'),
    )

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
    expect(reason().text()).toContain('2 bids are still waiting')
    expect(wrapper.find('[data-test="wheel-go-queue"]').exists()).toBe(true)
  })

  it('plays a spin, reveals the winner once and confirms it', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'] })
    const { wrapper, fake, state, api } = await mountWheel()
    const spun = buildSpin(lots, 500, { seq: 11, startAtMs: clock + 500, durationMs: 4000 })
    fake.events(state.auction.id, [spinEvent(11, spun)])
    await flushPromises()
    expect(wrapper.find('[data-test="wheel-winner"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="wheel-spin"]').attributes('aria-busy')).toBe('true')

    clock += 4500
    vi.advanceTimersByTime(4500)
    await flushPromises()
    expect(wrapper.find('[data-test="wheel-winner-name"]').text()).toBe('Frieren')
    expect(wrapper.find('[data-test="wheel-winner-chance"]').text()).toBe('70.00%')
    expect(wrapper.find('[data-test="wheel-winner-at-or-below"]').text()).toBe('100.00%')
    expect(wrapper.find('[data-test="wheel-announcer"]').text()).toBe('The wheel picked Frieren.')

    await wrapper.find('[data-test="wheel-confirm"]').trigger('click')
    await flushPromises()
    await page().find('[data-test="wheel-confirm-submit"]').trigger('submit')
    await flushPromises()
    expect(commands(api.requests)).toContainEqual({
      type: 'wheel.confirm',
      payload: { spinSeq: 11 },
    })
  })

  it('shows a stale spin and does not offer Confirm', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000, current: false })
    const { wrapper } = await mountWheel({ state: buildState({ seq: 10, lots, spin: spun }) })
    expect(wrapper.find('[data-test="wheel-winner-stale"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="wheel-confirm"]').exists()).toBe(false)
    // Joined after the end: the result is shown but not announced again.
    expect(wrapper.find('[data-test="wheel-announcer"]').text()).toBe('')
  })

  it('hides chances with Hide amounts', async () => {
    const spun = buildSpin(lots, 0, { seq: 9, startAtMs: T0_MS - 60_000 })
    const { wrapper } = await mountWheel({
      state: buildState({ seq: 10, lots, spin: spun }),
      settings: { display: { ...defaultSettings().display, hideAmounts: true } },
    })
    expect(wrapper.find('[data-test="wheel-slots"]').text()).not.toContain('%')
    expect(wrapper.find('[data-test="wheel-winner-chance"]').text()).toBe('•••••')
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
    await wrapper.find('[data-test="wheel-confirm"]').trigger('click')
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
        'POST /api/v1/wheel/spin': () => json(200, drawn),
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
    expect(wrapper.find('[data-test="wheel-winner-name"]').text()).toBe('Alice')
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
    expect(wrapper.find('[data-test="wheel-winner-name"]').text()).toBe('Zed')
  })
})
