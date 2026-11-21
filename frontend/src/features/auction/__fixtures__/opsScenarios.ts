/**
 * Hand-written ops scenarios in the golden-fixture shape (M1 design §6.5): `before`, the
 * `events` the server would send (ops emitted in the §6.4 order), and the expected `after`.
 * They stand in for the generated fixtures in backend/internal/engine/testdata/ops until those
 * exist; the ops test runs both.
 */
import type { AuctionState, LiveEvent, Op } from '@/shared/api/contract'
import { T0, T0_MS, bid, header, lot, meta, spin, state, timer } from './builders'

export interface OpsFixture {
  name: string
  before: AuctionState
  events: LiveEvent[]
  after: AuctionState
}

function ev(seq: number, type: string, ops: Op[]): LiveEvent {
  return { seq, type, at: T0, actor: { kind: 'streamer', id: 'u-1' }, ops }
}

const queued = (id: string, nick: string, amount: number) =>
  bid(id, amount, { nickname: nick, participantId: `p-${nick}`, fromQueue: true })

function addLotWithAmount(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 100)])
  const before = state({ seq: 4, lots: [a] })
  const newBid = bid('b2', 50)
  const b = lot('l2', 2, 'B', [newBid])
  return {
    name: 'add lot with amount',
    before,
    events: [
      ev(5, 'LotAdded', [
        { op: 'lot.add', lot: { ...b, bids: [], total: 0, effective: 0 }, index: 1 },
      ]),
      ev(6, 'BidPlaced', [
        { op: 'bid.add', where: 'l2', index: 0, bid: newBid },
        { op: 'lot.update', header: header(b) },
      ]),
    ],
    after: state({ seq: 6, lots: [a, b] }),
  }
}

function renameLot(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 100)])
  return {
    name: 'rename',
    before: state({ seq: 2, lots: [a] }),
    events: [ev(3, 'LotRenamed', [{ op: 'lot.update', header: header(a, { name: 'Alpha' }) }])],
    after: state({ seq: 3, lots: [{ ...a, name: 'Alpha' }] }),
  }
}

function deleteLotWithQueueBids(): OpsFixture {
  const q1 = queued('q1', 'viewer_one', 300)
  const manual = bid('b2', 40)
  const a = lot('l1', 1, 'A', [q1, manual])
  const b = lot('l2', 2, 'B', [bid('b3', 10)])
  const waiting = queued('q0', 'kira', 5)
  return {
    name: 'delete lot with queue bids',
    before: state({ seq: 9, lots: [a, b], pending: [waiting] }),
    events: [
      ev(10, 'LotDeleted', [
        { op: 'lot.remove', lotId: 'l1' },
        { op: 'bid.add', where: 'pending', index: 1, bid: q1 },
      ]),
    ],
    after: state({ seq: 10, lots: [b], pending: [waiting, q1] }),
  }
}

function queueAddPlaceDelete(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 100)])
  const q1 = queued('q1', 'viewer_one', 300)
  const q2 = queued('q2', 'kira', 20)
  const placed = { ...q1, placedBy: 'u-1' }
  const a2 = lot('l1', 1, 'A', [bid('b1', 100), placed])
  return {
    name: 'queue add, place and delete',
    before: state({ seq: 1, lots: [a] }),
    events: [
      ev(2, 'BidQueued', [{ op: 'bid.add', where: 'pending', index: 0, bid: q1 }]),
      ev(3, 'BidQueued', [{ op: 'bid.add', where: 'pending', index: 1, bid: q2 }]),
      ev(4, 'BidMoved', [
        { op: 'bid.remove', bidId: 'q1' },
        { op: 'bid.add', where: 'l1', index: 1, bid: placed },
        { op: 'lot.update', header: header(a2) },
      ]),
      ev(5, 'BidRemoved', [{ op: 'bid.remove', bidId: 'q2' }]),
    ],
    after: state({ seq: 5, lots: [a2], pending: [] }),
  }
}

