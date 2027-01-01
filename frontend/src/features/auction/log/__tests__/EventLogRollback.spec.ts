import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json, lastOf, type Handler } from '@/__tests__/fetchMock'
import { useToast } from '@/shared/ui'
import type { EventLog, LogEntry, RollbackPreview } from '@/shared/api/generated/dto'
import { cleanup, commands, mountBoard, page } from '../../__tests__/boardHarness'
import { sampleState } from '../../__fixtures__/builders'

const base = '/api/v1/auctions/auc-1/events'
const previewUrl = (toSeq: number) => `GET /api/v1/auctions/auc-1/rollback-preview?toSeq=${toSeq}`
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

function logPage(items: LogEntry[]): EventLog {
  return {
    items,
    people: { 'u-1': 'Carlic', 'u-2': 'Bob' },
    lots: { 'lot-1': { number: 1, name: 'Elden Ring' } },
  }
}

function preview(extra: Partial<RollbackPreview> = {}): RollbackPreview {
  return {
    toSeq: 15,
    seenSeq: 30,
    lotsRestored: 1,
    lotsRemoved: 0,
    lotsChanged: 2,
    manualBidsRestored: 0,
    manualBidsRemoved: 3,
    requeued: 2,
    keptRemoved: 1,
    metaChanged: false,
    people: ['Carlic', ''],
    ...extra,
  }
}

/** Answers the commands POSTs in turn with `answers`; then 200. */
function answering(...answers: Response[]): Handler {
  let seq = 100
  return () => answers.shift() ?? json(200, { seq: ++seq, firstSeq: seq })
}

const live = (extra = {}) => ({ ...sampleState(), seq: 30, ...extra })

afterEach(cleanup)

async function openLog(routes: Record<string, Handler>, state = live()) {
  const mounted = await mountBoard({ state, routes })
  await mounted.wrapper.get('[data-test="top-log"]').trigger('click')
  await flushPromises()
  return mounted
}

function sent(requests: Parameters<typeof commands>[0], type: string) {
  return commands(requests)
    .filter((c) => c.type === type)
    .map((c) => c.payload)
}

