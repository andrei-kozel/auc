import { vi } from 'vitest'

export interface RecordedRequest {
  method: string
  url: string
  headers: Record<string, string>
  body: unknown
  credentials: RequestCredentials | undefined
}

export type Handler = (request: RecordedRequest) => Response | Promise<Response>

export function json(
  status: number,
  body?: unknown,
  headers: Record<string, string> = {},
): Response {
  return new Response(body === undefined ? null : JSON.stringify(body), {
    status,
    headers: { 'Content-Type': 'application/json', ...headers },
  })
}

export const noContent = () => new Response(null, { status: 204 })

/** Replaces global fetch with `handler`; returns the recorded requests. */
export function mockFetch(handler: Handler) {
  const requests: RecordedRequest[] = []
  const fn = vi.fn<typeof fetch>(async (input, init = {}) => {
    const headers = Object.fromEntries(new Headers(init.headers).entries())
    const request: RecordedRequest = {
      method: init.method ?? 'GET',
      url: String(input),
      headers,
      body: typeof init.body === 'string' ? JSON.parse(init.body) : undefined,
      credentials: init.credentials,
    }
    requests.push(request)
    return handler(request)
  })
  vi.stubGlobal('fetch', fn)
  return { fn, requests }
}

/** Routes by "METHOD path" (exact) to handlers; anything else is a 404. */
export function mockApi(routes: Record<string, Handler>) {
  return mockFetch((request) => {
    const handler = routes[`${request.method} ${request.url}`]
    return handler ? handler(request) : json(404, { code: 'not_found', message: 'no route' })
  })
}

/** The last element (the Vitest tsconfig has no ES2022 lib, so no Array.prototype.at). */
export function lastOf<T>(items: readonly T[]): T | undefined {
  return items[items.length - 1]
}

export function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (error: unknown) => void
  const promise = new Promise<T>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

/** An in-memory localStorage (this Node/jsdom setup does not provide one). */
export function stubLocalStorage(): Storage {
  const data = new Map<string, string>()
  const storage: Storage = {
    get length() {
      return data.size
    },
    clear: () => data.clear(),
    getItem: (key) => data.get(key) ?? null,
    key: (index) => [...data.keys()][index] ?? null,
    removeItem: (key) => void data.delete(key),
    setItem: (key, value) => void data.set(key, String(value)),
  }
  vi.stubGlobal('localStorage', storage)
  return storage
}
