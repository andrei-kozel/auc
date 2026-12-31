import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, type VueWrapper } from '@vue/test-utils'
import { emitWheelMessage, setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi, type Handler } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type {
  AuctionState,
  GameFormat,
  LiveEvent,
  Seal,
  Settings,
  Spin,
  WheelGame,
} from '@/shared/api/contract'
import { defaultSettings } from '@/features/settings/store'
import { createFakeRealtime } from '@/features/auction/__fixtures__/fakeRealtime'
import {
  T0,
  T0_MS,
  bid,
  lot,
  spin as buildSpin,
  state as buildState,
} from '@/features/auction/__fixtures__/builders'
import { commands, me, summaryOf } from '@/features/auction/__tests__/boardHarness'
import { useToast } from '@/shared/ui'
import { gameSim } from '../__fixtures__/gameSim'
import WheelView from '../views/WheelView.vue'

const lots = [
  lot('l1', 1, 'Elden Ring', [bid('b1', 100)]),
  lot('l2', 2, 'Hades II', [bid('b2', 200)]),
  lot('l3', 3, 'Frieren', [bid('b3', 700)]),
]
const slots = lots.map((l) => ({ key: l.id, weight: l.effective }))
const last = <T>(list: T[]) => list[list.length - 1]
const sealOf = (n: number): Seal => ({ id: `t-${n}`, n, hash: `${n}`.repeat(64) })

let clock = T0_MS
const mounted: VueWrapper[] = []
const page = () => new DOMWrapper(document.body)

type Ops = LiveEvent['ops']
interface Options {
  state?: AuctionState
  wheel?: Partial<Settings['wheel']>
  path?: string
  routes?: Record<string, Handler>
  /** Answers a command by its type; undefined: accepted. */
  answer?: (type: string) => Response | undefined
}

async function mountWheel(options: Options = {}) {
  const state = options.state ?? buildState({ seq: 10, lots })
  const fake = createFakeRealtime(() => clock)
  setRealtimeClient(fake)
  let live = state.seq
  const settings = defaultSettings()
  const api = mockApi({
    'GET /api/v1/auctions/current': () => json(200, { auction: summaryOf(state) }),
    'GET /api/v1/settings': () =>
      json(200, { ...settings, wheel: { ...settings.wheel, ...options.wheel } }),
    'PUT /api/v1/settings': (r) => json(200, { ...(r.body as object), version: 9 }),
    'GET /api/v1/wheel': () => json(200, { version: 0, items: [], spin: null, game: null }),
    [`POST /api/v1/auctions/${state.auction.id}/commands`]: (request) => {
      const refused = options.answer?.((request.body as { type: string }).type)
      if (refused) return refused
      return json(200, { seq: live + 1, firstSeq: live + 1 })
    },
    ...options.routes,
  })
  const { wrapper } = await mountView(WheelView, options.path ?? '/wheel', { me, attach: true })
  mounted.push(wrapper)
  await flushPromises()
  fake.snapshot(state.auction.id, state)
  await flushPromises()

  let gone = state.game?.out.length ?? 0
  return {
    wrapper,
    api,
    sent: () => commands(api.requests),
    async push(...ops: Ops) {
      live += 1
      const event = { seq: live, type: 'WheelSpun', at: T0, actor: { kind: 'streamer' }, ops }
      fake.events(state.auction.id, [event as LiveEvent])
      await flushPromises()
    },
    /** What the server sends for a round. */
    async round(played: { game: WheelGame; spin: Spin }) {
      const { left, round } = played.game
      // The op names only those that left in this round.
      const out = played.game.out.slice(gone)
      gone = played.game.out.length
      await this.push(
        { op: 'game.round', round: { left, out, round } },
        { op: 'spin', spin: { ...played.spin, seq: live + 1 } },
      )
    },
    text: (name: string) => wrapper.find(`[data-test="${name}"]`).text(),
    has: (name: string) => page().find(`[data-test="${name}"]`).exists(),
    click: async (name: string) => {
      await page().get(`[data-test="${name}"]`).trigger('click')
      await flushPromises()
    },
    rows: () => wrapper.findAll('[data-test="wheel-slots"] li').map((li) => li.text()),
  }
}

