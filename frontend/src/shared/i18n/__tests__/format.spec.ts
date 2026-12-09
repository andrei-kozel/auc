import { describe, expect, it } from 'vitest'
import { formatDate, formatDateTime, formatRelative, formatTime } from '../format'

describe('date formatting', () => {
  it('shows a dash for a date it cannot read instead of throwing (L32)', () => {
    expect(formatDate('not a date', 'en')).toBe('—')
    expect(formatDateTime('', 'ru')).toBe('—')
    expect(formatTime(Number.NaN, 'en')).toBe('—')
  })

  it('formats a valid date', () => {
    expect(formatDate('2026-11-21T19:00:00Z', 'en')).toMatch(/2026/)
  })
})

describe('formatRelative', () => {
  const now = Date.parse('2026-12-09T10:00:00Z')
  const at = (ms: number) => now + ms
  const min = 60_000
  const hour = 60 * min

  it('picks the largest whole unit, in the future and the past (en)', () => {
    expect(formatRelative(at(23 * hour), 'en', now)).toBe('in 23 hours')
    expect(formatRelative(at(48 * hour), 'en', now)).toBe('in 2 days')
    expect(formatRelative(at(5 * min), 'en', now)).toBe('in 5 minutes')
    expect(formatRelative(at(-3 * hour), 'en', now)).toBe('3 hours ago')
    expect(formatRelative(at(-10 * min), 'en', now)).toBe('10 minutes ago')
  })

  it('rounds to the nearest unit', () => {
    expect(formatRelative(at(23 * hour - 2000), 'en', now)).toBe('in 23 hours')
  })

  it('uses the locale plural forms (ru)', () => {
    expect(formatRelative(at(2 * hour), 'ru', now)).toBe('через 2 часа')
    expect(formatRelative(at(5 * hour), 'ru', now)).toBe('через 5 часов')
    expect(formatRelative(at(-1 * hour), 'ru', now)).toBe('1 час назад')
    expect(formatRelative(at(-15 * min), 'ru', now)).toBe('15 минут назад')
  })

  it('shows a dash for a date it cannot read', () => {
    expect(formatRelative('nope', 'en', now)).toBe('—')
  })
})
