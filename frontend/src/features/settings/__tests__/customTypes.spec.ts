import { describe, expect, it } from 'vitest'
import { customTypeId } from '../customTypes'

describe('customTypeId', () => {
  it('slugs the name and keeps ids unique', () => {
    expect(customTypeId('Board games', [])).toBe('board-games')
    expect(customTypeId('Board games!', [{ id: 'board-games', name: 'x' }])).toBe('board-games-2')
    expect(customTypeId('Pokémon', [])).toBe('pokemon')
    expect(customTypeId('Настолки', [])).toBe('type-2')
    expect(customTypeId('Настолки', [{ id: 'type-2', name: 'x' }])).toBe('type-3')
    expect(customTypeId('a'.repeat(80), [])).toMatch(/^a{34}$/)
  })
})