/** Moves the server clock and the timers. */
async function pass(ms: number) {
  for (let left = ms; left > 0; left -= 50) {
    clock += Math.min(50, left)
    await vi.advanceTimersByTimeAsync(Math.min(50, left))
  }
  await flushPromises()
}

const soon = () => ({ startAtMs: clock + 500, durationMs: 5000 })
const newGame = (format: GameFormat, seal?: Seal) => gameSim({ format, slots, seal })

beforeEach(() => {
  clock = T0_MS
  window.sessionStorage.clear()
  vi.useFakeTimers({
    toFake: [
      'setTimeout',
      'clearTimeout',
      'setInterval',
      'clearInterval',
      'requestAnimationFrame',
      'cancelAnimationFrame',
      'performance',
    ],
  })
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

describe('a Dropout on the auction wheel (M7-01)', () => {
  it('plays from Start to the confirmed winner, the rounds by themselves', async () => {
    const w = await mountWheel({ wheel: { format: 'dropout' } })
    const sim = newGame('dropout')
    expect(w.text('wheel-spin')).toBe('Start')
    await w.click('wheel-spin')
    expect(w.sent()).toEqual([
      { type: 'wheel.start', payload: { format: 'dropout', group: 2, show: 10 } },
    ])
    // The first round waits for the game, to name it.
    await w.push({ op: 'game', game: sim.game })
    expect(last(w.sent())).toEqual({ type: 'wheel.spin', payload: { game: 'g-1' } })
    expect(w.text('game-round')).toBe('Round 1 of 2 · 3 left')

    await w.round(sim.play('l3', soon()))
    expect(w.text('wheel-spin')).toMatch(/^Spinning · result in \d s$/)
    // Nothing tells the result while the wheel turns.
    await pass(5000)
    expect(w.text('game-round')).toBe('Round 1 of 2 · 3 left')
    expect(w.text('game-result')).toBe('')
    expect(w.wrapper.findAll('.slots__row--out')).toHaveLength(0)
    expect(w.text('wheel-announcer')).toBe('')

    await pass(600)
    expect(w.text('game-round')).toBe('Round 1 of 2 · 2 left')
    expect(w.text('game-result')).toBe('Frieren dropped out')
    expect(w.text('wheel-announcer')).toBe('Frieren dropped out')
    expect(w.has('wheel-winner')).toBe(false)
    expect(w.rows()[2]).toContain('Frieren')
    expect(w.wrapper.findAll('s.slots__name').map((s) => s.text())).toEqual(['Frieren'])
    // The chances are those of the start.
    expect(w.rows()[0]).toContain('20.00%')

    const before = w.sent().length
    await pass(2000)
    expect(w.sent()).toHaveLength(before)
    await pass(600)
    expect(w.sent()).toHaveLength(before + 1)
    expect(last(w.sent())).toEqual({ type: 'wheel.spin', payload: { game: 'g-1' } })

    await w.round(sim.play('l1', soon()))
    await pass(5600)
    // First the loser leaves, then the winner is celebrated.
    expect(w.text('game-result')).toBe('Elden Ring dropped out')
    expect(w.has('wheel-winner')).toBe(false)
    // Until the result is there, one more press starts nothing (it would lose the result).
    const played = w.sent().length
    for (const wait of [850, 850]) {
      expect(w.text('wheel-spin')).toBe('Next round')
      expect(page().get('[data-test="wheel-spin"]').attributes('aria-disabled')).toBe('true')
      await w.click('wheel-spin')
      await w.click('wheel-hub')
      expect(w.has('wheel-winner')).toBe(false)
      await pass(wait)
    }
    await pass(200)
    expect(w.sent()).toHaveLength(played)
    // Nor does a key that was meant for that button: the dialog's focus is on the winner.
    expect(document.activeElement?.getAttribute('data-test')).toBe('wheel-winner-name')
    expect(page().get('[data-test="wheel-winner-name"]').text()).toBe('Hades II')
    expect(page().get('[data-test="wheel-winner-chance"]').text()).toBe('20.00%')
    expect(page().get('[data-test="wheel-winner-at-or-below"]').text()).toBe('30.00%')
    await w.click('wheel-confirm')
    await page().get('[data-test="wheel-confirm-submit"]').trigger('click')
    await flushPromises()
    expect(last(w.sent())).toEqual({ type: 'wheel.confirm', payload: { spinSeq: 13 } })
    // The game is over: nothing plays on.
    await pass(10_000)
    expect(last(w.sent())?.type).toBe('wheel.confirm')
  })

  it('does not play rounds in a tab that did not start the game, but the button does', async () => {
    const sim = newGame('dropoutClassic')
    const w = await mountWheel()
    await w.push({ op: 'game', game: sim.game })
    await w.round(sim.play('l1', soon()))
    await pass(20_000)
    expect(w.sent()).toEqual([])
    expect(w.text('wheel-spin')).toBe('Next round')
    await w.click('wheel-spin')
    expect(w.sent()).toEqual([{ type: 'wheel.spin', payload: { game: 'g-1' } }])
    // Taking over: the next rounds play here.
    await w.click('game-auto')
    expect(w.text('game-auto')).toBe('Pause')
  })

  it('opened mid-spin: the snapshot knows the result, the page does not tell it', async () => {
    const sim = newGame('dropout')
    sim.play('l3')
    const end = sim.play('l2', { seq: 9, startAtMs: clock - 2000, durationMs: 5000 })
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: end.game, spin: end.spin }),
    })
    expect(w.text('game-round')).toBe('Round 2 of 2 · 2 left')
    expect(w.rows().filter((r) => r.includes('out'))).toHaveLength(1)
    expect(w.wrapper.html()).not.toContain('The game is over')
    expect(w.has('wheel-show-result')).toBe(false)
    await pass(3100)
    await pass(1800)
    expect(page().get('[data-test="wheel-winner-name"]').text()).toBe('Elden Ring')
  })

  it('goes on after a refresh of the tab that started it', async () => {
    window.sessionStorage.setItem('auc.wheelGame', 'g-1')
    const sim = newGame('dropout')
    const one = sim.play('l3', { seq: 9, startAtMs: clock - 60_000, durationMs: 5000 })
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: one.game, spin: one.spin }),
    })
    expect(w.sent()).toEqual([])
    await pass(1100)
    expect(w.sent()).toEqual([{ type: 'wheel.spin', payload: { game: 'g-1' } }])
  })

  it('stops quietly when the server says the game is over', async () => {
    window.sessionStorage.setItem('auc.wheelGame', 'g-1')
    const one = newGame('dropout').play('l3', { startAtMs: clock - 60_000 })
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: one.game, spin: one.spin }),
      answer: () => json(409, { code: 'spin_stale', message: '' }),
    })
    await pass(1100)
    await pass(20_000)
    expect(w.sent()).toHaveLength(1)
    expect(useToast().toasts.length).toBe(0)
    expect(w.text('game-auto')).toBe('Play by itself')
  })

  it('a second tab that was faster is no error', async () => {
    window.sessionStorage.setItem('auc.wheelGame', 'g-1')
    const one = newGame('dropout').play('l3', { startAtMs: clock - 60_000 })
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: one.game, spin: one.spin }),
      answer: () => json(409, { code: 'spin_in_progress', message: '' }),
    })
    await pass(1100)
    expect(useToast().toasts.length).toBe(0)
    expect(w.text('game-auto')).toBe('Pause')
  })

  it('stops when the lots change and starts again with the same format', async () => {
    const one = newGame('dropoutClassic').play('l3', { startAtMs: clock - 60_000 })
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: one.game, spin: one.spin }),
    })
    await w.push({ op: 'game.current', current: false })
    expect(w.text('game-stale')).toContain('The lots changed')
    expect(w.text('wheel-spin')).toBe('Start again')
    await w.click('wheel-spin')
    expect(w.sent()).toEqual([
      { type: 'wheel.start', payload: { format: 'dropoutClassic', group: 2, show: 10 } },
    ])
  })

  it('bids that come in do not stop the rounds, only the confirmation', async () => {
    const sim = newGame('dropout')
    const one = sim.play('l3', { startAtMs: clock - 60_000 })
    const queued = bid('q1', 50, { fromQueue: true, nickname: 'kira' })
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: one.game, spin: one.spin, pending: [queued] }),
    })
    expect(w.has('wheel-spin-reason')).toBe(false)
    expect(w.text('game-queued')).toContain('1 bid came in')
    await w.click('wheel-spin')
    expect(w.sent()).toEqual([{ type: 'wheel.spin', payload: { game: 'g-1' } }])
    await w.round(sim.play('l1', soon()))
    await pass(5600)
    await pass(900)
    await pass(900)
    expect(page().get('[data-test="wheel-winner-waiting"]').text()).toContain('1 bid is waiting')
    await w.click('wheel-confirm')
    expect(w.has('wheel-confirm-submit')).toBe(false)
    expect(w.text('wheel-spin-reason')).toContain('then confirm the winner')
  })

  it('is given up after a question; its last round is never a winner', async () => {
    const sim = newGame('dropout')
    const one = sim.play('l3', { startAtMs: clock - 60_000 })
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: one.game, spin: one.spin }),
    })
    await w.click('game-give-up')
    expect(w.sent()).toEqual([])
    await w.click('game-give-up-confirm')
    expect(w.sent()).toEqual([{ type: 'wheel.cancel', payload: {} }])
    await w.push({ op: 'game' }, {
      op: 'spin.current',
      current: false,
    } as Ops[number])
    expect(w.has('game-round')).toBe(false)
    expect(w.wrapper.get('[data-test="wheel-show-result"]').attributes('disabled')).toBeDefined()
    expect(w.rows()).toHaveLength(3)
  })

  it('a game that starts closes the open result of an earlier spin', async () => {
    const w = await mountWheel()
    await w.push({ op: 'spin', spin: buildSpin(lots, 500, { seq: 11, ...soon() }) })
    await pass(5600)
    await pass(900)
    expect(w.has('wheel-winner')).toBe(true)
    await w.push({ op: 'game', game: newGame('battle').game })
    expect(w.has('wheel-winner')).toBe(false)
  })
})

