/** The event log over HTTP (M4-04, m4-design §7.1). */
import { api } from '@/shared/api/http'
import type { EventLog } from '@/shared/api/generated/dto'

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
