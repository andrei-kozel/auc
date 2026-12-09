import {
  CodeBadRequest,
  CodeConflict,
  CodeForbidden,
  CodeInternal,
  CodeNotFound,
  CodeRateLimited,
  CodeUnauthorized,
  CodeUnavailable,
  type ErrorBody,
} from './generated/dto'

/** Code used when the request never got an HTTP response (offline, DNS, CORS, reset). */
export const CodeNetwork = 'network'

/** Optional fields of an `ErrorBody` (M1 §5): kept on the `ApiError`. */
export interface ApiErrorDetails {
  /** conflict: the current seq (or settings version). */
  seq?: number
  /** dependents: the seqs that block an undo. */
  seqs?: number[]
  /** live_auction_exists: the live auction. */
  auctionId?: string
  /** limit: which limit ("bids", "lots", "saves"). */
  limit?: string
  /** queue_not_empty: how many bids are still waiting. */
  count?: number
  /** unsettled_redemptions: `count` split into ended auctions, the live auction, in progress. */
  ended?: number
  live?: number
  inProgress?: number
}

/**
 * A failed API call. `code` is the backend's stable error code (see generated/dto `Code*`),
 * or one derived from the status when the body is not an `ErrorBody`, or `network`.
 */
export class ApiError extends Error {
  override readonly name = 'ApiError'
  readonly seq?: number
  readonly seqs?: number[]
  readonly auctionId?: string
  readonly limit?: string
  readonly count?: number
  readonly ended?: number
  readonly live?: number
  readonly inProgress?: number

  constructor(
    /** HTTP status; 0 when there was no response. */
    readonly status: number,
    readonly code: string,
    message: string,
    /** Seconds to wait before retrying (from `Retry-After`), when the server sent one. */
    readonly retryAfter?: number,
    details: ApiErrorDetails = {},
  ) {
    super(message)
    if (details.seq !== undefined) this.seq = details.seq
    if (details.seqs !== undefined) this.seqs = details.seqs
    if (details.auctionId !== undefined) this.auctionId = details.auctionId
    if (details.limit !== undefined) this.limit = details.limit
    if (details.count !== undefined) this.count = details.count
    if (details.ended !== undefined) this.ended = details.ended
    if (details.live !== undefined) this.live = details.live
    if (details.inProgress !== undefined) this.inProgress = details.inProgress
  }
}

export function isApiError(error: unknown, code?: string): error is ApiError {
  return error instanceof ApiError && (code === undefined || error.code === code)
}

/** Not logged in (or no longer): the API answered 401, whatever the body says. */
export function isUnauthorized(error: unknown): error is ApiError {
  return isApiError(error) && error.status === 401
}

export interface RequestOptions {
  signal?: AbortSignal
  headers?: Record<string, string>
}

type Method = 'GET' | 'POST' | 'PUT' | 'PATCH' | 'DELETE'

const statusCodes: Record<number, string> = {
  400: CodeBadRequest,
  401: CodeUnauthorized,
  403: CodeForbidden,
  404: CodeNotFound,
  409: CodeConflict,
  429: CodeRateLimited,
  503: CodeUnavailable,
}

/**
 * Parses `Retry-After` (delta seconds or an HTTP date) into whole seconds. Only a finite wait
 * of at least one second counts; `0`, a date in the past and absurd values give `undefined`.
 */
export function parseRetryAfter(header: string | null, now = Date.now()): number | undefined {
  if (header === null || header.trim() === '') return undefined
  const trimmed = header.trim()
  let seconds: number
  if (/^\d+$/.test(trimmed)) {
    seconds = Number(trimmed)
  } else {
    const date = Date.parse(trimmed)
    if (Number.isNaN(date)) return undefined
    seconds = Math.ceil((date - now) / 1000)
  }
  return Number.isFinite(seconds) && seconds > 0 ? seconds : undefined
}

type ErrorBodyWithDetails = ErrorBody & { [K in keyof ApiErrorDetails]?: unknown }

function isErrorBody(value: unknown): value is ErrorBodyWithDetails {
  return (
    typeof value === 'object' &&
    value !== null &&
    typeof (value as ErrorBody).code === 'string' &&
    (value as ErrorBody).code !== ''
  )
}

function detailsOf(body: ErrorBodyWithDetails): ApiErrorDetails {
  const details: ApiErrorDetails = {}
  if (typeof body.seq === 'number') details.seq = body.seq
  if (Array.isArray(body.seqs)) details.seqs = body.seqs.filter((s) => typeof s === 'number')
  if (typeof body.auctionId === 'string' && body.auctionId) details.auctionId = body.auctionId
  if (typeof body.limit === 'string' && body.limit) details.limit = body.limit
  if (typeof body.count === 'number') details.count = body.count
  if (typeof body.ended === 'number') details.ended = body.ended
  if (typeof body.live === 'number') details.live = body.live
  if (typeof body.inProgress === 'number') details.inProgress = body.inProgress
  return details
}

