import type { PublicClientConfig } from '@/shared/api/generated/dto'
import { publicApi } from '@/features/public/api'

let cached: Promise<PublicClientConfig> | undefined

/**
 * `GET /api/public/config` (cookie-free, bounded by `publicTimeout`, cached for the page's life).
 * An empty Turnstile site key means reports and privacy requests are switched off. A failed read
 * is tried again next time.
 */
export function publicConfig(): Promise<PublicClientConfig> {
  cached ??= publicApi.config().catch((error: unknown) => {
    cached = undefined
    throw error
  })
  return cached
}

/** Tests: forget the cached config. */
export function resetPublicConfigForTests() {
  cached = undefined
}
