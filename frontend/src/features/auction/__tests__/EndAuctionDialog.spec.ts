import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { useToast } from '@/shared/ui'
import { deferred, json, lastOf } from '@/__tests__/fetchMock'
import { useAuctionStore } from '../store'
import { cleanup, commands, mountBoard } from './boardHarness'
import { bid, header, lot, state } from '../__fixtures__/builders'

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
      'The auction changed while this was open. Check the winner and confirm again.',
    )
  })

  it('keeps the chosen winner when the top changes and lets the server decide (expectSeq)', async () => {
    const { api, fake } = await openEnd([
      lot('a', 1, 'A', [bid('b1', 100)]),
      lot('b', 2, 'B', [bid('b2', 90)]),
    ])
    fake.events('auc-1', [
      {
        seq: 10,
        type: 'BidPlaced',
        at: '',
        actor: { kind: 'streamer' },
        ops: [
          { op: 'lot.update', header: { ...header(lot('b', 2, 'B')), total: 500, effective: 500 } },
        ],
      },
    ])
    await flushPromises()
    expect(document.querySelector('[data-test="end-stale"]')?.textContent).toContain(
      'A is no longer on top',
    )
    const checked = document.querySelector<HTMLInputElement>(
      '[data-test="end-option"] input:checked',
    )
    expect(checked?.value).toBe('a')
    submit()
    await flushPromises()
    const body = api.requests.find((r) => r.url.endsWith('/commands'))?.body as {
      expectSeq?: number
      payload: unknown
    }
    expect(body.payload).toEqual({ winnerLotId: 'a' })
    expect(body.expectSeq).toBe(9)
  })

  it('falls back to the new top lot when the chosen one is deleted meanwhile (M28)', async () => {
    const { api, fake } = await openEnd([
      lot('a', 1, 'A', [bid('b1', 100)]),
      lot('b', 2, 'B', [bid('b2', 300)]),
    ])
    fake.events('auc-1', [
      {
        seq: 10,
        type: 'LotDeleted',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'lot.remove', lotId: 'b' }],
      },
    ])
    await flushPromises()
    const checked = document.querySelector<HTMLInputElement>(
      '[data-test="end-option"] input:checked',
    )
    expect(checked).not.toBeNull()
    expect(options().map((o) => o.textContent?.trim())).toEqual(['A — 100 pts · 100.00%'])
    submit()
    await flushPromises()
    expect(commands(api.requests)).toEqual([{ type: 'auction.end', payload: { winnerLotId: 'a' } }])
  })

  it('offers to settle the ended auction even if the board was left meanwhile (review M25)', async () => {
    const answer = deferred<Response>()
    const { api } = await openEnd([lot('a', 1, 'A', [bid('b1', 100)])], {
      'POST /api/v1/auctions/auc-1/commands': () => answer.promise,
      'GET /api/v1/auctions/auc-1/redemptions': () =>
        json(200, {
          auctionId: 'auc-1',
          count: 0,
          limit: 9999,
          hasWinner: true,
          groups: [],
          modes: [],
        }),
    })
    submit()
    await flushPromises()
    useAuctionStore().leave() // e.g. navigating away while the end is on its way
    answer.resolve(json(200, { seq: 10, firstSeq: 10 }))
    await flushPromises()
    expect(api.requests.map((r) => r.url)).toContain('/api/v1/auctions/auc-1/redemptions')
  })

  it.each([
    ['with Refunds', ['pickWinner', 'refunds'], true],
    ['without Refunds', ['pickWinner'], false],
  ])(
    'a moderator %s: asks for the open redemptions only if they may settle them (PD-6)',
    async (_name, permissions, asks) => {
      const mounted = await mountBoard({
        state: {
          ...state({ seq: 9, lots: [lot('a', 1, 'A', [bid('b1', 100)])] }),
          viewer: { role: 'moderator', permissions },
        },
      })
      await mounted.wrapper.get('[data-test="top-end-auction"]').trigger('click')
      await flushPromises()
      submit()
      await flushPromises()
      expect(commands(mounted.api.requests)).toHaveLength(1)
      const urls = mounted.api.requests.map((r) => r.url)
      expect(urls.includes('/api/v1/auctions/auc-1/redemptions')).toBe(asks)
    },
  )
})