function createLotFromBid(): OpsFixture {
  const q1 = queued('q1', 'viewer_one', 300)
  const b = lot('l2', 2, 'silksong pls', [q1])
  return {
    name: 'create lot from bid',
    before: state({ seq: 3, pending: [q1] }),
    events: [
      ev(4, 'LotAdded', [
        { op: 'lot.add', lot: { ...b, bids: [], total: 0, effective: 0 }, index: 0 },
      ]),
      ev(5, 'BidMoved', [
        { op: 'bid.remove', bidId: 'q1' },
        { op: 'bid.add', where: 'l2', index: 0, bid: q1 },
        { op: 'lot.update', header: header(b) },
      ]),
    ],
    after: state({ seq: 5, lots: [b] }),
  }
}

function split(): OpsFixture {
  const source = queued('q1', 'viewer_one', 100)
  const a = lot('l1', 1, 'Game A', [bid('b1', 10)])
  const b = lot('l2', 2, 'Game B')
  const pa = { ...source, id: 'q1-a', amount: 30, splitGroupId: 'q1' }
  const pb = { ...source, id: 'q1-b', amount: 70, splitGroupId: 'q1' }
  const a2 = lot('l1', 1, 'Game A', [bid('b1', 10), pa])
  const b2 = lot('l2', 2, 'Game B', [pb])
  return {
    name: 'split',
    before: state({ seq: 7, lots: [a, b], pending: [source] }),
    events: [
      ev(8, 'BidSplit', [
        { op: 'bid.remove', bidId: 'q1' },
        { op: 'bid.add', where: 'l1', index: 1, bid: pa },
        { op: 'bid.add', where: 'l2', index: 0, bid: pb },
        { op: 'lot.update', header: header(a2) },
        { op: 'lot.update', header: header(b2) },
      ]),
    ],
    after: state({ seq: 8, lots: [a2, b2] }),
  }
}

function merge(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 10)])
  const b = lot('l2', 2, 'B', [bid('b2', 20), bid('b3', 5)])
  const c = lot('l3', 3, 'C', [bid('b4', 30)])
  const c2 = lot('l3', 3, 'C', [bid('b4', 30), bid('b1', 10), bid('b2', 20), bid('b3', 5)])
  return {
    name: 'merge',
    before: state({ seq: 20, lots: [a, b, c] }),
    events: [
      ev(21, 'LotsMerged', [
        { op: 'lot.remove', lotId: 'l1' },
        { op: 'lot.remove', lotId: 'l2' },
        { op: 'bid.add', where: 'l3', index: 1, bid: bid('b1', 10) },
        { op: 'bid.add', where: 'l3', index: 2, bid: bid('b2', 20) },
        { op: 'bid.add', where: 'l3', index: 3, bid: bid('b3', 5) },
        { op: 'lot.update', header: header(c2) },
      ]),
    ],
    after: state({ seq: 21, lots: [c2] }),
  }
}

function lockWithOtherLocked(): OpsFixture {
  // U = 300 (B). A locked at 25 % → 300 × 2500 / 7500 = 100. Locking C at 25 % too:
  // Σbp = 5000 → A = 300 × 2500 / 5000 = 150, C = 150.
  const a = lot('l1', 1, 'A', [bid('b1', 100)], { lockedBp: 2500, effective: 100 })
  const b = lot('l2', 2, 'B', [bid('b2', 300)])
  const c = lot('l3', 3, 'C', [bid('b3', 50)])
  const a2 = { ...a, effective: 150 }
  const c2 = { ...c, lockedBp: 2500, effective: 150 }
  return {
    name: 'lock with other lots locked',
    before: state({ seq: 30, lots: [a, b, c] }),
    events: [
      ev(31, 'LotLockChanged', [
        { op: 'lot.update', header: header(a2) },
        { op: 'lot.update', header: header(c2) },
      ]),
    ],
    after: state({ seq: 31, lots: [a2, b, c2] }),
  }
}

