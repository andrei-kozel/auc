import { describe, expect, it } from 'vitest'
import { apiErrorMessage } from '../apiErrorMessage'
import { createAppI18n } from '..'
import { ApiError, CodeNetwork } from '@/shared/api/http'

const { t } = createAppI18n('en').global
const message = (error: unknown) => apiErrorMessage(error, t)

describe('apiErrorMessage', () => {
  it('says a 413 body is too large (server answers bad_request with 413)', () => {
    expect(message(new ApiError(413, 'bad_request', 'request body too large'))).toBe(
      'That is too large to send. Try fewer lots or a smaller file.',
    )
  })

  it('explains a network failure', () => {
    expect(message(new ApiError(0, CodeNetwork, 'Failed to fetch'))).toBe(
      'Can’t reach the server. Check your connection and try again.',
    )
  })

  it('gives the wait time for rate limiting only when it is a positive number of seconds', () => {
    expect(message(new ApiError(429, 'rate_limited', 'slow', 12))).toBe(
      'Too many requests. Try again in 12 s.',
    )
    for (const retryAfter of [undefined, 0, -3]) {
      expect(message(new ApiError(429, 'rate_limited', 'slow', retryAfter))).toBe(
        'Too many requests. Wait a moment and try again.',
      )
    }
  })

  it('explains a briefly unavailable service', () => {
    expect(message(new ApiError(503, 'unavailable', 'down', 5))).toBe(
      'The service is briefly unavailable. Try again in a moment.',
    )
  })

  it('falls back to a generic message for other codes and non-API errors', () => {
    expect(message(new ApiError(500, 'internal', 'boom'))).toBe('Something went wrong. Try again.')
    expect(message(new TypeError('boom'))).toBe('Something went wrong. Try again.')
    expect(message('boom')).toBe('Something went wrong. Try again.')
  })

  it('speaks Russian', () => {
    const ru = createAppI18n('ru').global.t
    expect(apiErrorMessage(new ApiError(429, 'rate_limited', 'slow', 7), ru)).toBe(
      'Слишком много запросов. Попробуйте снова через 7 с.',
    )
  })
})