const isAbortError = (error: unknown) =>
  error instanceof DOMException && error.name === 'AbortError'

const isTimeoutError = (error: unknown) =>
  error instanceof DOMException && error.name === 'TimeoutError'

/**
 * What a failed `fetch()` or body read rejects with: aborts pass through untouched (including a
 * caller's `abort(reason)` with a custom reason), anything else is a network failure. A
 * `TimeoutError` (e.g. `AbortSignal.timeout()`) counts as a network failure.
 */
export function transportError(error: unknown, signal: AbortSignal | undefined): unknown {
  if (isAbortError(error)) return error
  if (signal?.aborted && !isTimeoutError(signal.reason)) return error
  return new ApiError(0, CodeNetwork, error instanceof Error ? error.message : String(error))
}

/** The response body as text, with the same abort / network handling as `fetch()` itself. */
async function readText(response: Response, signal: AbortSignal | undefined): Promise<string> {
  try {
    return await response.text()
  } catch (error) {
    throw transportError(error, signal)
  }
}

/** Lenient: an error body that cannot be read or parsed just yields a status-derived code. */
export async function toApiError(
  response: Response,
  signal: AbortSignal | undefined,
): Promise<ApiError> {
  let text = ''
  try {
    text = await response.text()
  } catch (error) {
    // The status already says what went wrong; only an abort beats it.
    if (transportError(error, signal) === error) throw error
  }
  let body: unknown
  try {
    body = text === '' ? undefined : (JSON.parse(text) as unknown)
  } catch {
    body = undefined
  }
  const retryAfter = parseRetryAfter(response.headers.get('Retry-After'))
  if (isErrorBody(body)) {
    return new ApiError(
      response.status,
      body.code,
      body.message || body.code,
      retryAfter,
      detailsOf(body),
    )
  }
  const code =
    statusCodes[response.status] ?? (response.status >= 500 ? CodeInternal : CodeBadRequest)
  return new ApiError(response.status, code, `HTTP ${response.status}`, retryAfter)
}

/**
 * A request still unanswered after this long fails as a network error (ms), so nothing waits
 * forever on a connection that went silent. Replaced in tests.
 */
export const requestTimeout = { ms: 30_000 }

/**
 * Sends a same-origin JSON request. Bodies are JSON with `Content-Type: application/json`
 * (the backend's CSRF check requires it on state-changing requests). Resolves with the parsed
 * JSON, or `undefined` for 204 / empty bodies; rejects with `ApiError` (a 2xx body that is not
 * JSON is `internal`). Aborts reject with the original `AbortError` or abort reason.
 */
export async function request<T>(
  method: Method,
  path: string,
  body?: unknown,
  options: RequestOptions = {},
): Promise<T> {
  // The caller's signal (if any) and the default timeout, as one signal.
  const controller = new AbortController()
  const signal = controller.signal
  const timer = setTimeout(
    () => controller.abort(new DOMException('The request timed out.', 'TimeoutError')),
    requestTimeout.ms,
  )
  const forwardAbort = () => controller.abort(options.signal?.reason)
  if (options.signal?.aborted) forwardAbort()
  else options.signal?.addEventListener('abort', forwardAbort, { once: true })

  const headers: Record<string, string> = { Accept: 'application/json', ...options.headers }
  const init: RequestInit = { method, credentials: 'same-origin', headers, signal }
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    init.body = JSON.stringify(body)
  }

  try {
    let response: Response
    try {
      response = await fetch(path, init)
    } catch (error) {
      throw transportError(error, signal)
    }

    if (!response.ok) throw await toApiError(response, signal)
    if (response.status === 204) return undefined as T
    const text = await readText(response, signal)
    if (text === '') return undefined as T
    try {
      return JSON.parse(text) as T
    } catch {
      throw new ApiError(
        response.status,
        CodeInternal,
        `HTTP ${response.status}: invalid JSON body`,
      )
    }
  } finally {
    clearTimeout(timer)
    options.signal?.removeEventListener('abort', forwardAbort)
  }
}

export const api = {
  get: <T>(path: string, options?: RequestOptions) => request<T>('GET', path, undefined, options),
  /** POST with a JSON body; `{}` by default, because the backend requires a JSON body. */
  post: <T>(path: string, body: unknown = {}, options?: RequestOptions) =>
    request<T>('POST', path, body, options),
  put: <T>(path: string, body: unknown = {}, options?: RequestOptions) =>
    request<T>('PUT', path, body, options),
  patch: <T>(path: string, body: unknown = {}, options?: RequestOptions) =>
    request<T>('PATCH', path, body, options),
  delete: <T>(path: string, body: unknown = {}, options?: RequestOptions) =>
    request<T>('DELETE', path, body, options),
}
