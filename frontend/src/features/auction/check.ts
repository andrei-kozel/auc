/**
 * Reading a queued bid's AI check (M6-07, m6-design §3, §8). Pure: what a result means for the
 * person looking at the queue. Placing and refunding stay the queue's own commands.
 */
import type { Bid, BidCheck, CheckItem } from '@/shared/api/contract'

export type QueueFilter = 'all' | 'review' | 'rejected'

/** The score that counts: a person's replaces the AI's. Undefined = none. */
export function checkScore(check: BidCheck): number | undefined {
  return check.override || check.score || undefined
}

/** AI suggests a refund, and nobody has put their own score in its place. */
export function isRejected(check: BidCheck | undefined): boolean {
  return check?.state === 'done' && check.route === 'rejected' && !check.override
}

/**
 * A person has to decide: AI was not sure, or gave no result (an unchecked bid waits like one
 * for review). A person's score is that decision.
 */
export function needsReview(check: BidCheck | undefined): boolean {
  if (!check) return false
  if (check.state === 'unavailable') return true
  return check.state === 'done' && check.route === 'review' && !check.override
}

export function matchesFilter(bid: Bid, filter: QueueFilter): boolean {
  if (filter === 'review') return needsReview(bid.check)
  if (filter === 'rejected') return isRejected(bid.check)
  return true
}

/** The titles to pick from, without the one already taken. */
export function otherTitles(check: BidCheck): CheckItem[] {
  return (check.candidates ?? []).filter((item) => item.id !== check.item?.id)
}
