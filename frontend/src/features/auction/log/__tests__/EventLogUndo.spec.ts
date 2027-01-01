import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, lastOf, type Handler } from '@/__tests__/fetchMock'
import { useToast } from '@/shared/ui'
import type { EventLog, LogEntry } from '@/shared/api/generated/dto'
import { cleanup, commands, mountBoard, page } from '../../__tests__/boardHarness'
import { sampleState } from '../../__fixtures__/builders'
import { mayUndo, undoTargets, unionSeqs } from '../undo'

const base = '/api/v1/auctions/auc-1/events'
const commandsUrl = 'POST /api/v1/auctions/auc-1/commands'

function entry(seq: number, extra: Partial<LogEntry> = {}): LogEntry {
  return {
    seq,
    cmdSeq: seq,
    type: 'LotRenamed',
    category: 'lots',
    at: '2026-11-21T19:00:00Z',
    actor: { kind: 'streamer', id: 'u-1' },
    changes: [{ entity: 'lot', id: 'lot-1', field: 'name', from: `n${seq - 1}`, to: `n${seq}` }],
    undoable: true,
    ...extra,
  }
}

const extend = (seq: number, cmdSeq: number) =>
  entry(seq, {
    cmdSeq,
    type: 'TimerChanged',
    category: 'timer',
    actor: { kind: 'system' },
    changes: [{ entity: 'timer', field: 'reason', to: 'extend' }],
  })

function logPage(items: LogEntry[], nextBefore?: number): EventLog {
  return {
    items,
    nextBefore,
    people: { 'u-1': 'Carlic', 'u-2': 'Bob' },
    lots: { 'lot-1': { number: 1, name: 'Elden Ring' } },
  }
}

/** Answers the commands POSTs in turn with `answers`; then 200. */
function answering(...answers: Response[]): Handler {
  let seq = 100
  return () => answers.shift() ?? json(200, { seq: ++seq, firstSeq: seq })
}

const dependents = (seqs: number[]) =>
  json(409, { code: 'dependents', message: 'later events depend on it', seqs })

afterEach(cleanup)

async function openLog(routes: Record<string, Handler>, state = sampleState()) {
  const mounted = await mountBoard({ state, routes })
  await mounted.wrapper.get('[data-test="top-log"]').trigger('click')
  await flushPromises()
  return mounted
}

function undoCommands(requests: Parameters<typeof commands>[0]) {
  return commands(requests)
    .filter((c) => c.type === 'undo')
    .map((c) => (c.payload as { seqs: number[] }).seqs)
}

