import { afterEach, describe, expect, it } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { json } from '@/__tests__/fetchMock'
import type { EventLog, LogEntry } from '@/shared/api/generated/dto'
import { aiStatus } from '@/features/ai/__fixtures__/ai'
import { cleanup, mountBoard, page } from '../../__tests__/boardHarness'
import { emitServerClockChange } from '@/shared/api/ws'
import { sampleState, spin } from '../../__fixtures__/builders'

const base = '/api/v1/auctions/auc-1/events'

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

function logPage(items: LogEntry[], nextBefore?: number): EventLog {
  return {
    items,
    nextBefore,
    people: { 'u-1': 'Carlic', 'u-2': 'Bob', 'p-1': 'viewer_one' },
    lots: { 'lot-1': { number: 1, name: 'Elden Ring' } },
  }
}

afterEach(cleanup)

async function openLog(routes: Parameters<typeof mountBoard>[0] = {}) {
  const mounted = await mountBoard(routes)
  await mounted.wrapper.get('[data-test="top-log"]').trigger('click')
  await flushPromises()
  return mounted
}

describe('EventLogPanel (M4-04)', () => {
  it('shows the newest page grouped by command, with names and undone entries', async () => {
    const first = logPage([
      entry(12, {
        type: 'UndoApplied',
        category: 'undo',
        cmdSeq: 11,
        changes: [{ entity: 'event', field: 'undone', to: [9] }],
      }),
      entry(11, { type: 'LotRestored', cmdSeq: 11, causation: 9, undoable: false }),
      entry(10, {
        type: 'BidQueued',
        category: 'queue',
        actor: { kind: 'moderator', id: 'u-2' },
        changes: [
          {
            entity: 'bid',
            id: 'b-9',
            field: 'added',
            to: { lot: null, participant: 'p-1', source: 'manual' },
          },
          { entity: 'bid', id: 'b-9', field: 'amount', to: 700 },
        ],
      }),
      entry(9, { undoneBy: 12 }),
    ])
    await openLog({ routes: { [`GET ${base}`]: () => json(200, first) } })

    const log = page().get('[data-test="event-log"]')
    const groups = log.findAll('.log__group')
    expect(groups).toHaveLength(3)
    expect(groups[0]!.text()).toContain('Carlic')
    expect(groups[0]!.text()).toContain('#11')
    expect(log.get('[data-test="log-group-10"]').text()).toContain('Bob')
    expect(log.get('[data-test="log-entry-10"]').text()).toContain('viewer_one: 700 → the queue')
    const undone = log.get('[data-test="log-entry-9"]')
    expect(undone.classes()).toContain('log__entry--undone')
    expect(undone.text()).toContain('Undone (#12)')
  })

  it('filters by category and person, and loads older pages', async () => {
    const { api } = await openLog({
      routes: {
        [`GET ${base}`]: () => json(200, logPage([entry(12), entry(11)], 11)),
        [`GET ${base}?before=11`]: () => json(200, logPage([entry(10)])),
        [`GET ${base}?categories=queue`]: () => json(200, logPage([])),
        [`GET ${base}?actor=integration&categories=queue`]: () => json(200, logPage([])),
      },
    })
    await page().get('[data-test="log-more"]').trigger('click')
    await flushPromises()
    expect(page().findAll('.log__group')).toHaveLength(3)
    expect(page().find('[data-test="log-more"]').exists()).toBe(false)

    await page().get('[data-test="log-categories"]').trigger('click')
    await flushPromises()
    await page().get('[data-test="log-category-queue"] input').setValue(true)
    await flushPromises()
    expect(page().get('[data-test="log-empty"]').text()).toBe('Nothing matches these filters.')

    await page().get('select[data-test="log-person"]').setValue('integration')
    await flushPromises()
    const urls = api.requests.filter((r) => r.url.startsWith(base)).map((r) => r.url)
    expect(urls).toEqual([
      base,
      `${base}?before=11`,
      `${base}?categories=queue`,
      `${base}?actor=integration&categories=queue`,
    ])
  })

  it('refreshes the newest page when the auction moves on while it is open', async () => {
    let calls = 0
    const { fake } = await openLog({
      routes: {
        [`GET ${base}`]: () => {
          calls++
          return json(200, logPage(calls === 1 ? [entry(12)] : [entry(13), entry(12)]))
        },
      },
    })
    fake.events('auc-1', [
      {
        seq: 13,
        type: 'LotRenamed',
        at: '2026-11-21T19:01:00Z',
        actor: { kind: 'streamer', id: 'u-1' },
        ops: [],
      },
    ])
    await new Promise((r) => setTimeout(r, 600))
    await flushPromises()
    expect(calls).toBe(2)
    expect(
      page()
        .findAll('.log__group')
        .map((g) => g.attributes('data-test')),
    ).toEqual(['log-group-13', 'log-group-12'])
  })

  it('marks an entry on an older page undone when it is undone while the log is open', async () => {
    let undone = false
    const { fake, api } = await openLog({
      routes: {
        [`GET ${base}`]: () =>
          json(
            200,
            logPage(undone ? [entry(13, { type: 'UndoApplied' }), entry(12)] : [entry(12)], 12),
          ),
        [`GET ${base}?before=12`]: () =>
          json(200, logPage([entry(11, undone ? { undoneBy: 13 } : {})], 11)),
      },
    })
    await page().get('[data-test="log-more"]').trigger('click')
    await flushPromises()
    const old = () => page().get('[data-test="log-entry-11"]')
    expect(old().classes()).not.toContain('log__entry--undone')

    undone = true
    fake.events('auc-1', [
      {
        seq: 13,
        type: 'UndoApplied',
        at: '2026-11-21T19:01:00Z',
        actor: { kind: 'streamer', id: 'u-1' },
        ops: [],
      },
    ])
    await new Promise((r) => setTimeout(r, 600))
    await flushPromises()
    expect(old().classes()).toContain('log__entry--undone')
    expect(old().text()).toContain('Undone (#13)')
    // The pages loaded before stay loaded, each once, and paging goes on after them.
    expect(page().findAll('.log__group')).toHaveLength(3)
    expect(page().find('[data-test="log-more"]').exists()).toBe(true)

    // Any other change still refreshes the newest page only.
    const before = api.requests.length
    fake.events('auc-1', [
      {
        seq: 14,
        type: 'LotRenamed',
        at: '2026-11-21T19:02:00Z',
        actor: { kind: 'streamer', id: 'u-1' },
        ops: [],
      },
    ])
    await new Promise((r) => setTimeout(r, 600))
    await flushPromises()
    expect(api.requests.slice(before).map((r) => r.url)).toEqual([base])
  })

  it.each([true, false])(
    'offers AI as a person only while it is offered (%s)',
    async (available) => {
      await openLog({
        routes: {
          [`GET ${base}`]: () => json(200, logPage([entry(12)])),
          'GET /api/v1/ai/status': () => json(200, aiStatus({ available })),
        },
      })
      const people = page()
        .get('[data-test="log-person"]')
        .findAll('option')
        .map((option) => option.attributes('value'))
      expect(people).toContain('system')
      expect(people.includes('ai')).toBe(available)
    },
  )

  it('says when the log could not be loaded, and retries', async () => {
    let fail = true
    await openLog({
      routes: {
        [`GET ${base}`]: () =>
          fail ? json(500, { code: 'internal', message: 'x' }) : json(200, logPage([entry(12)])),
      },
    })
    expect(page().get('[data-test="log-failed"]').text()).toContain('Couldn’t load the log.')
    fail = false
    await page().get('[data-test="log-failed"] button').trigger('click')
    await flushPromises()
    expect(page().find('[data-test="log-failed"]').exists()).toBe(false)
    expect(page().findAll('.log__group')).toHaveLength(1)
  })

  it('hides bid amounts when the streamer hides amounts', async () => {
    const bidEntry = entry(12, {
      changes: [
        {
          entity: 'bid',
          id: 'b-9',
          field: 'added',
          to: { lot: 'lot-1', participant: 'p-1', source: 'manual' },
        },
        { entity: 'bid', id: 'b-9', field: 'amount', to: 700 },
      ],
    })
    await openLog({
      state: sampleState(),
      settings: {
        display: {
          ...(await import('@/features/settings/store')).defaultSettings().display,
          hideAmounts: true,
        },
      },
      routes: { [`GET ${base}`]: () => json(200, logPage([bidEntry])) },
    })
    expect(page().get('[data-test="log-entry-12"]').text()).toBe(
      'viewer_one: bid → lot #1 Elden Ring',
    )
  })

  describe('while the wheel turns', () => {
    const wheelEntry = (seq: number, field: string) =>
      entry(seq, {
        type: 'WheelSpun',
        category: 'wheel',
        changes: [{ entity: 'wheel', field, to: 'lot-1' }],
      })
    const text = (seq: number) => page().get(`[data-test="log-entry-${seq}"]`).text()

    it.each([
      ['outcome', 'en', 'The wheel is turning…', 'Spun the wheel: lot #1 Elden Ring'],
      ['duel', 'en', 'The wheel is turning…', 'Won a duel: lot #1 Elden Ring'],
      ['knockedOut', 'ru', 'Колесо крутится…', 'Выбывает лот #1 Elden Ring'],
    ] as const)('%s (%s) is told when it stops', async (field, locale, turning, result) => {
      const base12 = sampleState()
      const state = { ...base12, seq: 12, spin: spin(base12.lots, 0, { seq: 12 }) }
      const { fake } = await openLog({
        state,
        locale,
        routes: {
          [`GET ${base}`]: () => json(200, logPage([wheelEntry(12, field), wheelEntry(11, field)])),
        },
      })
      expect(text(12)).toBe(turning)
      expect(text(11)).toBe(result)
      fake.setOffset(12_400)
      emitServerClockChange()
      await flushPromises()
      expect(text(12)).toBe(turning)
      fake.setOffset(12_500)
      emitServerClockChange()
      await flushPromises()
      expect(text(12)).toBe(result)
    })

    it('a spin this tab has not heard of yet says nothing either', async () => {
      await openLog({
        state: { ...sampleState(), seq: 12 },
        routes: { [`GET ${base}`]: () => json(200, logPage([wheelEntry(13, 'outcome')])) },
      })
      expect(text(13)).toBe('The wheel is turning…')
    })
  })
})
