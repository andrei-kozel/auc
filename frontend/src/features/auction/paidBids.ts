/**
 * Channel-point ("paid") bids leaving the auction (M3-05, m3-design §2.2, §8). Every removal
 * command computes its affected paid set here from the client's state, so the shared
 * PaidBidsDialog can ask "Refund points" or "Remove without refund" before sending `paidBids`.
 * The server computes the same set again and answers `paid_choice_required` if it differs.
 */
import type { Bid, Lot } from '@/shared/api/contract'
import type { LiveAuction } from './ops'

/** Paid = not entered by hand (m3-design §2.1: `Source != manual`). */
export function isPaid(bid: Pick<Bid, 'source'>): boolean {
  return bid.source !== 'manual'
}

/**
 * Whether the source can give points back (`Refundable`, §2.2): channel points yes; money
 * donations (later) no, so they are only ever removed.
 */
export function isRefundable(source: string): boolean {
  return source === 'twitch'
}

/**
 * The redemption a paid record belongs to: the inbox id the server sends as `redemptionId` (also
 * on every split part). Older states without it fall back to the split group, then the bid id.
 */
export function redemptionKey(bid: Bid): string {
  return bid.redemptionId ?? bid.splitGroupId ?? bid.id
}

/** Which removal command, and what it removes (§2.2 "Affected paid set"). */
export type RemovalTarget =
  | { kind: 'queueBid'; bidId: string }
  | { kind: 'lotBid'; lotId: string; bidId: string }
  | { kind: 'lot'; lotId: string }
  | { kind: 'clear' }
  | { kind: 'replace' }

export type RemovalKind = RemovalTarget['kind']

/** One redemption (all its records) that leaves the auction. */
export interface PaidRedemption {
  key: string
  nickname: string
  /**
   * Σ of its records: what the viewer paid. Undefined when a record came without an amount (a
   * board viewer without View amounts, m4-design §6.3).
   */
  points: number | undefined
  /** Records: 1, or the number of parts of a split bid. */
  parts: number
  refundable: boolean
}

export interface PaidSummary {
  redemptions: PaidRedemption[]
  /** Redemptions affected (what the server's `count` counts). */
  count: number
  /** Σ of the redemptions' points; undefined when any of them is unknown. */
  points: number | undefined
  /**
   * The command does more than remove these paid bids (it deletes a lot or replaces the table,
   * with any manual bids in it), and none of it can be undone (dialog copy; review L3).
   */
  wholeAction: boolean
  /** At least one redemption can be refunded (else only "Remove" is offered). */
  anyRefundable: boolean
}

/** Σ of `values`, or undefined when any is unknown (never a partial sum or 0). */
function sumKnown(values: readonly (number | undefined)[]): number | undefined {
  let sum = 0
  for (const value of values) {
    if (value === undefined) return undefined
    sum += value
  }
  return sum
}

const noSummary: PaidSummary = {
  redemptions: [],
  count: 0,
  points: 0,
  wholeAction: false,
  anyRefundable: false,
}

function lotsOf(live: LiveAuction): Lot[] {
  const lots: Lot[] = []
  for (const id of live.lotOrder) {
    const lot = live.lots[id]
    if (lot) lots.push(lot)
  }
  return lots
}

/** Every paid record in the auction (lots and queue) by redemption. */
function paidIndex(live: LiveAuction): Map<string, Bid[]> {
  const index = new Map<string, Bid[]>()
  const add = (bid: Bid) => {
    if (!isPaid(bid)) return
    const key = redemptionKey(bid)
    const records = index.get(key)
    if (records) records.push(bid)
    else index.set(key, [bid])
  }
  for (const lot of lotsOf(live)) lot.bids.forEach(add)
  live.pending.forEach(add)
  return index
}

/**
 * The paid set a removal would take out of the auction, each record widened to its whole
 * redemption (all parts of a split bid, in any lot), in table order.
 */
export function affectedPaid(
  live: LiveAuction | null | undefined,
  target: RemovalTarget,
): PaidSummary {
  if (!live) return noSummary
  const seeds: Bid[] = []
  // Deleting a lot or replacing the table always takes more than the paid bids with it.
  const wholeAction = target.kind === 'lot' || target.kind === 'clear' || target.kind === 'replace'
  switch (target.kind) {
    case 'queueBid': {
      const bid = live.pending.find((b) => b.id === target.bidId)
      if (bid) seeds.push(bid)
      break
    }
    case 'lotBid': {
      const bid = live.lots[target.lotId]?.bids.find((b) => b.id === target.bidId)
      if (bid) seeds.push(bid)
      break
    }
    case 'lot': {
      const lot = live.lots[target.lotId]
      for (const bid of lot?.bids ?? []) if (isPaid(bid)) seeds.push(bid)
      break
    }
    case 'clear':
    case 'replace':
      // Every lot goes; the queue is not touched.
      for (const lot of lotsOf(live)) for (const bid of lot.bids) if (isPaid(bid)) seeds.push(bid)
      break
  }
  const paidSeeds = seeds.filter(isPaid)
  if (paidSeeds.length === 0) return { ...noSummary, wholeAction }

  const index = paidIndex(live)
  const seen = new Set<string>()
  const redemptions: PaidRedemption[] = []
  for (const seed of paidSeeds) {
    const key = redemptionKey(seed)
    if (seen.has(key)) continue
    seen.add(key)
    const records = index.get(key) ?? [seed]
    redemptions.push({
      key,
      nickname: seed.nickname,
      points: sumKnown(records.map((b) => b.amount)),
      parts: records.length,
      refundable: isRefundable(seed.source),
    })
  }
  return {
    redemptions,
    count: redemptions.length,
    points: sumKnown(redemptions.map((r) => r.points)),
    wholeAction,
    anyRefundable: redemptions.some((r) => r.refundable),
  }
}

const paidCounts = new WeakMap<Lot, number>()

/** Paid records in a lot (cached per lot object; lots are immutable). */
export function paidCountOf(lot: Lot): number {
  let count = paidCounts.get(lot)
  if (count === undefined) {
    count = lot.bids.reduce((n, bid) => n + (isPaid(bid) ? 1 : 0), 0)
    paidCounts.set(lot, count)
  }
  return count
}
