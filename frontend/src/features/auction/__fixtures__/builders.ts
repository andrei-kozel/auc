/**
 * Builders for auction states used by tests and the dev fake (M1 design §9.2). Shapes follow
 * the contract (§6.3); values are plain and deterministic.
 */
import type { AuctionMeta, AuctionState, Bid, Lot, LotHeader, Timer } from '@/shared/api/contract'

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
