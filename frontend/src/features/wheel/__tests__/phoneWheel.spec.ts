import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { DOMWrapper, flushPromises, type VueWrapper } from '@vue/test-utils'
import { setRealtimeClient } from '@/shared/api/ws'
import { json, mockApi } from '@/__tests__/fetchMock'
import { mountView } from '@/__tests__/mountView'
import type {
  AuctionState,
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
  timer,
} from '@/features/auction/__fixtures__/builders'
import { commands, me, summaryOf } from '@/features/auction/__tests__/boardHarness'
import { useToast } from '@/shared/ui'
import { gameSim } from '../__fixtures__/gameSim'
import WheelView from '../views/WheelView.vue'

// The wheel page on a phone (WH-01, WH-02, WH-05 to WH-07): one bar with one state at a time.

const lots = [
  lot('l1', 1, 'Elden Ring', [bid('b1', 100)]),
  lot('l2', 2, 'Hades II', [bid('b2', 200)]),
  lot('l3', 3, 'Frieren', [bid('b3', 700)]),
]
const slots = lots.map((l) => ({ key: l.id, weight: l.effective }))
const sealOf = (n: number): Seal => ({ id: `t-${n}`, n, hash: `${n}`.repeat(64) })

let clock = T0_MS
const mounted: VueWrapper[] = []
const page = () => new DOMWrapper(document.body)
const hook = (name: string) => `[data-test="${name}"]`

/** A window that matches these media features. */
function screen(size: 'phone' | 'side', reduced = false) {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query.includes('prefers-reduced-motion')
      ? reduced
      : query.includes('landscape')
        ? size === 'side'
        : query.startsWith('(max-width'),
    media: query,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
}

interface Options {
  state?: AuctionState
  wheel?: Partial<Settings['wheel']>
  path?: string
  items?: { name: string; amount: number }[]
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
    'GET /api/v1/wheel': () =>
      json(200, { version: 0, items: options.items ?? [], spin: null, game: null }),
    [`POST /api/v1/auctions/${state.auction.id}/commands`]: () =>
      json(200, { seq: live + 1, firstSeq: live + 1 }),
  })
  const { wrapper, router } = await mountView(WheelView, options.path ?? '/wheel', {
    me,
    attach: true,
  })
  mounted.push(wrapper)
  await flushPromises()
  fake.snapshot(state.auction.id, state)
  await flushPromises()
  return {
    wrapper,
    router,
    sent: () => commands(api.requests),
    async push(...ops: LiveEvent['ops']) {
      live += 1
      const event = { seq: live, type: 'WheelSpun', at: T0, actor: { kind: 'streamer' }, ops }
      fake.events(state.auction.id, [event as LiveEvent])
      await flushPromises()
    },
    async spin(ticket: number, more: Partial<Spin> = {}) {
      const spin = buildSpin(lots, ticket, {
        seq: live + 1,
        startAtMs: clock + 500,
        durationMs: 5000,
        ...more,
      })
      await this.push({ op: 'spin', spin })
      return spin
    },
    async round(played: { game: WheelGame; spin: Spin }, out: WheelGame['out']) {
      const { left, round } = played.game
      await this.push(
        { op: 'game.round', round: { left, out, round } },
        { op: 'spin', spin: { ...played.spin, seq: live + 1 } },
      )
    },
    text: (name: string) => page().get(hook(name)).text(),
    has: (name: string) => page().find(hook(name)).exists(),
    click: async (name: string) => {
      await page().get(hook(name)).trigger('click')
      await flushPromises()
    },
    /** The rows of "⋯". */
    async menu() {
      await page().get(hook('wheel-more')).trigger('click')
      await flushPromises()
      return page()
        .findAll('.a-menu__item')
        .map((row) => row.attributes('data-test'))
    },
  }
}

async function pass(ms: number) {
  for (let left = ms; left > 0; left -= 50) {
    clock += Math.min(50, left)
    await vi.advanceTimersByTimeAsync(Math.min(50, left))
  }
  await flushPromises()
}

const focused = () => document.activeElement?.getAttribute('data-test')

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
  screen('phone')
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