describe('a Battle Royale (M7-02)', () => {
  it('says who beat whom and shows the points won', async () => {
    const sim = newGame('battle')
    const w = await mountWheel()
    await w.push({ op: 'game', game: sim.game })
    // The first duel: the two smallest.
    expect(w.wrapper.get('canvas').attributes('aria-label')).toBe('Wheel with 2 slices')
    await w.round(sim.play('l1', soon()))
    await pass(5600)
    expect(w.text('game-result')).toBe('Elden Ring beat Hades II and takes 200 points')
    expect(w.rows()[1]).toContain('300')
    expect(w.rows()[1]).toContain('+200 won')
    await w.round(sim.play('l1', soon()))
    await pass(5600)
    await pass(900)
    expect(page().get('[data-test="wheel-winner-name"]').text()).toBe('Elden Ring')
    // The chance it had when the game started.
    expect(page().get('[data-test="wheel-winner-chance"]').text()).toBe('10.00%')
  })

  it('hides the points when amounts are hidden', async () => {
    const one = newGame('battle').play('l1', { startAtMs: clock - 60_000 })
    const base = defaultSettings()
    const settings = { ...base, display: { ...base.display, hideAmounts: true } }
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: one.game, spin: one.spin }),
      routes: { 'GET /api/v1/settings': () => json(200, settings) },
    })
    expect(w.text('game-result')).toBe('Elden Ring beat Hades II and takes their points')
    expect(w.wrapper.text()).not.toMatch(/[1-9]00/)
    expect(w.has('wheel-points-won')).toBe(false)
  })
})

