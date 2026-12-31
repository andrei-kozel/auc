/**
 * The admin API client (docs/architecture/m5-design.md §7.3). Same-origin JSON on the admin
 * host only; it shares nothing with the app's client but the generated DTOs.
 */

export const base = '/admin/api'

/** The backend's code for a destructive action with a session older than 10 minutes. */
export const CodeReauthRequired = 'reauth_required'

/** Destructive actions need a login at most this old (seconds); the server checks 600. */
export const freshForS = 540

export class AdminApiError extends Error {
  override readonly name = 'AdminApiError'
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message)
  }
}

export function isAdminApiError(error: unknown, code?: string): error is AdminApiError {
  return error instanceof AdminApiError && (code === undefined || error.code === code)
}

/** The login URL that brings the admin back to `returnTo` (a path of the admin SPA). */
export function loginUrl(returnTo: string): string {
  const path = returnTo.startsWith('/') && !returnTo.startsWith('//') ? returnTo : '/'
  return `${base}/auth/login?returnTo=${encodeURIComponent(path)}`
}

/** Where the browser goes for a re-login; replaced in tests. */
export const navigation = {
  assign: (url: string) => window.location.assign(url),
  current: () => window.location.pathname + window.location.search,
}

/** Sends the admin through the login and back to the current page. */
export function relogin(): void {
  navigation.assign(loginUrl(navigation.current()))
}

async function errorOf(response: Response): Promise<AdminApiError> {
  let code = `http_${response.status}`
  let message = `HTTP ${response.status}`
  try {
    const body = (await response.json()) as { code?: unknown; message?: unknown }
    if (typeof body.code === 'string' && body.code) code = body.code
    if (typeof body.message === 'string' && body.message) message = body.message
  } catch {
    // not JSON: the status says enough
  }
  return new AdminApiError(response.status, code, message)
}

async function send(method: string, path: string, body?: unknown): Promise<Response> {
  const headers: Record<string, string> = { Accept: 'application/json' }
  const init: RequestInit = { method, credentials: 'same-origin', headers }
  if (body !== undefined) {
    headers['Content-Type'] = 'application/json'
    init.body = JSON.stringify(body)
  }
  let response: Response
  try {
    response = await fetch(base + path, init)
  } catch (error) {
    throw new AdminApiError(0, 'network', error instanceof Error ? error.message : String(error))
  }
  if (!response.ok) {
    const error = await errorOf(response)
    // A destructive action with a stale login: log in again and come back here.
    if (error.code === CodeReauthRequired) relogin()
    throw error
  }
  return response
}

/** A JSON request; 202 and 204 resolve with `undefined`. */
export async function request<T>(method: string, path: string, body?: unknown): Promise<T> {
  const response = await send(method, path, body)
  if (response.status === 202 || response.status === 204) return undefined as T
  const text = await response.text()
  return (text === '' ? undefined : JSON.parse(text)) as T
}

export const adminApi = {
  get: <T>(path: string) => request<T>('GET', path),
  post: <T>(path: string, body: unknown = {}) => request<T>('POST', path, body),
  put: <T>(path: string, body: unknown) => request<T>('PUT', path, body),
  /** Downloads a GET response as a file (the access export). */
  async download(path: string, filename: string): Promise<void> {
    const response = await send('GET', path)
    const url = URL.createObjectURL(await response.blob())
    const a = document.createElement('a')
    a.href = url
    a.download = filename
    a.click()
    URL.revokeObjectURL(url)
  },
}

/** A query string from the set values (empty ones left out). */
export function query(params: Record<string, string | undefined>): string {
  const q = new URLSearchParams()
  for (const [k, v] of Object.entries(params)) if (v) q.set(k, v)
  const s = q.toString()
  return s ? `?${s}` : ''
}
