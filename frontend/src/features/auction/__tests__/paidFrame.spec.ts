import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { watch } from 'vue'
import { useToast } from '@/shared/ui'
import { disposeStores } from '@/__tests__/pinia'
import type { Bid } from '@/shared/api/contract'
import { cleanup, mountBoard } from './boardHarness'
import { applyOps, fromState, toState } from '../ops'
import type { OpsFixture } from '../__fixtures__/opsScenarios'
import { useAuctionStore } from '../store'

/**
 * M3-05 (A's note): a lot.delete / lots.clear / lots.replace with paid bids is ONE `events`
 * frame of two events — LotDeleted / LotsReplaced whose ops `bid.add` the paid records to the
 * queue, then PaidBidsRemoved whose ops `bid.remove` them. The board applies the frame as a
 * whole: those bids are never visible in the queue, and nothing announces them.
 */
const opsDir = resolve(process.cwd(), '../backend/internal/engine/testdata/ops')
const fixtures = ['lot_delete_paid_and_manual.json', 'clear_all_paid.json'].map(
  (file) => [file, JSON.parse(readFileSync(`${opsDir}/${file}`, 'utf8')) as OpsFixture] as const,
)

/** Records the paid queue bids that arrive and leave within the frame. */
function passingThrough(fixture: OpsFixture): string[] {
  const after = new Set(fixture.after.pending.map((b) => b.id))
  const added = fixture.events.flatMap((e) =>
    e.ops.filter((op) => op.op === 'bid.add' && op.where === 'pending').map((op) => op.bid?.id),
  )
  return added.filter((id): id is string => !!id && !after.has(id))
}

afterEach(() => {
  cleanup()
  disposeStores()
  vi.unstubAllGlobals()
  useToast().clearAll()
})

describe('paid removal frames (M3-05)', () => {
  it.each(fixtures)('%s: the frame is LotDeleted/LotsReplaced then PaidBidsRemoved', (_f, fx) => {
    expect(fx.events.map((e) => e.type)).toEqual([
      expect.stringMatching(/^(LotDeleted|LotsReplaced)$/),
      'PaidBidsRemoved',
    ])
    expect(passingThrough(fx).length).toBeGreaterThan(0)
    expect(toState(applyOps(fromState(fx.before), fx.events))).toEqual({
      ...fx.after,
      spin: fx.after.spin ?? null,
    })
  })

  it.each(fixtures)('%s: paid bids never show in the queue, no toast', async (_f, fx) => {
    const { wrapper, fake } = await mountBoard({ state: fx.before })
    const store = useAuctionStore()
    const transient = new Set(passingThrough(fx))
    const seen: string[][] = []
    // Every queue the board could render, synchronously, while the frame is applied.
    const stop = watch(
      () => store.pending,
      (pending: Bid[]) => seen.push(pending.map((b) => b.id)),
      { flush: 'sync' },
    )
    const toasts = useToast().toasts.length

    fake.events(fx.before.auction.id, fx.events)
    await flushPromises()
    stop()

    expect(seen).toHaveLength(1)
    expect(seen.flat().filter((id) => transient.has(id))).toEqual([])
    const cards = wrapper.findAll('[data-test="bid-card"]').map((c) => c.attributes('aria-label'))
    expect(cards).toHaveLength(fx.after.pending.length)
    expect(useToast().toasts.length).toBe(toasts)
    expect(store.live?.seq).toBe(fx.after.seq)
  })
})
