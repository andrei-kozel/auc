import { isApiError } from '@/shared/api/http'
import {
  CodeAuctionNotFound,
  CodeNotFound,
  CodePrivate,
  CodeStreamerUnavailable,
} from '@/shared/api/generated/dto'

/** What a failed public request means for the page (m5-design §3.1). */
export type PublicFailure = 'private' | 'unavailable' | 'notFound' | 'auctionNotFound' | 'other'

export function publicFailure(error: unknown): PublicFailure {
  if (isApiError(error, CodePrivate)) return 'private'
  if (isApiError(error, CodeStreamerUnavailable)) return 'unavailable'
  if (isApiError(error, CodeAuctionNotFound)) return 'auctionNotFound'
  if (isApiError(error, CodeNotFound) || (isApiError(error) && error.status === 404))
    return 'notFound'
  return 'other'
}
