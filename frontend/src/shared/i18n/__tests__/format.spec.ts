import { describe, expect, it } from 'vitest'
import { formatDate, formatDateTime, formatTime } from '../format'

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