describe('undo from the event log (M4-05)', () => {
  it('undoes the whole action, not its auto-extension nor its paid arrival', async () => {
    const items = [
      extend(12, 10),
      entry(11, { cmdSeq: 10, type: 'BidMoved', actor: { kind: 'integration' } }),
      entry(10, { type: 'BidQueued', actor: { kind: 'integration' }, undoable: false }),
      entry(9, { undoneBy: 13 }),
      entry(8, { undoable: false }),
    ]
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage(items)),
      [commandsUrl]: answering(),
    })
    expect(page().find('[data-test="log-undo-9"]').exists()).toBe(false) // already undone
    expect(page().find('[data-test="log-undo-8"]').exists()).toBe(false) // never undoable

    await page().get('[data-test="log-undo-10"]').trigger('click')
    await flushPromises()
    expect(undoCommands(api.requests)).toEqual([[11]])
    expect(lastOf(useToast().toasts)?.message).toBe('Undone.')
    expect(page().find('[data-test="undo-dialog"]').exists()).toBe(false)
  })

  it('asks about dependents, describes them (fetching what is not loaded), and sends the union', async () => {
    const items = [entry(20, { actor: { kind: 'moderator', id: 'u-2' } }), entry(15)]
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage(items)),
      // seq 18 is not in the loaded list: searched from just above it, unfiltered.
      [`GET ${base}?before=19&limit=50`]: () =>
        json(
          200,
          logPage([
            entry(18, {
              type: 'BidPlaced',
              category: 'bids',
              changes: [
                {
                  entity: 'bid',
                  id: 'b-1',
                  field: 'added',
                  to: { lot: 'lot-1', participant: 'u-2', source: 'manual' },
                },
              ],
            }),
            entry(17),
          ]),
        ),
      [commandsUrl]: answering(dependents([18, 20])),
    })
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()

    const dialog = page().get('[data-test="undo-dialog"]')
    expect(dialog.get('[data-test="undo-intro"]').text()).toContain('Later changes depend')
    const rows = dialog.findAll('[data-test^="undo-dependent-"]')
    expect(rows.map((r) => r.attributes('data-test'))).toEqual([
      'undo-dependent-20',
      'undo-dependent-18',
    ])
    expect(rows[0]!.text()).toContain('Bob')
    expect(rows[1]!.text()).toContain('Bob: bid → lot #1 Elden Ring')
    expect(page().get('[data-test="undo-confirm"]').text()).toBe('Undo 3 changes')

    await page().get('[data-test="undo-confirm"]').trigger('click')
    await flushPromises()
    expect(undoCommands(api.requests)).toEqual([[15], [15, 18, 20]])
    expect(page().find('[data-test="undo-dialog"]').exists()).toBe(false)
    expect(lastOf(useToast().toasts)?.message).toBe('Undone.')
  })

  it('re-opens with the new list when someone acted meanwhile, then suggests a rollback', async () => {
    const items = [entry(22), entry(21), entry(20), entry(15)]
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage(items)),
      [commandsUrl]: answering(dependents([20]), dependents([21]), dependents([22])),
    })
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="undo-suggest-rollback"]').exists()).toBe(false)

    await page().get('[data-test="undo-confirm"]').trigger('click')
    await flushPromises()
    const dialog = page().get('[data-test="undo-dialog"]')
    expect(dialog.get('[data-test="undo-intro"]').text()).toContain('Someone changed the auction')
    expect(dialog.findAll('[data-test^="undo-dependent-"]')).toHaveLength(2)
    expect(page().find('[data-test="undo-suggest-rollback"]').exists()).toBe(false)

    await page().get('[data-test="undo-confirm"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="undo-suggest-rollback"]').text()).toContain('before #15')
    expect(page().get('[data-test="undo-confirm"]').text()).toBe('Undo 4 changes')

    await page().get('[data-test="undo-confirm"]').trigger('click')
    await flushPromises()
    expect(undoCommands(api.requests)).toEqual([[15], [15, 20], [15, 20, 21], [15, 20, 21, 22]])
    expect(page().find('[data-test="undo-dialog"]').exists()).toBe(false)
  })

  it('offers a rollback when too much depends on the action', async () => {
    await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(15)])),
      [commandsUrl]: answering(
        json(409, { code: 'too_many_dependents', message: 'too many', seq: 15 }),
      ),
    })
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="undo-message"]').text()).toBe(
      'Undoing this would take back more than 50 changes. Roll back to before #15 instead.',
    )
    expect(page().find('[data-test="undo-confirm"]').exists()).toBe(false)
  })

  it('offers to undo the rollback when the action was rolled back', async () => {
    await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(15)])),
      [commandsUrl]: answering(json(409, { code: 'rolled_back', message: 'rolled back', seq: 30 })),
    })
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="undo-message"]').text()).toContain('A rollback (#30)')
  })

  it('shows other refusals as a toast', async () => {
    await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(15)])),
      [commandsUrl]: answering(json(409, { code: 'not_invertible', message: 'no' })),
    })
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()
    expect(lastOf(useToast().toasts)?.message).toBe('This change can’t be undone.')
    expect(page().find('[data-test="undo-dialog"]').exists()).toBe(false)
  })

  it('offers a moderator Undo on their own actions, others only with Undo others', async () => {
    const items = [entry(16, { actor: { kind: 'moderator', id: 'u-1' } }), entry(15)]
    const state = { ...sampleState(), viewer: { role: 'moderator', permissions: ['editLots'] } }
    await openLog({ [`GET ${base}`]: () => json(200, logPage(items)) }, state)
    expect(page().find('[data-test="log-undo-16"]').exists()).toBe(true)
    expect(page().find('[data-test="log-undo-15"]').exists()).toBe(false)
  })

  it('resolves the full command group before undoing from a filtered log', async () => {
    // Adding a lot with an initial bid emitted LotAdded #10, BidPlaced #11, and auto-extend #12.
    // Under the Bids filter only #11 is shown; Undo must fetch the full group and send [10, 11].
    const fullGroup = [
      extend(12, 10),
      entry(11, { cmdSeq: 10, type: 'BidPlaced', category: 'bids' }),
      entry(10, { cmdSeq: 10, type: 'LotAdded', category: 'lots' }),
    ]
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage(fullGroup)),
      [`GET ${base}?categories=bids`]: () => json(200, logPage([fullGroup[1]!])),
      [`GET ${base}?before=36&limit=50`]: () => json(200, logPage(fullGroup)),
      [commandsUrl]: answering(),
    })
    await page().get('[data-test="log-categories"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="log-category-bids"] input').setValue(true)
    await flushPromises()

    await page().get('[data-test="log-undo-10"]').trigger('click')
    await flushPromises()
    expect(undoCommands(api.requests)).toEqual([[10, 11]])
    expect(lastOf(useToast().toasts)?.message).toBe('Undone.')
  })

  it('resolves a command group split across a page boundary before undoing', async () => {
    const bidEvent = entry(51, { cmdSeq: 50, type: 'BidMoved', category: 'bids' })
    const lotEvent = entry(50, { cmdSeq: 50, type: 'LotAdded', category: 'lots' })
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(55), bidEvent], 51)),
      [`GET ${base}?before=76&limit=50`]: () => json(200, logPage([entry(55), bidEvent, lotEvent])),
      [commandsUrl]: answering(),
    })
    await page().get('[data-test="log-undo-50"]').trigger('click')
    await flushPromises()
    expect(undoCommands(api.requests)).toEqual([[50, 51]])
    expect(lastOf(useToast().toasts)?.message).toBe('Undone.')
  })
})

describe('undo helpers', () => {
  it('undoTargets mirrors CommandTargets', () => {
    expect(undoTargets([extend(12, 10), entry(11, { cmdSeq: 10 }), entry(10)])).toEqual([10, 11])
    expect(undoTargets([entry(3, { undoable: false }), entry(2, { rolledBackBy: 9 })])).toEqual([])
  })

  it('mayUndo', () => {
    const mod = { role: 'moderator', permissions: ['editLots'] }
    expect(mayUndo({ kind: 'streamer', id: 'u-9' }, undefined, 'u-1')).toBe(true)
    expect(mayUndo({ kind: 'moderator', id: 'u-1' }, mod, 'u-1')).toBe(true)
    expect(mayUndo({ kind: 'integration' }, mod, 'u-1')).toBe(false)
    expect(mayUndo({ kind: 'integration' }, { ...mod, permissions: ['undoOthers'] }, 'u-1')).toBe(
      true,
    )
  })

  it('unionSeqs', () => {
    expect(unionSeqs([3, 1], [2, 3])).toEqual([1, 2, 3])
  })
})
