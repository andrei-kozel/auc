import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AuctionSummary } from '@/shared/api/contract'
import { mountView } from '@/__tests__/mountView'
import HistoryRow from '../HistoryRow.vue'

const item: AuctionSummary = {
  id: 'a1',
  name: 'Friday',
  type: 'games',
  typeLabel: '',
  status: 'ended',
  createdAt: '2026-11-20T19:00:00Z',
  endedAt: '2026-11-20T21:00:00Z',
  winner: { lotId: 'l1', lotName: 'Catan', total: 900, effective: 900, method: 'topBid' },
  lotCount: 3,
  bidCount: 12,
  total: 1500,
}
const open = async (over: Partial<AuctionSummary> = {}, props: Record<string, unknown> = {}) =>
  (
    await mountView(HistoryRow, '/history', {
      attach: true,
      props: {
        item: { ...item, ...over },
        hideAmounts: false,
        handle: 'carlic_live',
        busy: false,
        ...props,
      },
    })
  ).wrapper
type Row = Awaited<ReturnType<typeof open>>
const menu = async (wrapper: Row) => {
  await wrapper.get('[data-test="history-more-actions"]').trigger('click')
  return (test: string) => document.querySelector<HTMLElement>(`[data-test="${test}"]`)
}

let wrapper: Row
afterEach(() => {
  wrapper.unmount()
  vi.restoreAllMocks()
})

describe('an ended auction on a phone (PG-11)', () => {
  it('has the name, the winner with the amount, the type and the date', async () => {
    wrapper = await open()
    expect(wrapper.get('h2 a').attributes('href')).toBe('/history/a1')
    expect(wrapper.get('[data-test="history-winner"]').text()).toContain('Catan · 900')
    expect(wrapper.text()).toContain('Games')
    expect(wrapper.text()).toContain('Nov 20')
    expect(wrapper.find('[data-test="history-hidden"]').exists()).toBe(false)
  })

  it('keeps the amount to itself while amounts are hidden', async () => {
    wrapper = await open({}, { hideAmounts: true })
    expect(wrapper.get('[data-test="history-winner"]').text()).toBe('Catan')
    expect(wrapper.text()).not.toContain('900')
  })

  it('says when there is no winner', async () => {
    wrapper = await open({ winner: undefined })
    expect(wrapper.text()).toContain('No winner')
  })

  it('opens the public page and hides the auction from the menu', async () => {
    const opened = vi.spyOn(window, 'open').mockReturnValue(null)
    wrapper = await open()
    ;(await menu(wrapper))('history-menu-public')?.click()
    expect(opened).toHaveBeenCalledWith('/@carlic_live/auctions/a1', '_blank', 'noopener')
    ;(await menu(wrapper))('history-menu-hide')?.click()
    expect(wrapper.emitted('hide')).toEqual([[true]])
  })

  it('says that it is hidden, and offers to show it, not to open it', async () => {
    wrapper = await open({ hidden: true })
    expect(wrapper.get('[data-test="history-hidden"]').text()).toBe('Hidden')
    const find = await menu(wrapper)
    expect(find('history-menu-public')).toBeNull()
    find('history-menu-hide')?.click()
    expect(wrapper.emitted('hide')).toEqual([[false]])
  })
})

describe('an ended auction on a wide screen (DT-05)', () => {
  it('has the counts in the row, and what the row cuts in its menu', async () => {
    wrapper = await open({ hidden: true }, { wide: true })
    expect(wrapper.get('h2').attributes('title')).toBe('Friday')
    expect(wrapper.get('[data-test="history-winner"]').text()).toMatch(/^Winner: Catan\u00a0· 900/)
    expect(wrapper.get('[data-test="history-counts"]').text()).toBe('3 lots · 12 bids · 1,500 pts')
    expect(wrapper.get('[data-test="history-hidden"]').text()).toBe('Hidden')
    await menu(wrapper)
    const head = document.querySelector('.a-menu__head')?.textContent
    for (const text of ['Friday', 'Games', 'Catan', 'Top bid']) expect(head).toContain(text)
  })

  it('keeps every amount to itself while amounts are hidden', async () => {
    wrapper = await open({}, { wide: true, hideAmounts: true })
    await menu(wrapper)
    expect(document.body.textContent).not.toMatch(/900|1,500/)
  })
})
