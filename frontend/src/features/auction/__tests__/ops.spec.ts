import { existsSync, readdirSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import { OpsGapError, applyOps, fromState, toState } from '../ops'
import { opsScenarios, type OpsFixture } from '../__fixtures__/opsScenarios'
import { bid, header, lot, state } from '../__fixtures__/builders'

/**
 * Golden fixtures written by the backend (M1 design §6.5); absent until B generates them.
 * Vitest's root is frontend/.
 */
const goldenDir = resolve(process.cwd(), '../backend/internal/engine/testdata/ops')

function goldenFixtures(): OpsFixture[] {
  if (!existsSync(goldenDir)) return []
  return readdirSync(goldenDir)
    .filter((file) => file.endsWith('.json'))
    .sort()
    .map((file) => {
      const fixture = JSON.parse(readFileSync(`${goldenDir}/${file}`, 'utf8')) as OpsFixture
      return { ...fixture, name: `${file}: ${fixture.name}` }
    })
}

const golden = goldenFixtures()

/** Fixtures written before M2 have no `spin`: the snapshot's `spin: null`. */
function withSpin(value: OpsFixture['after']): OpsFixture['after'] {
  return { ...value, spin: value.spin ?? null }
}

describe('applyOps', () => {
  it('a names op only renames by its own keys (L37)', () => {
    const start = state({
      seq: 1,
      lots: [lot('l1', 1, 'A', [bid('b1', 100, { participantId: 'toString', nickname: 'tos' })])],
      pending: [bid('q1', 5, { participantId: 'constructor', nickname: 'ctor' })],
    })
    const after = toState(
      applyOps(fromState(start), [
        {
          seq: 2,
          type: 'Test',
          at: '',
          actor: { kind: 'system' },
          ops: [{ op: 'names', names: {} }],
        },
      ]),
    )
    expect(after.lots[0]?.bids[0]?.nickname).toBe('tos')
    expect(after.pending[0]?.nickname).toBe('ctor')
  })

  it.each(opsScenarios.map((f) => [f.name, f] as const))('hand-written: %s', (_name, fixture) => {
    const after = applyOps(fromState(fixture.before), fixture.events)
    expect(toState(after)).toEqual(fixture.after)
  })

  it('finds the backend golden fixtures', () => {
    // A missing directory must fail, not silently skip the contract test.
    expect(golden.length).toBeGreaterThan(0)
  })

  it.each(golden.map((f) => [f.name, f] as const))('golden: %s', (_name, fixture) => {
    const after = applyOps(fromState(fixture.before), fixture.events)
    expect(toState(after)).toEqual(withSpin(fixture.after))
  })

  it('applies a batch one event at a time with the same result', () => {
    for (const fixture of opsScenarios) {
      let live = fromState(fixture.before)
      for (const event of fixture.events) live = applyOps(live, [event])
      expect(toState(live)).toEqual(fixture.after)
    }
  })

  it('does not mutate the input state', () => {
    for (const fixture of opsScenarios) {
      const before = fromState(fixture.before)
      const snapshot = JSON.parse(JSON.stringify(before)) as unknown
      applyOps(before, fixture.events)
      expect(JSON.parse(JSON.stringify(before))).toEqual(snapshot)
    }
  })

  it('keeps untouched lots by identity (structural sharing)', () => {
    const a = lot('l1', 1, 'A', [bid('b1', 1)])
    const b = lot('l2', 2, 'B', [bid('b2', 2)])
    const live = fromState(state({ seq: 1, lots: [a, b] }))
    const next = applyOps(live, [
      {
        seq: 2,
        type: 'LotRenamed',
        at: '',
        actor: { kind: 'streamer' },
        ops: [{ op: 'lot.update', header: header(a, { name: 'A2' }) }],
      },
    ])
    expect(next.lots.l2).toBe(live.lots.l2)
    expect(next.lots.l1).not.toBe(live.lots.l1)
    expect(next.lots.l1?.bids).toBe(live.lots.l1?.bids)
    expect(next.pending).toBe(live.pending)
    expect(next.seq).toBe(2)
  })

  it('skips old events and returns the same object when nothing applies', () => {
    const live = fromState(state({ seq: 5 }))
    expect(applyOps(live, [{ seq: 5, type: 'X', at: '', actor: { kind: 'x' }, ops: [] }])).toBe(
      live,
    )
    expect(applyOps(live, [])).toBe(live)
  })

  it('throws OpsGapError on a gap', () => {
    const live = fromState(state({ seq: 5 }))
    expect(() =>
      applyOps(live, [{ seq: 7, type: 'X', at: '', actor: { kind: 'x' }, ops: [] }]),
    ).toThrow(OpsGapError)
  })

  it('clamps indexes, ignores unknown ids and unknown ops', () => {
    const a = lot('l1', 1, 'A', [bid('b1', 1)])
    const live = fromState(state({ seq: 1, lots: [a] }))
    const next = applyOps(live, [
      {
        seq: 2,
        type: 'X',
        at: '',
        actor: { kind: 'x' },
        ops: [
          { op: 'bid.add', where: 'l1', index: 99, bid: bid('b2', 2) },
          { op: 'bid.add', where: 'pending', index: -3, bid: bid('q1', 3) },
          { op: 'bid.add', where: 'nope', index: 0, bid: bid('b3', 3) },
          { op: 'bid.remove', bidId: 'missing' },
          { op: 'lot.update', header: header(lot('zz', 9, 'Z')) },
          { op: 'lot.remove', lotId: 'zz' },
          { op: 'something.new' },
          { op: 'lot.add', lot: lot('l2', 2, 'B'), index: -1 },
        ],
      },
    ])
    expect(next.lotOrder).toEqual(['l2', 'l1'])
    expect(next.lots.l1?.bids.map((x) => x.id)).toEqual(['b1', 'b2'])
    expect(next.pending.map((x) => x.id)).toEqual(['q1'])
  })
})
