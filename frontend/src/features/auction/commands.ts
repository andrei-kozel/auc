/**
 * Sends auction commands over REST (M1 design §5, §7.2). Each call gets one `clientCmdId`
 * that is reused for every retry, so the server applies the command at most once.
 * No optimistic UI: the result is only used for errors and seqs; state changes arrive over
 * the WebSocket.
 */
import { api, isApiError, CodeNetwork } from '@/shared/api/http'
import { CodeUnavailable } from '@/shared/api/generated/dto'
import {
  CodeBusy,
  type CommandPayloads,
  type CommandRequest,
  type CommandResult,
  type CommandType,
} from '@/shared/api/contract'

export interface SendOptions {
  /** Refuse with `conflict` unless the auction is still at this seq. */
  expectSeq?: number
  signal?: AbortSignal
  /** Called before each retry (the server could not be reached or was busy). */
  onRetry?: (error: unknown, attempt: number) => void
}

/** The server or the network in front of it could not answer (worth retrying the same id). */
export function isUnreachable(error: unknown): boolean {
  if (!isApiError(error)) return false
  return error.code === CodeNetwork || error.status === 502 || error.status === 504
}

/** Waits between retries (ms); replaced in tests. */
export const retry = {
  delaysMs: [500, 1000, 2000],
  sleep: (ms: number, signal?: AbortSignal) =>
    new Promise<void>((resolve, reject) => {
      if (signal?.aborted) {
        reject(signal.reason)
        return
      }
      const onAbort = () => {
        clearTimeout(timer)
        reject(signal?.reason)
      }
      const timer = setTimeout(() => {
        signal?.removeEventListener('abort', onAbort)
        resolve()
      }, ms)
      signal?.addEventListener('abort', onAbort, { once: true })
    }),
}

export function newClientCmdId(): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function')
    return crypto.randomUUID()
  // Fallback for non-secure contexts (plain-http LAN testing): unique enough for idempotency.
  return `c${Date.now().toString(36)}${Math.random().toString(36).slice(2, 12)}`
}

function retriable(error: unknown): boolean {
  if (!isApiError(error)) return false
  if (isUnreachable(error)) return true
  return error.status === 503 && (error.code === CodeBusy || error.code === CodeUnavailable)
}

export function commandsPath(auctionId: string): string {
  return `/api/v1/auctions/${encodeURIComponent(auctionId)}/commands`
}

/**
 * Runs `request` and retries it on network errors and 503 busy/unavailable up to three times
 * (0.5 / 1 / 2 s, or the server's Retry-After). The caller keeps the request idempotent (the
 * same `clientCmdId` / `clientSpinId` in every attempt). Rejects with the last error.
 */
export async function withRetries<T>(
  request: () => Promise<T>,
  options: Pick<SendOptions, 'signal' | 'onRetry'> = {},
): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    try {
      return await request()
    } catch (error) {
      const delay = retry.delaysMs[attempt]
      if (delay === undefined || !retriable(error)) throw error
      options.onRetry?.(error, attempt + 1)
      const hinted =
        isApiError(error) && error.retryAfter !== undefined ? error.retryAfter * 1000 : 0
      await retry.sleep(Math.max(delay, hinted), options.signal)
    }
  }
}

/**
 * POSTs a command. Retries network errors and 503 busy/unavailable up to three times with the
 * same id (0.5 / 1 / 2 s, or the server's Retry-After). Rejects with `ApiError`.
 */
export async function sendCommand<T extends CommandType>(
  auctionId: string,
  type: T,
  payload: CommandPayloads[T],
  options: SendOptions = {},
): Promise<CommandResult> {
  const body: CommandRequest = { clientCmdId: newClientCmdId(), type, payload }
  if (options.expectSeq !== undefined) body.expectSeq = options.expectSeq
  return withRetries(
    () => api.post<CommandResult>(commandsPath(auctionId), body, { signal: options.signal }),
    options,
  )
}