describe('the bar', () => {
  it('ready: the auction and its lots above the wheel, only Spin under it', async () => {
    const w = await mountWheel({ state: buildState({ seq: 10, lots, seal: sealOf(1) }) })
    expect(w.text('wheel-line')).toMatch(/ · 3 lots$/)
    expect(w.text('wheel-bar')).toContain('Fair spin')
    expect(w.text('seal-ticket')).toBe('Ticket 1')
    expect(page().findAll(`${hook('wheel-bar')} button`)).toHaveLength(1)
    // The wide page's controls are not there twice.
    expect(w.has('wheel-game')).toBe(false)
    expect(w.has('wheel-seal')).toBe(false)
    await w.click('wheel-spin')
    expect(w.sent()).toEqual([{ type: 'wheel.spin', payload: {} }])
  })

  it('the format is chosen in the spin settings, and the button says which game starts', async () => {
    const w = await mountWheel({ wheel: { format: 'battle' } })
    expect(w.text('wheel-spin')).toBe('Start · Battle')
    expect(await w.menu()).toContain('wheel-settings-open')
    expect(w.text('wheel-settings-open')).toContain('Battle · ')
    await w.click('wheel-settings-open')
    const first = page().get(`${hook('wheel-settings-form')} [role="radiogroup"]`)
    expect(first.attributes('data-test')).toBe('game-format')
    await w.click('wheel-settings-save')
    await w.click('wheel-spin')
    expect(w.sent()[0]).toMatchObject({ type: 'wheel.start', payload: { format: 'battle' } })
  })

  it('blocked: the reason, and one button that helps (WH-05)', async () => {
    const queued = bid('q1', 50, { fromQueue: true, nickname: 'kira' })
    const w = await mountWheel({
      state: buildState({
        seq: 10,
        lots,
        timer: timer({ state: 'running', endsAtMs: T0_MS + 60_000, runningSinceMs: T0_MS }),
        pending: [queued],
      }),
    })
    expect(w.text('wheel-spin-reason')).toBe('Stop the timer first, then spin.')
    expect(w.has('wheel-spin')).toBe(false)
    page().get<HTMLElement>(hook('wheel-pause-timer')).element.focus()
    await w.click('wheel-pause-timer')
    expect(w.sent()).toEqual([{ type: 'timer.pause', payload: {} }])
    await w.push({ op: 'timer', timer: timer({ state: 'paused' }) })
    expect(w.text('wheel-spin-reason')).toContain('1 bid is waiting')
    // The main button is another one now; it has the focus.
    expect(focused()).toBe('wheel-go-queue')
    await w.click('wheel-go-queue')
    expect(w.router.currentRoute.value.path).toBe('/')
  })

  it('an empty own list: first the list, and the button leads to its field (WH-09)', async () => {
    const w = await mountWheel({ path: '/wheel?source=own' })
    expect(w.has('own-list')).toBe(true)
    expect(w.has('wheel-hub')).toBe(false)
    expect(w.has('wheel-slots')).toBe(false)
    await w.click('wheel-add-name')
    expect(document.activeElement?.closest(hook('own-add'))).not.toBeNull()
  })

  it('turning: how long, no button; then the result, and it takes the focus', async () => {
    const w = await mountWheel()
    page().get<HTMLElement>(hook('wheel-spin')).element.focus()
    await w.spin(500)
    expect(w.text('wheel-countdown')).toMatch(/^Spinning · result in \d s$/)
    expect(w.has('wheel-spin')).toBe(false)
    expect(focused()).toBe('wheel-turning')
    await pass(7500)
    expect(w.text('wheel-winner-name')).toBe('Frieren')
    expect(focused()).toBe('wheel-winner-name')
    expect(w.text('wheel-winner-chance')).toBe('70.00% chance')
    expect(w.text('wheel-announcer')).toContain('Frieren')
    expect(w.text('wheel-line')).toBe('Result')
    // The bar, not the dialog.
    expect(page().find('[role="dialog"]').exists()).toBe(false)
    // A stray tap on the hub does not lose it.
    await w.click('wheel-hub')
    expect(w.sent()).toEqual([])
    expect(w.has('wheel-winner-name')).toBe(true)
  })

  it('the result: details, confirm with one more question, hide and bring back', async () => {
    const w = await mountWheel()
    const spin = await w.spin(500)
    await pass(7500)
    // As in Safari: a pressed button does not get the focus.
    ;(document.activeElement as HTMLElement).blur()
    await w.click('wheel-details')
    expect(page().get('[role="dialog"]').text()).toContain('Frieren')
    expect(w.has('wheel-winner-at-or-below')).toBe(true)
    await page().get('[role="dialog"] [aria-label="Close"]').trigger('click')
    await flushPromises()

    expect(focused()).toBe('wheel-winner-name')
    expect(document.activeElement?.closest('[role="dialog"]')).toBeNull()

    await w.click('wheel-winner-close')
    expect(w.has('wheel-result')).toBe(false)
    expect(w.text('wheel-line')).toBe('Winner: Frieren')
    expect(focused()).toBe('wheel-spin')
    expect(await w.menu()).toContain('wheel-show-result')
    await w.click('wheel-show-result')
    expect(focused()).toBe('wheel-winner-name')

    await w.click('wheel-confirm')
    expect(w.sent()).toEqual([])
    await w.click('wheel-confirm-submit')
    expect(w.sent()).toEqual([{ type: 'wheel.confirm', payload: { spinSeq: spin.seq } }])
  })

  it('a reload with a winner that waits shows it again, once and without a word', async () => {
    const spin = buildSpin(lots, 500, { seq: 9, startAtMs: clock - 60_000, durationMs: 5000 })
    const w = await mountWheel({ state: buildState({ seq: 10, lots, spin }) })
    expect(w.text('wheel-winner-name')).toBe('Frieren')
    expect(w.text('wheel-announcer')).toBe('')
    await w.click('wheel-winner-close')
    await w.push({ op: 'timer', timer: timer({ state: 'paused' }) })
    expect(w.has('wheel-result')).toBe(false)
  })

  it('does not take the focus from somebody who is busy elsewhere', async () => {
    const w = await mountWheel()
    await w.spin(500)
    const other = page().get<HTMLElement>(hook('wheel-more')).element
    other.focus()
    await pass(7500)
    expect(w.has('wheel-result')).toBe(true)
    expect(document.activeElement).toBe(other)
  })

  it('a game: rounds in the lines, Auto beside the button, Give up in the menu', async () => {
    const sim = gameSim({ format: 'dropoutClassic', slots })
    const w = await mountWheel()
    await w.push({ op: 'game', game: sim.game })
    expect(w.text('game-round')).toBe('Dropout · Round 1 of 2 · 3 left')
    expect(w.text('game-auto')).toBe('Auto')
    const one = sim.play('l1', { startAtMs: clock + 500, durationMs: 5000 })
    await w.round(one, one.game.out)
    await pass(3000)
    // While it turns, the line above shows the lot under the pointer.
    expect(w.has('wheel-under')).toBe(true)
    expect(w.text('game-round')).toBe('Round 1 of 2 · 3 left')
    expect(w.text('wheel-bar')).not.toContain('dropped out')
    await pass(4500)
    expect(w.text('game-result')).toBe('Elden Ring dropped out')
    expect(w.text('wheel-spin')).toBe('Next round')
    expect(await w.menu()).toContain('game-give-up')
    await w.click('game-give-up')
    await w.click('game-give-up-confirm')
    expect(w.sent()).toEqual([{ type: 'wheel.cancel', payload: {} }])
  })

  it('the same on a phone on its side', async () => {
    screen('side')
    const w = await mountWheel()
    expect(page().find('.wheel--side').exists()).toBe(true)
    await w.spin(500)
    await pass(7500)
    expect(w.text('wheel-winner-name')).toBe('Frieren')
  })
})

