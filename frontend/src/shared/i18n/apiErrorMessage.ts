import { CodeRateLimited, CodeUnavailable } from '@/shared/api/generated/dto'
import { CodeNetwork, isApiError } from '@/shared/api/http'

type Translate = (key: string, named?: Record<string, unknown>) => string

/** A user-facing message for a failed request that has no more specific wording. */
export function apiErrorMessage(error: unknown, t: Translate): string {
  if (isApiError(error)) {
    switch (error.code) {
      case CodeNetwork:
        return t('errors.network')
      case CodeRateLimited:
        return error.retryAfter !== undefined && error.retryAfter > 0
          ? t('errors.rateLimited', { seconds: error.retryAfter })
          : t('errors.rateLimitedSoon')
      case CodeUnavailable:
        return t('errors.unavailable')
    }
  }
  return t('errors.unknown')
}
