import { api } from '@/shared/api/http'
import type {
  DashboardLots,
  DashboardSummary,
  DashboardViewers,
  DashboardWinners,
  ViewerProfile,
  ViewerSearch,
} from '@/shared/api/generated/dto'
import type { Bucket, DashboardFilter } from './range'

export type ViewerSort = 'amount' | 'bids' | 'auctions' | 'wins'
export type LotSort = 'auctions' | 'bidders' | 'amount' | 'wins'

/** `?a=1&b=2` from ordered pairs, leaving out empty values. */
function query(pairs: [string, string | undefined][]): string {
  const parts = pairs
    .filter((pair): pair is [string, string] => pair[1] !== undefined && pair[1] !== '')
    .map(([name, value]) => `${name}=${encodeURIComponent(value)}`)
  return parts.length ? `?${parts.join('&')}` : ''
}

const base = '/api/v1/dashboard'

/** `GET /api/v1/dashboard/*` (m5-design §5.3). `streamer` is set on a moderator's dashboard. */
export const dashboardApi = {
  summary: (f: DashboardFilter, bucket: Bucket, signal?: AbortSignal) =>
    api.get<DashboardSummary>(
      `${base}/summary${query([
        ['from', f.from],
        ['to', f.to],
        ['tz', f.tz],
        ['type', f.type],
        ['bucket', bucket],
        ['streamer', f.streamer],
      ])}`,
      { signal },
    ),
  viewers: (f: DashboardFilter, sort: ViewerSort, signal?: AbortSignal) =>
    api.get<DashboardViewers>(
      `${base}/viewers${query([
        ['from', f.from],
        ['to', f.to],
        ['type', f.type],
        ['sort', sort],
        ['streamer', f.streamer],
      ])}`,
      { signal },
    ),
  lots: (f: DashboardFilter, lotType: string, sort: LotSort, signal?: AbortSignal) =>
    api.get<DashboardLots>(
      `${base}/lots${query([
        ['from', f.from],
        ['to', f.to],
        ['lotType', lotType],
        ['sort', sort],
        ['streamer', f.streamer],
      ])}`,
      { signal },
    ),
  winners: (f: DashboardFilter, cursor?: string, signal?: AbortSignal) =>
    api.get<DashboardWinners>(
      `${base}/winners${query([
        ['from', f.from],
        ['to', f.to],
        ['type', f.type],
        ['cursor', cursor],
        ['streamer', f.streamer],
      ])}`,
      { signal },
    ),
  /** Streamer only: nickname prefix, any letter case. */
  search: (q: string, signal?: AbortSignal) =>
    api.get<ViewerSearch>(`${base}/viewers/search${query([['q', q]])}`, { signal }),
  /** Streamer only: all time, ended auctions only. */
  viewer: (participantId: string, cursor?: string, signal?: AbortSignal) =>
    api.get<ViewerProfile>(
      `${base}/viewers/${encodeURIComponent(participantId)}${query([['cursor', cursor]])}`,
      { signal },
    ),
}