describe('rollback from the event log (M4-06)', () => {
  it('previews "Roll back to here" and sends the preview’s seenSeq', async () => {
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(30), entry(15)])),
      [previewUrl(15)]: () => json(200, preview()),
      [commandsUrl]: answering(),
    })
    // Not on the newest action: there is nothing after it to roll back.
    expect(page().find('[data-test="log-rollback-30"]').exists()).toBe(false)
    await page().get('[data-test="log-rollback-15"]').trigger('click')
    await flushPromises()

    const dialog = page().get('[data-test="rollback-dialog"]')
    expect(dialog.get('[data-test="rollback-changes"]').text()).toContain('1 lot comes back')
    expect(dialog.get('[data-test="rollback-lotsChanged"]').text()).toBe('2 lots change')
    expect(dialog.get('[data-test="rollback-manualBidsRemoved"]').text()).toBe(
      '3 manual bids are removed',
    )
    expect(dialog.get('[data-test="rollback-requeued"]').text()).toBe(
      '2 Twitch bids go back to the queue',
    )
    expect(dialog.get('[data-test="rollback-keptRemoved"]').text()).toBe(
      '1 removed Twitch bid stays removed',
    )
    expect(dialog.get('[data-test="rollback-people"]').text()).toBe(
      'Reverts the changes of Carlic, Deleted user',
    )
    expect(dialog.get('[data-test="rollback-timer"]').text()).toBe(
      'Timer and wheel are not changed.',
    )

    await page().get('[data-test="rollback-confirm"]').trigger('click')
    await flushPromises()
    expect(sent(api.requests, 'rollback')).toEqual([{ toSeq: 15, seenSeq: 30 }])
    expect(lastOf(useToast().toasts)?.message).toBe('Rolled back to #15.')
    expect(page().find('[data-test="rollback-dialog"]').exists()).toBe(false)
  })

  it('previews again after a conflict and confirms with the new seenSeq', async () => {
    let previews = 0
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(30), entry(15)])),
      [previewUrl(15)]: () => json(200, preview({ seenSeq: 30 + previews++ })),
      [commandsUrl]: answering(json(409, { code: 'conflict', message: 'someone acted', seq: 31 })),
    })
    await page().get('[data-test="log-rollback-15"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="rollback-changed"]').exists()).toBe(false)

    await page().get('[data-test="rollback-confirm"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="rollback-changed"]').text()).toContain('Someone changed')
    expect(useToast().toasts.some((t) => t.tone === 'danger')).toBe(false)

    await page().get('[data-test="rollback-confirm"]').trigger('click')
    await flushPromises()
    expect(sent(api.requests, 'rollback')).toEqual([
      { toSeq: 15, seenSeq: 30 },
      { toSeq: 15, seenSeq: 31 },
    ])
  })

  it('cannot confirm a blocked rollback', async () => {
    await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(30), entry(15)])),
      [previewUrl(15)]: () => json(200, preview({ blocked: 'negative_lot' })),
    })
    await page().get('[data-test="log-rollback-15"]').trigger('click')
    await flushPromises()
    expect(page().get('[data-test="rollback-blocked"]').text()).toContain('negative')
    expect(page().get('[data-test="rollback-confirm"]').attributes('disabled')).toBeDefined()
  })

  it('offers it only with Roll back and Undo others', async () => {
    const items = [entry(30), entry(15)]
    await openLog(
      { [`GET ${base}`]: () => json(200, logPage(items)) },
      live({ viewer: { role: 'moderator', permissions: ['editLots', 'rollback'] } }),
    )
    expect(page().find('[data-test="log-rollback-15"]').exists()).toBe(false)
    cleanup()
    await openLog(
      { [`GET ${base}`]: () => json(200, logPage(items)) },
      live({ viewer: { role: 'moderator', permissions: ['rollback', 'undoOthers'] } }),
    )
    expect(page().find('[data-test="log-rollback-15"]').exists()).toBe(true)
  })

  it('describes a rollback in the log and offers its Undo', async () => {
    const rolledBack = entry(30, {
      type: 'RolledBack',
      category: 'rollback',
      changes: [{ entity: 'event', field: 'rolledBack', to: 15 }],
    })
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage([rolledBack, entry(20, { rolledBackBy: 30 })])),
      [commandsUrl]: answering(),
    })
    expect(page().get('[data-test="log-entry-30"]').text()).toContain(
      'Rolled the auction back to right after #15',
    )
    expect(page().get('[data-test="log-entry-20"]').text()).toContain('Rolled back (#30)')
    expect(page().find('[data-test="log-undo-20"]').exists()).toBe(false)
    await page().get('[data-test="log-undo-30"]').trigger('click')
    await flushPromises()
    expect(sent(api.requests, 'undo')).toEqual([{ seqs: [30] }])
  })

  it('opens the rollback preview from "too many changes to undo"', async () => {
    await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(30), entry(15)])),
      [previewUrl(14)]: () => json(200, preview({ toSeq: 14 })),
      [commandsUrl]: answering(
        json(409, { code: 'too_many_dependents', message: 'too many', seq: 15 }),
      ),
    })
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="undo-open-rollback"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="undo-dialog"]').exists()).toBe(false)
    expect(page().get('[data-test="rollback-confirm"]').text()).toContain('Roll back to #14')
  })

  it('undoes the rollback from "already rolled back"', async () => {
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(30), entry(15)])),
      [commandsUrl]: answering(json(409, { code: 'rolled_back', message: 'rolled back', seq: 30 })),
    })
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="undo-the-rollback"]').trigger('click')
    await flushPromises()
    expect(sent(api.requests, 'undo')).toEqual([{ seqs: [15] }, { seqs: [30] }])
    expect(lastOf(useToast().toasts)?.message).toBe('Undone.')
  })

  it('hides the hints’ buttons without the rollback permissions', async () => {
    await openLog(
      {
        [`GET ${base}`]: () => json(200, logPage([entry(30), entry(15)])),
        [commandsUrl]: answering(
          json(409, { code: 'too_many_dependents', message: 'too many', seq: 15 }),
        ),
      },
      live({ viewer: { role: 'moderator', permissions: ['editLots', 'undoOthers'] } }),
    )
    await page().get('[data-test="log-undo-15"]').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="undo-message"]').exists()).toBe(true)
    expect(page().find('[data-test="undo-open-rollback"]').exists()).toBe(false)
  })

  it('resolves an incomplete filtered command group before previewing rollback', async () => {
    const whole = [
      entry(20),
      entry(15, { cmdSeq: 14, category: 'bids', type: 'BidPlaced' }),
      entry(14, { cmdSeq: 14 }),
    ]
    await openLog({
      [`GET ${base}`]: () => json(200, logPage(whole)),
      [`GET ${base}?categories=lots`]: () =>
        json(200, logPage([entry(20), entry(14, { cmdSeq: 14 })])),
      // The unfiltered look-up finds both #14 (LotAdded) and #15 (BidPlaced).
      [`GET ${base}?before=39&limit=50`]: () => json(200, logPage(whole)),
      [previewUrl(15)]: () => json(200, preview({ toSeq: 15 })),
    })
    await page().get('[data-test="log-categories"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="log-category-lots"] input').setValue(true)
    await flushPromises()
    await page().get('[data-test="log-rollback-14"]').trigger('click')
    await flushPromises()

    expect(page().get('[data-test="rollback-confirm"]').text()).toContain('Roll back to #15')
  })

  it('allows confirming a queue-order-only rollback when queueChanged is true', async () => {
    const { api } = await openLog({
      [`GET ${base}`]: () => json(200, logPage([entry(30), entry(15)])),
      [previewUrl(15)]: () =>
        json(
          200,
          preview({
            lotsRestored: 0,
            lotsRemoved: 0,
            lotsChanged: 0,
            manualBidsRestored: 0,
            manualBidsRemoved: 0,
            requeued: 0,
            keptRemoved: 0,
            metaChanged: false,
            queueChanged: true,
          }),
        ),
      [commandsUrl]: answering(),
    })
    await page().get('[data-test="log-rollback-15"]').trigger('click')
    await flushPromises()

    expect(page().find('[data-test="rollback-nothing"]').exists()).toBe(false)
    expect(page().get('[data-test="rollback-queueChanged"]').text()).toContain('queue')
    expect(page().get('[data-test="rollback-confirm"]').attributes('disabled')).toBeUndefined()

    await page().get('[data-test="rollback-confirm"]').trigger('click')
    await flushPromises()
    expect(sent(api.requests, 'rollback')).toEqual([{ toSeq: 15, seenSeq: 30 }])
  })
})