describe('nothing is told early', () => {
  it('while it turns only the line of the drawn angle names a lot, and not per frame', async () => {
    const w = await mountWheel()
    const seen: string[] = []
    let writes = 0
    await w.spin(500)
    const line = page().get(hook('wheel-under')).element
    const observer = new MutationObserver((list) => {
      writes += list.length
    })
    observer.observe(line, { childList: true, characterData: true, subtree: true })
    const spun = vi.spyOn(line, 'textContent', 'set')
    for (let ms = 0; ms < 5400; ms += 50) {
      await pass(50)
      if (!w.has('wheel-countdown')) break
      const text = line.textContent ?? ''
      if (seen[seen.length - 1] !== text) seen.push(text)
      // The rest of the page, with its attributes, minus that line and the list of all lots.
      const copy = document.body.cloneNode(true) as HTMLElement
      copy.querySelector(hook('wheel-under'))?.remove()
      copy.querySelector(hook('wheel-slots'))?.remove()
      expect(copy.innerHTML).not.toMatch(/Frieren|Hades II|Elden Ring/)
      expect(copy.querySelector('.slots__row--winner')).toBeNull()
    }
    observer.disconnect()
    // It ran through other lots, so it did not follow the result.
    expect(new Set(seen).size).toBe(3)
    // One write for each lot that passed; frames come every 16 ms.
    const calls = spun.mock.calls.map(([text]) => text)
    expect(calls.length).toBeGreaterThan(3)
    expect(calls.every((text, i) => i === 0 || text !== calls[i - 1])).toBe(true)
    expect(writes).toBeGreaterThan(0)
    expect(page().get(hook('wheel-line')).attributes('aria-live')).toBeUndefined()
  })

  it('without motion the line names no lot until the result', async () => {
    screen('phone', true)
    const w = await mountWheel()
    await w.spin(500)
    await pass(3000)
    expect(w.has('wheel-countdown')).toBe(true)
    expect(w.has('wheel-under')).toBe(false)
    expect(w.text('wheel-line')).not.toMatch(/Frieren|Hades II|Elden Ring/)
    await pass(4500)
    expect(w.text('wheel-winner-name')).toBe('Frieren')
  })
})
