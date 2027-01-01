/** Plain-language texts for redemption rows (m3-design §6.6, §7.2); codes are never shown raw. */
import type { Redemption, RedemptionSkip } from '@/shared/api/contract'
import { CodeConflict } from '@/shared/api/generated/dto'
import { ApiError } from '@/shared/api/http'
import { commandErrorMessage } from '@/features/auction/commandErrors'

type Translate = (key: string, named?: Record<string, unknown>, plural?: number) => string

const states = new Set(['pending', 'delivered', 'dropped'])
const reasons = new Set(['no_auction', 'cap', 'canceled', 'rejected'])
const statuses = new Set(['unfulfilled', 'fulfilled', 'canceled', 'unknown'])
const wanted = new Set(['fulfilled', 'canceled'])
const statusErrors = new Set([
  'reward_deleted',
  'not_manageable',
  'needs_reauth',
  'still_counted',
  'rejected_by_twitch',
  'unchanged_on_twitch',
  'not_found_on_twitch',
])
// `not_sent` is the client's own: an accept that stopped part way (review M23).
const skipReasons = new Set([
  'not_found',
  'settled',
  'in_progress',
  'live_auction',
  'failed',
  'not_sent',
])

/** Where the redemption went: "In the auction", "Refunded at once — no live auction". */
export function stateText(row: Redemption, t: Translate): string {
  const state = t(`redemptions.state.${states.has(row.state) ? row.state : 'pending'}`)
  if (row.state !== 'dropped' || !row.reason || !reasons.has(row.reason)) return state
  return t('redemptions.stateReason', { state, reason: t(`redemptions.reason.${row.reason}`) })
}

/** Why the redemption is in no auction, for the table's Auction column. None for the usual case. */
export function notReachedText(row: Redemption, t: Translate): string | undefined {
  if (row.state === 'delivered') return undefined
  if (row.state !== 'dropped') return t('redemptions.state.pending')
  return row.reason && reasons.has(row.reason)
    ? t(`redemptions.reason.${row.reason}`)
    : t('redemptions.notReached')
}

/** Its status on Twitch (or the change in progress) and a problem, if any. */
export function twitchText(row: Redemption, t: Translate): { status: string; error?: string } {
  const status =
    row.wanted && wanted.has(row.wanted)
      ? t(`redemptions.wanted.${row.wanted}`)
      : t(`redemptions.status.${statuses.has(row.status) ? row.status : 'unknown'}`)
  if (!row.statusError) return { status }
  let error: string
  if (row.statusError === 'settled_on_twitch')
    error =
      row.status === 'fulfilled'
        ? t('redemptions.statusError.settledAccepted')
        : row.status === 'canceled'
          ? t('redemptions.statusError.settledRefunded')
          : t('redemptions.statusError.settled_on_twitch')
  else if (statusErrors.has(row.statusError))
    error = t(`redemptions.statusError.${row.statusError}`)
  else error = t('redemptions.statusError.unknown')
  return { status, error }
}

/** "2 already settled.", "1 in the live auction: refund it on the board; …" per reason. */
export function skippedSummary(
  skipped: readonly RedemptionSkip[],
  t: Translate,
  num: (value: number) => string,
): string[] {
  const counts = new Map<string, number>()
  for (const skip of skipped) {
    const reason = skipReasons.has(skip.reason) ? skip.reason : 'other'
    counts.set(reason, (counts.get(reason) ?? 0) + 1)
  }
  return [...counts].map(([reason, n]) => t(`redemptions.skipped.${reason}`, { n: num(n) }, n))
}

/**
 * Why a refund of live bids stopped part way (`RedemptionActionResult.error`, an ErrorBody
 * code): the rows not refunded are skipped as `failed`. A conflict there is a lot whose total
 * would go below zero.
 */
export function actionErrorText(code: string, t: Translate): string {
  if (code === CodeConflict) return t('paidBids.negative')
  return commandErrorMessage(new ApiError(200, code, code), t)
}
