/** The event log and the rollback preview over HTTP (M4-04, M4-06, m4-design §7.1). */
import { api } from '@/shared/api/http'
import type { EventLog, LogEntry, LogLot, RollbackPreview } from '@/shared/api/generated/dto'

/** What `rollback{toSeq}` would do now; send its `seenSeq` with the rollback. */
export function fetchRollbackPreview(auctionId: string, toSeq: number): Promise<RollbackPreview> {
  return api.get<RollbackPreview>(
    `/api/v1/auctions/${encodeURIComponent(auctionId)}/rollback-preview?toSeq=${toSeq}`,
  )
}

/** One page request: `before` pages back from `nextBefore`; no categories means all. */
export interface LogQuery {
  before?: number
  limit?: number
  /** `streamer:<id>`, `moderator:<id>`, `integration` or `system`; absent for everyone. */
  actor?: string
  categories?: string[]
}

export function fetchLog(auctionId: string, query: LogQuery = {}): Promise<EventLog> {
  const params = new URLSearchParams()
  if (query.before) params.set('before', String(query.before))
  if (query.limit) params.set('limit', String(query.limit))
  if (query.actor) params.set('actor', query.actor)
  if (query.categories?.length) params.set('categories', query.categories.join(','))
  const qs = params.toString()
  return api.get<EventLog>(
    `/api/v1/auctions/${encodeURIComponent(auctionId)}/events${qs ? `?${qs}` : ''}`,
  )
}

/** Log entries found by seq, with the names they need. */
export interface FoundEntries {
  entries: LogEntry[]
  people: Record<string, string>
  lots: Record<string, LogLot>
}

/** Pages searched at most by `fetchEntries` (the undo tail is ~1,000 events: 20 pages). */
const maxSearchPages = 25

/**
 * Finds the entries `seqs` in the unfiltered log, newest first from just above the newest of
 * them (M4-05: the dependents of an undo, which a filtered or partly loaded list may not hold).
 * Seqs it cannot find are left out.
 */
export async function fetchEntries(auctionId: string, seqs: number[]): Promise<FoundEntries> {
  const want = new Set(seqs)
  const out: FoundEntries = { entries: [], people: {}, lots: {} }
  if (want.size === 0) return out
  const oldest = Math.min(...want)
  let before: number | undefined = Math.max(...want) + 1
  for (let i = 0; i < maxSearchPages && before !== undefined && want.size > 0; i++) {
    const page = await fetchLog(auctionId, { before, limit: 50 })
    Object.assign(out.people, page.people)
    Object.assign(out.lots, page.lots)
    for (const it of page.items) {
      if (want.delete(it.seq)) out.entries.push(it)
    }
    const last = page.items[page.items.length - 1]?.seq
    if (last === undefined || last <= oldest) break
    before = page.nextBefore
  }
  return out
}

/**
 * Finds every entry of command `cmdSeq` in the unfiltered log (M4-05: a category/actor filter
 * or page boundary can split a multi-event command such as `lot.add` with amount or
 * `queue.createLot`). Every command's events are consecutive starting at `cmdSeq`.
 */
export async function fetchCommandGroup(
  auctionId: string,
  cmdSeq: number,
  maxSeq: number,
): Promise<LogEntry[]> {
  const found = new Map<number, LogEntry>()
  // Start above maxSeq so later siblings hidden by a filter are included too.
  let before: number | undefined = Math.max(maxSeq, cmdSeq) + 25
  for (let i = 0; i < maxSearchPages && before !== undefined; i++) {
    const page = await fetchLog(auctionId, { before, limit: 50 })
    for (const it of page.items) {
      if (it.cmdSeq === cmdSeq) found.set(it.seq, it)
    }
    const last = page.items[page.items.length - 1]?.seq
    if (last === undefined || last <= cmdSeq) break
    before = page.nextBefore
  }
  return [...found.values()]
}