function addCostUnlocks(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 100)], { lockedBp: 5000, effective: 300 })
  const b = lot('l2', 2, 'B', [bid('b2', 300)])
  const extra = bid('b3', 20)
  const a2 = lot('l1', 1, 'A', [bid('b1', 100), extra])
  return {
    name: 'add cost unlocks a locked lot',
    before: state({ seq: 40, lots: [a, b] }),
    events: [
      ev(41, 'BidPlaced', [
        { op: 'bid.add', where: 'l1', index: 1, bid: extra },
        { op: 'lot.update', header: header(a2, { lockedBp: 5000, effective: 320 }) },
      ]),
      // The header no longer carries lockedBp: the client must drop it.
      ev(42, 'LotLockChanged', [{ op: 'lot.update', header: header(a2) }]),
    ],
    after: state({ seq: 42, lots: [a2, b] }),
  }
}

function clearAllAndUndo(): OpsFixture {
  const q1 = queued('q1', 'viewer_one', 300)
  const a = lot('l1', 1, 'A', [q1, bid('b1', 10)])
  const b = lot('l2', 2, 'B', [bid('b2', 20)])
  return {
    name: 'clear all, then undo',
    before: state({ seq: 50, lots: [a, b] }),
    events: [
      ev(51, 'LotsReplaced', [
        { op: 'lot.remove', lotId: 'l1' },
        { op: 'lot.remove', lotId: 'l2' },
        { op: 'bid.add', where: 'pending', index: 0, bid: q1 },
      ]),
      ev(52, 'LotsReplaced', [
        { op: 'bid.remove', bidId: 'q1' },
        { op: 'lot.add', lot: a, index: 0 },
        { op: 'lot.add', lot: b, index: 1 },
      ]),
      ev(53, 'UndoApplied', []),
    ],
    after: state({ seq: 53, lots: [a, b] }),
  }
}

function loadAppend(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 10)])
  const n1 = lot('l2', 2, 'Loaded 1', [bid('b2', 500)])
  const n2 = lot('l3', 3, 'Loaded 2', [], { pinned: true })
  return {
    name: 'load in append mode',
    before: state({ seq: 60, lots: [a] }),
    events: [
      ev(61, 'LotsReplaced', [
        { op: 'lot.add', lot: n1, index: 1 },
        { op: 'lot.add', lot: n2, index: 2 },
      ]),
    ],
    after: state({ seq: 61, lots: [a, n1, n2] }),
  }
}

function timerAndEnd(): OpsFixture {
  const running = timer({
    state: 'running',
    endsAtMs: T0_MS + 600_000,
    runningSinceMs: T0_MS,
    remainingMs: 0,
    runMs: 0,
  })
  const paused = timer({ state: 'paused', remainingMs: 540_000, runMs: 60_000 })
  const extended = timer({ state: 'paused', remainingMs: 570_000, runMs: 60_000 })
  const ended = meta({
    status: 'ended',
    endedAt: T0,
    winner: { lotId: 'l1', lotName: 'A', total: 10, effective: 10, method: 'topBid' },
  })
  const a = lot('l1', 1, 'A', [bid('b1', 10)])
  return {
    name: 'timer start, pause, add, end auction',
    before: state({ seq: 70, lots: [a] }),
    events: [
      ev(71, 'TimerChanged', [{ op: 'timer', timer: running }]),
      ev(72, 'TimerChanged', [{ op: 'timer', timer: paused }]),
      ev(73, 'TimerChanged', [{ op: 'timer', timer: extended }]),
      ev(74, 'AuctionEnded', [
        { op: 'auction', auction: ended },
        { op: 'timer', timer: { ...extended, state: 'stopped' } },
      ]),
    ],
    after: state({
      seq: 74,
      auction: ended,
      lots: [a],
      timer: { ...extended, state: 'stopped' },
    }),
  }
}

function orderAndNames(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 10, { participantId: 'p-x', nickname: 'x' })])
  const b = lot('l2', 2, 'B', [bid('b2', 20)])
  const q = queued('q1', 'x', 5)
  const renamed = (l: typeof a) => ({
    ...l,
    bids: l.bids.map((x) => (x.participantId === 'p-x' ? { ...x, nickname: 'Anonymous' } : x)),
  })
  return {
    name: 'lot.order and names',
    before: state({ seq: 80, lots: [a, b], pending: [{ ...q, participantId: 'p-x' }] }),
    events: [
      ev(81, 'Test', [{ op: 'lot.order', lotIds: ['l2', 'l1'] }]),
      ev(82, 'ParticipantErased', [{ op: 'names', names: { 'p-x': 'Anonymous' } }]),
    ],
    after: state({
      seq: 82,
      lots: [b, renamed(a)],
      pending: [{ ...q, participantId: 'p-x', nickname: 'Anonymous' }],
    }),
  }
}

