import { describe, expect, it } from 'vitest'
import { initials } from '../initials'

describe('initials', () => {
  it.each([
    ['Carlic Bot', 'CB'],
    ['kira_m', 'KI'],
    ['mod_anna', 'MA'],
    ['night_owl_ru', 'NO'],
    ['Ёжик', 'ЁЖ'],
    ['  ', '?'],
  ])('%s → %s', (name, expected) => {
    expect(initials(name)).toBe(expected)
  })
})
