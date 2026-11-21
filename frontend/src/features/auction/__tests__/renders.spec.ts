import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, type VueWrapper } from '@vue/test-utils'
import type { ComponentInternalInstance } from 'vue'
import { useToast } from '@/shared/ui'
import type { LiveEvent } from '@/shared/api/contract'
import { cleanup, mountBoard } from './boardHarness'
import { T0_MS, bid, header, lot, state, timer } from '../__fixtures__/builders'
import LotRow from '../components/LotRow.vue'
import BidCard from '../components/BidCard.vue'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

/** The rendered subtree of each instance: a new object after every re-render. */
function subtrees(wrappers: VueWrapper[]) {
  return wrappers.map((w) => (w.vm.$ as ComponentInternalInstance).subTree)
}

function bigState(lots: number, pending: number) {
  return state({
    seq: 10,
    lots: Array.from({ length: lots }, (_, i) =>
      lot(`lot-${i}`, i + 1, `Lot ${i}`, [
        bid(`b-${i}`, 100 + i, { participantId: `p-${i % 7}`, nickname: `n${i % 7}` }),
      ]),
    ),
    pending: Array.from({ length: pending }, (_, i) =>
      bid(`q-${i}`, 10 + i, { message: `Lot ${i * 3}`, fromQueue: true }),
    ),
  })
}

const event = (seq: number, ops: LiveEvent['ops']): LiveEvent => ({
  seq,
  type: 'Test',
  at: '',
  actor: { kind: 'system' },
  ops,
})

describe('render isolation', () => {
  it('a timer op re-renders no lot row and no bid card', async () => {
    const { wrapper, fake } = await mountBoard({ state: bigState(30, 20) })
    const rows = wrapper.findAllComponents(LotRow)
    const cards = wrapper.findAllComponents(BidCard)
    expect(rows.length).toBe(30)
    expect(cards.length).toBe(20)
    const rowTrees = subtrees(rows)
    const cardTrees = subtrees(cards)

    fake.events('auc-1', [
      event(11, [
        {
          op: 'timer',
          timer: timer({ state: 'running', endsAtMs: T0_MS + 60_000, runningSinceMs: T0_MS }),
        },
      ]),
    ])
    await flushPromises()

    expect(subtrees(rows).filter((tree, i) => tree !== rowTrees[i])).toHaveLength(0)
    expect(subtrees(cards).filter((tree, i) => tree !== cardTrees[i])).toHaveLength(0)
  })

  it('a change to one lot re-renders only that row (and cards that name it)', async () => {
    const start = bigState(30, 20)
    const { wrapper, fake } = await mountBoard({
      state: start,
      settings: {
        display: {
          showChances: false,
          hideAmounts: false,
          pinning: true,
          queueSort: 'oldest',
          lotSort: 'number',
        },
      },
    })
    const rows = wrapper.findAllComponents(LotRow)
    const cards = wrapper.findAllComponents(BidCard)
    const rowTrees = subtrees(rows)
    const cardTrees = subtrees(cards)
    const renamed = start.lots[3]!
    fake.events('auc-1', [
      event(11, [{ op: 'lot.update', header: header(renamed, { name: 'Lot 0' }) }]),
    ])
    await flushPromises()

    const changedRows = subtrees(rows).filter((tree, i) => tree !== rowTrees[i])
    expect(changedRows).toHaveLength(1)
    // Card 0's message is "Lot 0": its "To {lot}" button now has two candidates; only cards whose
    // exact-name match changed may re-render.
    const changedCards = subtrees(cards).filter((tree, i) => tree !== cardTrees[i])
    expect(changedCards.length).toBeLessThanOrEqual(1)
  })

  it('windows a long lot table and renders more rows on scroll', async () => {
    const { wrapper } = await mountBoard({
      state: bigState(500, 0),
      settings: {
        display: {
          showChances: true,
          hideAmounts: false,
          pinning: true,
          queueSort: 'oldest',
          lotSort: 'number',
        },
      },
    })
    const rendered = () => wrapper.findAll('[data-test="lot-name"]').map((n) => n.text())
    expect(rendered().length).toBeLessThan(60)
    expect(rendered()[0]).toBe('Lot 0')
    const scroller = wrapper.get('.a-table-scroll').element as HTMLElement
    // jsdom has no layout: scrollTop assignments are ignored, so define it.
    Object.defineProperty(scroller, 'scrollTop', { configurable: true, value: 47 * 300 })
    scroller.dispatchEvent(new Event('scroll'))
    await vi.waitFor(() => expect(rendered()).toContain('Lot 300'))
    expect(rendered()).not.toContain('Lot 0')
    expect(rendered().length).toBeLessThan(60)
  })

  const numberSort = {
    display: {
      showChances: true,
      hideAmounts: false,
      pinning: true,
      queueSort: 'oldest' as const,
      lotSort: 'number' as const,
    },
  }

  /** jsdom has no layout: stand in for the browser's scroll position. */
  function scrollTo(wrapper: VueWrapper, top: number) {
    const scroller = wrapper.get('.a-table-scroll').element as HTMLElement
    Object.defineProperty(scroller, 'scrollTop', { configurable: true, writable: true, value: top })
    scroller.dispatchEvent(new Event('scroll'))
    return scroller
  }

  it('starts from the top again after a search turns windowing off and back on (H8)', async () => {
    const { wrapper } = await mountBoard({ state: bigState(500, 0), settings: numberSort })
    const rendered = () => wrapper.findAll('[data-test="lot-name"]').map((n) => n.text())
    scrollTo(wrapper, 47 * 300)
    await vi.waitFor(() => expect(rendered()).toContain('Lot 300'))

    const search = wrapper.get('input[data-test="lot-search"]')
    await search.setValue('Lot 1') // 111 matches: no windowing, the table no longer scrolls
    await flushPromises()
    expect(rendered()).toHaveLength(111)
    scrollTo(wrapper, 0) // what the browser does to an element that stopped scrolling

    await search.setValue('')
    await flushPromises()
    expect(rendered()[0]).toBe('Lot 0')
    expect(rendered().length).toBeGreaterThan(0)
    expect(rendered().length).toBeLessThan(60)
  })

  it('keeps rows on screen when the table shrinks while scrolled down (H8)', async () => {
    const { wrapper, fake } = await mountBoard({ state: bigState(500, 0), settings: numberSort })
    const rendered = () => wrapper.findAll('[data-test="lot-name"]').map((n) => n.text())
    const scroller = scrollTo(wrapper, 47 * 413)
    await vi.waitFor(() => expect(rendered()).toContain('Lot 413'))

    fake.snapshot('auc-1', bigState(210, 0))
    await flushPromises()
    expect(rendered()).toContain('Lot 209')
    expect(rendered().length).toBeGreaterThan(10)
    expect(scroller.scrollTop).toBeLessThanOrEqual(210 * 47)
  })

  it('shows the queue 50 cards at a time', async () => {
    const { wrapper } = await mountBoard({ state: bigState(3, 120) })
    expect(wrapper.findAllComponents(BidCard)).toHaveLength(50)
    await wrapper.get('[data-test="queue-more"]').trigger('click')
    expect(wrapper.findAllComponents(BidCard)).toHaveLength(100)
    expect(wrapper.get('[data-test="queue-more"]').text()).toBe('Show 20 more')
    await wrapper.get('[data-test="queue-more"]').trigger('click')
    expect(wrapper.findAllComponents(BidCard)).toHaveLength(120)
    expect(wrapper.find('[data-test="queue-more"]').exists()).toBe(false)
  })
})
