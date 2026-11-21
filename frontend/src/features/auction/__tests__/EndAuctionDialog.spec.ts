import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { lastOf } from '@/__tests__/fetchMock'
import { cleanup, commands, mountBoard } from './boardHarness'
import { bid, lot, state } from '../__fixtures__/builders'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

async function openEnd(lots: ReturnType<typeof lot>[], routes = {}) {
  const mounted = await mountBoard({ state: state({ seq: 9, lots }), routes })
  await mounted.wrapper.get('[data-test="top-end-auction"]').trigger('click')
  await flushPromises()
  return mounted
}

const options = () => [...document.querySelectorAll<HTMLElement>('[data-test="end-option"]')]
const submit = () =>
  document
    .querySelector('[data-test="end-auction-form"]')
    ?.dispatchEvent(new Event('submit', { cancelable: true }))

describe('EndAuctionDialog', () => {
  it('ends with the top lot preselected', async () => {
    const { api } = await openEnd([
      lot('a', 1, 'A', [bid('b1', 100)]),
      lot('b', 2, 'B', [bid('b2', 300)]),
    ])
    expect(options().map((o) => o.textContent?.trim())).toEqual(['B — 300 pts · 75.00%'])
    submit()
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'auction.end', payload: { winnerLotId: 'b' } }])
  })

  it('on a tie offers the tied lots; can end without a winner', async () => {
    const { api } = await openEnd([
      lot('a', 1, 'A', [bid('b1', 100)]),
      lot('b', 2, 'B', [bid('b2', 100)]),
    ])
    expect(options()).toHaveLength(2)
    expect(document.body.textContent).toContain('Several lots share the top amount')
    document.querySelector<HTMLInputElement>('[data-test="end-option-none"] input')?.click()
    submit()
    await flushPromises()
    expect(commands(api.requests)).toEqual([
      { type: 'auction.end', payload: { winnerLotId: null } },
    ])
  })

  it('explains a conflict (the top changed)', async () => {
    await openEnd([lot('a', 1, 'A', [bid('b1', 100)])], {
      'POST /api/v1/auctions/auc-1/commands': () =>
        new Response(JSON.stringify({ code: 'conflict', message: 'x', seq: 10 }), { status: 409 }),
    })
    submit()
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe(
      'The top lot changed a moment ago. Look at the board and try again.',
    )
  })
})
