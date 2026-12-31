import { api } from './http'

/**
 * Answers asked for while a page's code is still loading (UX-26): on a slow phone the code takes
 * longer than the answer, and the page used to ask only after it. Each is used once, and only
 * soon after it was asked for: later the page asks again, as it would without this.
 */
const maxAgeMs = 10_000
const asked = new Map<string, { answer: Promise<unknown>; at: number }>()

export function askEarly(path: string): void {
  const answer = api.get<unknown>(path)
  // The page that takes it sees the failure; nobody else has to.
  answer.catch(() => {})
  asked.set(path, { answer, at: Date.now() })
}

/** The early answer, or a request made now. */
export function getEarly<T>(path: string): Promise<T> {
  const early = asked.get(path)
  asked.delete(path)
  if (early && Date.now() - early.at < maxAgeMs) return early.answer as Promise<T>
  return api.get<T>(path)
}
