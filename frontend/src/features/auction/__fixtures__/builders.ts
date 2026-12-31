/**
 * Builders for auction states used by tests and the dev fake (M1 design §9.2). Shapes follow
 * the contract (§6.3); values are plain and deterministic.
 */
import type {
  AuctionMeta,
  AuctionState,
  Bid,
  Lot,
  LotHeader,
  Spin,
  Timer,
} from '@/shared/api/contract'
import { layoutSegments, stopPosOf } from '@/features/wheel/geometry'

export const T0 = '2026-11-21T19:00:00Z'
export const T0_MS = Date.parse(T0)

export function meta(overrides: Partial<AuctionMeta> = {}): AuctionMeta {
  return {
    id: 'auc-1',
    name: 'Friday games night',
    type: 'games',
    typeLabel: '',
    status: 'live',
    createdAt: T0,
    ...overrides,
  }
}

export function timer(overrides: Partial<Timer> = {}): Timer {
  return { state: 'stopped', remainingMs: 600_000, runMs: 0, ...overrides }
}

export function bid(id: string, amount: number, overrides: Partial<Bid> = {}): Bid {
  return {
    id,
    participantId: `p-${overrides.nickname ?? 'streamer'}`,
    nickname: 'streamer',
    amount,
    source: 'manual',
    createdAt: T0,
    placedBy: 'u-1',
    ...overrides,
  }
}

/**
 * A bid as a viewer without View amounts receives it (m4-design §6.3): no `amount`,
 * `originalAmount` or `currency`.
 */
export function masked(b: Bid): Bid {
  const { amount: _a, originalAmount: _o, currency: _c, ...rest } = b
  void _a
  void _o
  void _c
  return rest
}

/**
 * `s` as a viewer without View amounts receives it: every bid (lots and queue) masked; lot totals
 * and effective stay.
 */
export function maskedState(s: AuctionState): AuctionState {
  return {
    ...s,
    lots: s.lots.map((l) => ({ ...l, bids: l.bids.map(masked) })),
    pending: s.pending.map(masked),
  }
}

/** A lot whose total is the sum of its bids and effective = total unless given. */
export function lot(
  id: string,
  number: number,
  name: string,
  bids: Bid[] = [],
  overrides: Partial<LotHeader> = {},
): Lot {
  const total = bids.reduce((sum, b) => sum + (b.amount ?? 0), 0)
  return {
    id,
    number,
    name,
    type: 'games',
    links: [],
    pinned: false,
    total,
    effective: total,
    ...overrides,
    bids,
  }
}

export function header(l: Lot, overrides: Partial<LotHeader> = {}): LotHeader {
  const { bids: _bids, ...rest } = l
  void _bids
  return { ...rest, ...overrides }
}

export function state(overrides: Partial<AuctionState> = {}): AuctionState {
  return {
    seq: 1,
    auction: meta(),
    timer: timer(),
    lots: [],
    pending: [],
    limits: { maxBids: 10_000, maxLots: 2_000 },
    spin: null,
    game: null,
    seal: null,
    wheelOut: [],
    ...overrides,
  }
}

/** A board with a few lots and queue bids, for component tests and the dev fake. */
export function sampleState(): AuctionState {
  const viewer = (id: string, nick: string, amount: number, message: string) =>
    bid(id, amount, {
      nickname: nick,
      participantId: `p-${nick}`,
      message,
      fromQueue: true,
      source: 'manual',
      placedBy: 'u-1',
    })
  return state({
    seq: 12,
    timer: timer({ state: 'running', endsAtMs: T0_MS + 767_000, runningSinceMs: T0_MS, runMs: 0 }),
    lots: [
      lot('lot-1', 1, 'Elden Ring', [
        viewer('b-1', 'viewer_one', 4200, 'elden ring pls'),
        viewer('b-2', 'night_owl_ru', 2500, 'elden'),
        bid('b-3', 300),
      ]),
      lot('lot-2', 2, 'Hades II', [viewer('b-4', 'kira_m', 6420, 'hades 2!!')], { pinned: true }),
      lot('lot-3', 3, 'Frieren', [viewer('b-5', 'senpai_404', 5200, 'frieren')], {
        type: 'anime',
      }),
      lot('lot-4', 4, 'Dune: Part Two', [bid('b-6', 4380)], { type: 'movies' }),
    ],
    pending: [
      viewer('q-1', 'night_owl_ru', 1500, 'Elden Ring'),
      viewer('q-2', 'kira_m', 600, '30 Hades II, 70 #3'),
      viewer('q-3', 'pixel_pete', 300, 'some indie horror idk, signalis?'),
    ],
  })
}

/**
 * A spin over the given lots (auction wheel) as the server would send it: segments and stop
 * position from the same layout rules (m2-design §2.3). `ticket` picks the winner.
 */
export function spin(
  lots: readonly Pick<Lot, 'id' | 'name' | 'effective'>[],
  ticket: number,
  overrides: Partial<Spin> = {},
): Spin {
  const slots = lots
    .filter((l) => l.effective > 0)
    // Auction slots carry no names (clients read the lot's); own-list slots (id "") do.
    .map((l) =>
      l.id ? { key: l.id, weight: l.effective } : { key: '', name: l.name, weight: l.effective },
    )
  const weights = slots.map((s) => s.weight)
  const dividing = overrides.dividing ?? 1
  const segments = layoutSegments(weights, dividing)
  let start = 0
  let winnerIndex = 0
  for (let i = 0; i < weights.length; i++) {
    const w = weights[i] ?? 0
    if (ticket < start + w) {
      winnerIndex = i
      break
    }
    start += w
  }
  const winnerWeight = weights[winnerIndex] ?? 0
  return {
    id: `spin-${ticket}`,
    seq: 1,
    slots,
    segments,
    total: weights.reduce((a, b) => a + b, 0),
    stopPos: stopPosOf(weights, segments, dividing, ticket),
    winnerIndex,
    atOrBelow: weights.filter((w) => w <= winnerWeight).reduce((a, b) => a + b, 0),
    prevStopPos: 0,
    prevTotal: 0,
    startAtMs: T0_MS + 500,
    durationMs: 12_000,
    dividing,
    current: true,
    ...overrides,
  }
}
