import { describe, expect, it } from 'vitest'
import { celebrate, isEmpty, noParticles, shatter, step } from '../effects'

/** A fixed sequence, so the particles are the same every run. */
function seeded(seed = 1) {
  let x = seed
  return () => {
    x = (x * 16807) % 2147483647
    return (x - 1) / 2147483646
  }
}

describe('wheel effects', () => {
  it('celebrates with one ring and a burst of confetti that clears within a few seconds', () => {
    const p = noParticles()
    celebrate(p, 245, { ring: 'red', confetti: ['red', 'white'] }, seeded())
    expect(p.rings).toHaveLength(1)
    expect(p.confetti).toHaveLength(60)
    for (let t = 0; t < 4; t += 0.05) step(p, 0.05, 245)
    expect(isEmpty(p)).toBe(true)
  })

  it('shatters a slice into about two dozen shards of its colour, inside the wheel', () => {
    const p = noParticles()
    shatter(p, 200, [{ a0: 0, a1: Math.PI / 2, colour: '#a40000' }], seeded())
    expect(p.shards).toHaveLength(24)
    expect(p.shards.every((s) => s.colour === '#a40000')).toBe(true)
    expect(p.shards.every((s) => Math.hypot(s.x, s.y) <= 200)).toBe(true)
    for (let t = 0; t < 2; t += 0.05) step(p, 0.05, 200)
    expect(isEmpty(p)).toBe(true)
  })

  it('caps the shards of a large removal', () => {
    const p = noParticles()
    const pieces = Array.from({ length: 30 }, (_, i) => ({
      a0: (i * Math.PI) / 15,
      a1: ((i + 1) * Math.PI) / 15,
      colour: 'x',
    }))
    shatter(p, 200, pieces, seeded())
    expect(p.shards.length).toBeLessThanOrEqual(30 * 4)
    expect(p.shards.length).toBeGreaterThanOrEqual(72)
  })
})