describe('format choice', () => {
  it('is made in the spin settings only, and said on their button (DT-02)', async () => {
    const w = await mountWheel()
    const formats = () => page().findAll('[data-test="game-format"] [role="radio"]')
    expect(formats()).toHaveLength(0)
    expect(w.text('wheel-settings-open')).toBe('Normal · 12 s')
    await w.click('wheel-settings-open')
    expect(formats().map((f) => f.text())).toEqual(['Normal', 'Dropout', 'Battle'])
    await formats()[2]!.trigger('click')
    await page().findAll('[data-test="game-group"] [role="radio"]')[2]!.trigger('click')
    await page().get('[data-test="wheel-settings-form"]').trigger('submit')
    await flushPromises()
    const saves = w.api.requests.filter((r) => r.method === 'PUT')
    expect(saves).toHaveLength(1)
    expect(saves[0]?.body).toMatchObject({ wheel: { format: 'battle', group: 4, show: 10 } })
    expect(w.text('wheel-settings-open')).toMatch(/^Battle · /)
    expect(w.text('wheel-spin')).toBe('Start')
  })

  it('stays as it is while a game is on', async () => {
    const w = await mountWheel({
      wheel: { format: 'dropout' },
      state: buildState({ seq: 10, lots, game: newGame('battle').game }),
    })
    // The button names the game that is on.
    expect(w.text('wheel-settings-open')).toMatch(/^Battle · /)
    await w.click('wheel-settings-open')
    expect(w.has('wheel-format-locked')).toBe(true)
    for (const radio of page().findAll('[data-test="game-format"] [role="radio"]'))
      expect(radio.attributes('disabled')).toBeDefined()
    await w.push({ op: 'game' })
    expect(w.has('wheel-format-locked')).toBe(false)
  })

  it('needs two lots', async () => {
    const w = await mountWheel({
      wheel: { format: 'dropout' },
      state: buildState({ seq: 10, lots, wheelOut: ['l1', 'l2'] }),
    })
    expect(w.text('wheel-spin-reason')).toBe('A game needs at least two lots with points.')
  })
})