function reset(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 10)])
  const full = state({ seq: 91, lots: [lot('l9', 9, 'Fresh', [bid('b9', 99)])] })
  return {
    name: 'reset (more than 500 ops)',
    before: state({ seq: 90, lots: [a] }),
    events: [ev(91, 'LotsReplaced', [{ op: 'reset', state: full }])],
    after: full,
  }
}

function spinThenStale(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 100)])
  const b = lot('l2', 2, 'B', [bid('b2', 300)])
  const spun = spin([a, b], 250, { seq: 41 })
  const stale = { ...spun, current: false }
  const b2 = lot('l2', 2, 'B', [bid('b2', 300), bid('b3', 5)])
  return {
    name: 'spin, then a bid makes it stale (spin op in the same event)',
    before: state({ seq: 40, lots: [a, b] }),
    events: [
      ev(41, 'WheelSpun', [{ op: 'spin', spin: spun }]),
      ev(42, 'BidPlaced', [
        { op: 'bid.add', where: 'l2', index: 1, bid: bid('b3', 5) },
        { op: 'lot.update', header: header(b2) },
        { op: 'spin', spin: stale },
      ]),
    ],
    after: state({ seq: 42, lots: [a, b2], spin: stale }),
  }
}

function confirmSpin(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 100)])
  const spun = spin([a], 0, { seq: 51 })
  const ended = meta({
    status: 'ended',
    endedAt: T0,
    winner: {
      lotId: 'l1',
      lotName: 'A',
      total: 100,
      effective: 100,
      method: 'wheel',
      poolTotal: 100,
      atOrBelow: 100,
      spinSeq: 51,
    },
  })
  return {
    name: 'a re-spin replaces the spin; confirm ends the auction',
    before: state({ seq: 50, lots: [a], spin: { ...spun, id: 'older', seq: 49 } }),
    events: [
      ev(51, 'WheelSpun', [{ op: 'spin', spin: spun }]),
      ev(52, 'AuctionEnded', [
        { op: 'auction', auction: ended },
        { op: 'timer', timer: timer() },
      ]),
    ],
    after: state({ seq: 52, auction: ended, lots: [a], spin: spun }),
  }
}

function spinCurrentFlips(): OpsFixture {
  const a = lot('l1', 1, 'A', [bid('b1', 100)])
  const spun = spin([a], 10, { seq: 60 })
  const a2 = lot('l1', 1, 'A', [bid('b1', 100), bid('b2', 1)])
  return {
    name: 'spin.current flips staleness without resending the spin',
    before: state({ seq: 60, lots: [a], spin: spun }),
    events: [
      ev(61, 'BidPlaced', [
        { op: 'bid.add', where: 'l1', index: 1, bid: bid('b2', 1) },
        { op: 'lot.update', header: header(a2) },
        { op: 'spin.current', current: false } as Op,
      ]),
      ev(62, 'BidRemoved', [
        { op: 'bid.remove', bidId: 'b2' },
        { op: 'lot.update', header: header(a) },
        { op: 'spin.current', current: true } as Op,
      ]),
    ],
    after: state({ seq: 62, lots: [a], spin: spun }),
  }
}

export const opsScenarios: OpsFixture[] = [
  spinCurrentFlips(),
  spinThenStale(),
  confirmSpin(),
  addLotWithAmount(),
  renameLot(),
  deleteLotWithQueueBids(),
  queueAddPlaceDelete(),
  createLotFromBid(),
  split(),
  merge(),
  lockWithOtherLocked(),
  addCostUnlocks(),
  clearAllAndUndo(),
  loadAppend(),
  timerAndEnd(),
  orderAndNames(),
  reset(),
]
