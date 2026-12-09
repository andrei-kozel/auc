import { toApiError, transportError } from '@/shared/api/http'
import type { PublicClientConfig } from '@/shared/api/generated/dto'

let cached: Promise<PublicClientConfig> | undefined

/**
 * `GET /api/public/config` (cookie-free, cached for the page's life). An empty Turnstile site
 * key means reports and privacy requests are switched off. A failed read is tried again next
 * time.
 */
export function publicConfig(): Promise<PublicClientConfig> {
  cached ??= (async () => {
    let response: Response
    try {
      response = await fetch('/api/public/config', {
        credentials: 'omit',
        headers: { Accept: 'application/json' },
      })
    } catch (error) {
      throw transportError(error, undefined)
    }
    if (!response.ok) throw await toApiError(response, undefined)
    return (await response.json()) as PublicClientConfig
  })().catch((error: unknown) => {
    cached = undefined
    throw error
  })
  return cached
}

/** Tests: forget the cached config. */
export function resetPublicConfigForTests() {
  cached = undefined
}
