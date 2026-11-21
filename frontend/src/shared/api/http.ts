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
  }
}

export function isApiError(error: unknown, code?: string): error is ApiError {
  return error instanceof ApiError && (code === undefined || error.code === code)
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

/** Parses `Retry-After` (delta seconds or an HTTP date) into whole seconds. */
export function parseRetryAfter(header: string | null, now = Date.now()): number | undefined {
  if (header === null || header.trim() === '') return undefined
  const trimmed = header.trim()
  if (/^\d+$/.test(trimmed)) return Number(trimmed)
  const date = Date.parse(trimmed)
  if (Number.isNaN(date)) return undefined
  return Math.max(0, Math.ceil((date - now) / 1000))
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
  return details
}

async function readJson(response: Response): Promise<unknown> {
  const text = await response.text()
  if (text === '') return undefined
  try {
    return JSON.parse(text) as unknown
  } catch {
    return undefined
  }
}

async function toApiError(response: Response): Promise<ApiError> {
  const body = await readJson(response)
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
 * Sends a same-origin JSON request. Bodies are JSON with `Content-Type: application/json`
 * (the backend's CSRF check requires it on state-changing requests). Resolves with the parsed
 * JSON, or `undefined` for 204 / empty bodies; rejects with `ApiError`. Aborts reject with the
 * original `AbortError`.
 */
export async function request<T>(
  method: Method,
  path: string,
  body?: unknown,
  options: RequestOptions = {},
): Promise<T> {
  const headers: Record<string, string> = { Accept: 'application/json', ...options.headers }
  const init: RequestInit = { method, credentials: 'same-origin', headers, signal: options.signal }
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    init.body = JSON.stringify(body)
  }

  let response: Response
  try {
    response = await fetch(path, init)
  } catch (error) {
    if (error instanceof DOMException && error.name === 'AbortError') throw error
    throw new ApiError(0, CodeNetwork, error instanceof Error ? error.message : String(error))
  }

  if (!response.ok) throw await toApiError(response)
  if (response.status === 204) return undefined as T
  return (await readJson(response)) as T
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
