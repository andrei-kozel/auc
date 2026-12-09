import { describe, expect, it } from 'vitest'
import { parseDay, presetDays, rangeLength, rangeProblem, toFilter } from '../range'

describe('dashboard ranges', () => {
  const now = new Date(2026, 11, 9, 23, 30)

  it('presets end today and include it', () => {
    expect(presetDays('30d', now)).toEqual({ from: '2026-11-10', to: '2026-12-09' })
    expect(presetDays('90d', now)).toEqual({ from: '2026-09-11', to: '2026-12-09' })
    expect(presetDays('year', now)).toEqual({ from: '2026-01-01', to: '2026-12-09' })
    expect(rangeLength(presetDays('90d', now))).toBe(90)
  })

  it('refuses unparsable, reversed and over-long ranges', () => {
    expect(parseDay('2026-02-30')).toBeUndefined()
    expect(rangeProblem({ from: '', to: '2026-01-01' })).toBe('invalid')
    expect(rangeProblem({ from: '2026-02-01', to: '2026-01-31' })).toBe('order')
    // 366 days, both ends included, is the longest range the server takes.
    expect(rangeProblem({ from: '2025-01-01', to: '2026-01-01' })).toBeUndefined()
    expect(rangeProblem({ from: '2025-01-01', to: '2026-01-02' })).toBe('tooLong')
    expect(rangeProblem({ from: '2026-01-01', to: '2026-01-01' })).toBeUndefined()
  })

  it('sends local midnights, the end exclusive', () => {
    const filter = toFilter({ from: '2026-03-01', to: '2026-03-31' }, 'games', 'alice')
    expect(filter.from).toBe(new Date(2026, 2, 1).toISOString())
    expect(filter.to).toBe(new Date(2026, 3, 1).toISOString())
    expect(filter.type).toBe('games')
    expect(filter.streamer).toBe('alice')
  })
})
