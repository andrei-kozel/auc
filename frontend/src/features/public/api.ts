/**
 * Public pages' API (m5-design §3.1, §9.2). Anonymous, cookie-free (`credentials: 'omit'`) and
 * cacheable at Cloudflare, so every URL is built by `publicUrl()` in the canonical form the
 * server insists on: only the listed parameters, in the listed order, no empty values (anything
 * else is a 400). Public views never call `/api/v1` and never open the WebSocket (PD5-4).
 */
import { ApiError, toApiError, transportError } from '@/shared/api/http'
import { CodeInternal } from '@/shared/api/generated/dto'
import type {
  PublicAuctionDetail,
  PublicAuctionList,
  PublicClientConfig,
  PublicParticipantList,
  PublicPopularLots,
  PublicStreamer,
} from '@/shared/api/generated/dto'

const base = '/api/public'

/** Query parameters per endpoint, in canonical order (m5-design §3.1). */
const canonical = {
  auctions: ['type', 'from', 'to', 'nickname', 'cursor'],
  participants: ['type'],
  lots: ['type'],
} as const

export interface AuctionFilters {
  /** `auctions.type`: a built-in type or `custom:<id>`. */
  type?: string
  /** First day, `YYYY-MM-DD` (UTC day boundaries). */
  from?: string
  /** Last day, inclusive, `YYYY-MM-DD`. */
  to?: string
  /** Exact, case-insensitive; sent as typed (1–64 characters). */
  nickname?: string
  cursor?: string
}

type QueryValues = Partial<Record<string, string | undefined>>

/**
 * The canonical URL of a public endpoint: `/api/public/s/{handle}{path}` with `names` taken
 * from `values` in that order, skipping empty ones. `encodeURIComponent` (spaces as `%20`) so
 * one query has exactly one spelling, which keeps Cloudflare's cache key stable.
 */
export function publicUrl(
  handle: string,
  path = '',
  names: readonly string[] = [],
  values: QueryValues = {},
): string {
  const pairs = names.flatMap((name) => {
    const value = values[name]
    return value === undefined || value === '' ? [] : [`${name}=${encodeURIComponent(value)}`]
  })
  const url = `${base}/s/${encodeURIComponent(handle)}${path}`
  return pairs.length ? `${url}?${pairs.join('&')}` : url
}

export interface PublicResponse<T> {
  /** Null on 304 Not Modified. */
  data: T | null
  etag: string | null
  /** Seconds the response sat in Cloudflare's cache (`Age`), 0 when absent. */
  ageSeconds: number
}

/** A request still unanswered after this long fails as a network error (ms). */
export const publicTimeout = { ms: 15_000 }

/**
 * GET without cookies. Rejects with `ApiError` (`network` without a response); an abort by the
 * caller rejects with the abort error.
 */
export async function publicFetch<T>(
  url: string,
  options: { signal?: AbortSignal; etag?: string | null } = {},
): Promise<PublicResponse<T>> {
  const controller = new AbortController()
  const timer = setTimeout(
    () => controller.abort(new DOMException('The request timed out.', 'TimeoutError')),
    publicTimeout.ms,
  )
  const forward = () => controller.abort(options.signal?.reason)
  if (options.signal?.aborted) forward()
  else options.signal?.addEventListener('abort', forward, { once: true })
  const headers: Record<string, string> = { Accept: 'application/json' }
  if (options.etag) headers['If-None-Match'] = options.etag
  try {
    let response: Response
    try {
      response = await fetch(url, {
        method: 'GET',
        credentials: 'omit',
        headers,
        signal: controller.signal,
      })
    } catch (error) {
      throw transportError(error, controller.signal)
    }
    const etag = response.headers.get('ETag')
    const age = Number(response.headers.get('Age') ?? '0')
    const ageSeconds = Number.isFinite(age) && age > 0 ? age : 0
    if (response.status === 304)
      return { data: null, etag: etag ?? options.etag ?? null, ageSeconds }
    if (!response.ok) throw await toApiError(response, controller.signal)
    let text: string
    try {
      text = await response.text()
    } catch (error) {
      throw transportError(error, controller.signal)
    }
    try {
      return { data: JSON.parse(text) as T, etag, ageSeconds }
    } catch {
      throw new ApiError(response.status, CodeInternal, `HTTP ${response.status}: invalid JSON`)
    }
  } finally {
    clearTimeout(timer)
    options.signal?.removeEventListener('abort', forward)
  }
}

async function get<T>(url: string, signal?: AbortSignal): Promise<T> {
  const { data } = await publicFetch<T>(url, { signal })
  if (data === null) throw new ApiError(304, CodeInternal, 'HTTP 304 without a validator')
  return data
}

export const publicApi = {
  streamer: (handle: string, signal?: AbortSignal) =>
    get<PublicStreamer>(publicUrl(handle), signal),
  auctions: (handle: string, filters: AuctionFilters = {}, signal?: AbortSignal) =>
    get<PublicAuctionList>(
      publicUrl(handle, '/auctions', canonical.auctions, { ...filters }),
      signal,
    ),
  auction: (handle: string, id: string, signal?: AbortSignal) =>
    get<PublicAuctionDetail>(publicUrl(handle, `/auctions/${encodeURIComponent(id)}`), signal),
  participants: (handle: string, type?: string, signal?: AbortSignal) =>
    get<PublicParticipantList>(
      publicUrl(handle, '/participants', canonical.participants, { type }),
      signal,
    ),
  lots: (handle: string, type: string, signal?: AbortSignal) =>
    get<PublicPopularLots>(publicUrl(handle, '/lots', canonical.lots, { type }), signal),
  /** Polled by `useLivePoll` with the previous `ETag`. */
  liveUrl: (handle: string) => publicUrl(handle, '/live'),
  config: (signal?: AbortSignal) => get<PublicClientConfig>(`${base}/config`, signal),
}