describe('lots off the wheel', () => {
  it('takes a lot off and puts it back', async () => {
    const w = await mountWheel()
    await page().get('[aria-label="Take Hades II off the wheel"]').trigger('click')
    await flushPromises()
    expect(w.sent()).toEqual([{ type: 'wheel.exclude', payload: { lotId: 'l2', out: true } }])
    await w.push({ op: 'wheel.out', lotIds: ['l2'] })
    expect(w.rows()).toHaveLength(2)
    expect(w.text('off-wheel')).toContain('Hades II')
    expect((document.activeElement as HTMLElement).dataset['test']).toBe('wheel-put-back')
    await w.click('wheel-put-back')
    expect(last(w.sent())).toEqual({
      type: 'wheel.exclude',
      payload: { lotId: 'l2', out: false },
    })
  })

  it('is locked during a game', async () => {
    const w = await mountWheel({
      state: buildState({ seq: 10, lots, game: newGame('dropout').game, wheelOut: [] }),
    })
    expect(w.wrapper.get('[data-test="wheel-take-off"]').attributes('disabled')).toBeDefined()
  })
})

describe('verifiable random (M7-03)', () => {
  it('asks for the first seal by itself, once', async () => {
    const w = await mountWheel({ wheel: { verifiable: true } })
    expect(w.sent()).toEqual([{ type: 'wheel.seal', payload: {} }])
    expect(w.text('wheel-seal')).toContain('Preparing')
    await w.push({ op: 'seal', seal: sealOf(1) })
    expect(w.text('wheel-seal')).toContain('Fair spin')
    expect(w.wrapper.get('[data-test="wheel-seal"] [title]').attributes('title')).toBe(
      sealOf(1).hash,
    )
    expect(w.wrapper.get('[data-test="seal-ticket"]').attributes('href')).toBe('/tickets/t-1')
    expect(w.sent()).toHaveLength(1)
  })

  it('seals and tries again when the server needs a seal', async () => {
    let refused = false
    const w = await mountWheel({
      answer: (type) => {
        if (type !== 'wheel.spin' || refused) return undefined
        refused = true
        return json(409, { code: 'seal_required', message: '' })
      },
    })
    await w.click('wheel-spin')
    expect(w.sent().map((c) => c.type)).toEqual(['wheel.spin', 'wheel.seal', 'wheel.spin'])
    expect(useToast().toasts.length).toBe(0)
  })

  it('links the check only after the wheel has stopped', async () => {
    const w = await mountWheel({
      wheel: { verifiable: true },
      state: buildState({ seq: 10, lots, seal: sealOf(1) }),
    })
    const spin = buildSpin(lots, 500, { seq: 11, ...soon(), seal: { ...sealOf(1), seed: 'ab' } })
    await w.push({ op: 'spin', spin }, { op: 'seal', seal: sealOf(2) })
    expect(w.text('seal-ticket')).toBe('Ticket 1')
    expect(w.has('seal-check')).toBe(false)
    await pass(5600)
    expect(w.text('seal-ticket')).toBe('Ticket 2')
    expect(page().get('[data-test="seal-check"]').attributes('href')).toBe('/tickets/t-1')
  })
})

