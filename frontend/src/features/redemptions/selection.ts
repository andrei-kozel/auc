import type { Redemption, RedemptionActionKind } from '@/shared/api/contract'

/**
 * Whether Accept or Refund can still change a row: it went to an auction, is open on Twitch and
 * nothing is in progress. The same rule as the server's (m3-design §6.6), which has the last word:
 * accepting a bid of the live auction is refused there.
 */
export function isOpen(row: Redemption): boolean {
  return row.state === 'delivered' && row.status === 'unfulfilled' && !row.wanted
}

/** What the confirm dialog asks about, frozen when it opens (review M3). */
export interface RedemptionQuestion {
  action: RedemptionActionKind
  /** The rows the action is sent for. */
  rows: readonly Redemption[]
  /** Selected as well, but settled or in progress already: they are left alone. */
  left: number
}

export const totalOf = (rows: readonly Redemption[]) =>
  rows.reduce((sum, row) => sum + row.amount, 0)