describe('games on the own list', () => {
  const items = [
    { name: 'Alice', amount: 5 },
    { name: 'Bob', amount: 1 },
    { name: 'Cid', amount: 3 },
  ]
  const own = items.map((item, i) => ({ key: `${i + 1}`, name: item.name, weight: item.amount }))

  it('starts and plays rounds over HTTP, with the list locked', async () => {
    const sim = gameSim({ format: 'dropout', slots: own })
    const keys = ['1', '2']
    const w = await mountWheel({
      path: '/wheel?source=own',
      wheel: { format: 'dropout' },
      routes: {
        'GET /api/v1/wheel': () => json(200, { version: 3, items, spin: null, game: null }),
        'POST /api/v1/wheel/spin': () => json(200, sim.play(keys.shift()!, soon())),
      },
    })
    await w.click('wheel-spin')
    const bodies = () =>
      w.api.requests.filter((r) => r.url === '/api/v1/wheel/spin').map((r) => r.body)
    expect(bodies()[0]).toMatchObject({ start: { format: 'dropout', group: 2, show: 10 } })
    expect(w.text('own-locked')).toContain('A game is on')
    await pass(5600)
    expect(w.text('game-result')).toBe('Alice dropped out')
    await pass(2600)
    expect(bodies()[1]).toMatchObject({ game: 'g-1' })
    await pass(5600)
    await pass(900)
    await pass(900)
    expect(page().get('[data-test="wheel-winner-name"]').text()).toBe('Cid')
  })

  it('says so when the list was saved in another tab, which ends the game', async () => {
    const sim = gameSim({ format: 'dropout', slots: own })
    let version = 3
    const w = await mountWheel({
      path: '/wheel?source=own',
      wheel: { format: 'dropout', autoNext: false },
      routes: {
        'GET /api/v1/wheel': () => json(200, { version, items, spin: null, game: null }),
        'POST /api/v1/wheel/spin': () => json(200, sim.play('1', soon())),
      },
    })
    await w.click('wheel-spin')
    await pass(6500)
    expect(w.text('game-result')).toBe('Alice dropped out')
    version = 4
    emitWheelMessage({ version: 4 })
    await flushPromises()
    expect(w.has('game-round')).toBe(false)
    expect(useToast().toasts.map((toast) => toast.message)).toEqual([
      'The list was changed, so the game ended.',
    ])
  })
})
