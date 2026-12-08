/**
 * Particles drawn over the wheel: a ring and confetti for the winner, shards for a slice that
 * leaves the wheel. Pure maths; `WheelEffects.vue` runs the frame loop and draws them.
 *
 * Coordinates are pixels from the wheel's centre, angles radians on the canvas (0 = 3 o'clock,
 * clockwise). Speeds and gravity scale with the wheel's radius, so a small wheel gets a small
 * burst. The sizes were tuned on a 245 px radius.
 */

const tunedRadius = 245

export interface Ring {
  radius: number
  maxRadius: number
  width: number
  colour: string
  alpha: number
}

export interface Confetti {
  x: number
  y: number
  vx: number
  vy: number
  rot: number
  spin: number
  w: number
  h: number
  colour: string
  life: number
  maxLife: number
}

export interface Shard {
  x: number
  y: number
  vx: number
  vy: number
  rot: number
  spin: number
  /** Polygon around (x, y). */
  points: { x: number; y: number }[]
  colour: string
  life: number
  maxLife: number
}

export interface Particles {
  rings: Ring[]
  confetti: Confetti[]
  shards: Shard[]
}

/** A piece of the wheel that breaks: canvas angles, already turned with the wheel. */
export interface ShardSource {
  a0: number
  a1: number
  colour: string
}

export type Random = () => number

export function noParticles(): Particles {
  return { rings: [], confetti: [], shards: [] }
}

export function isEmpty(p: Particles): boolean {
  return p.rings.length === 0 && p.confetti.length === 0 && p.shards.length === 0
}

/** The winner: one ring from the hub past the rim and a burst of confetti. */
export function celebrate(
  p: Particles,
  radius: number,
  colours: { ring: string; confetti: readonly string[] },
  random: Random = Math.random,
): void {
  const scale = radius / tunedRadius
  p.rings.push({
    radius: radius * 0.16,
    maxRadius: radius * 1.38,
    width: 4,
    colour: colours.ring,
    alpha: 0.95,
  })
  if (colours.confetti.length === 0) return
  for (let i = 0; i < 60; i++) {
    const angle = random() * Math.PI * 2
    const speed = (220 + random() * 440) * scale
    // From the hub's edge, so the centre image stays clear.
    const from = radius * (0.2 + random() * 0.06)
    p.confetti.push({
      x: Math.cos(angle) * from,
      y: Math.sin(angle) * from,
      vx: Math.cos(angle) * speed,
      vy: Math.sin(angle) * speed - 90 * scale,
      rot: random() * Math.PI * 2,
      spin: (random() - 0.5) * 14,
      w: (6 + random() * 8) * Math.max(0.7, scale),
      h: (4 + random() * 6) * Math.max(0.7, scale),
      colour: colours.confetti[Math.floor(random() * colours.confetti.length)] ?? colours.ring,
      life: 0,
      maxLife: 1.4 + random() * 0.9,
    })
  }
}

/** Breaks pieces of the wheel into shards that fly outwards and fall. About 24 per slice. */
export function shatter(
  p: Particles,
  radius: number,
  pieces: readonly ShardSource[],
  random: Random = Math.random,
): void {
  const scale = radius / tunedRadius
  const total = pieces.reduce((sum, piece) => sum + Math.max(0, piece.a1 - piece.a0), 0)
  if (total <= 0) return
  // One slice gets 24; a divided slice shares them out, a big removal is capped.
  const budget = Math.min(72, 24 * Math.max(1, pieces.length / 3))
  for (const piece of pieces) {
    const span = piece.a1 - piece.a0
    const count = Math.max(4, Math.round((budget * span) / total))
    for (let i = 0; i < count; i++) {
      const a = piece.a0 + span * random()
      const dist = radius * (0.22 + random() * 0.74)
      const sides = random() > 0.4 ? 3 : 4
      const size = (10 + random() * 18) * Math.max(0.6, scale)
      const points = Array.from({ length: sides }, (_, k) => {
        const pa = (k / sides) * Math.PI * 2 + (random() - 0.5) * 0.6
        const pr = size * (0.55 + random() * 0.65)
        return { x: Math.cos(pa) * pr, y: Math.sin(pa) * pr }
      })
      const speed = (160 + random() * 340) * scale
      p.shards.push({
        x: Math.cos(a) * dist,
        y: Math.sin(a) * dist,
        vx: Math.cos(a) * speed + (random() - 0.5) * 70 * scale,
        vy: Math.sin(a) * speed - 50 * scale,
        rot: random() * Math.PI * 2,
        spin: (random() - 0.5) * 12,
        points,
        colour: piece.colour,
        life: 0,
        maxLife: 0.65 + random() * 0.45,
      })
    }
  }
}

/** Advances every particle by `dt` seconds and drops the finished ones. */
export function step(p: Particles, dt: number, radius: number): void {
  const scale = radius / tunedRadius
  p.rings = p.rings.filter((ring) => {
    ring.radius += (ring.maxRadius - ring.radius) * Math.min(1, dt * 5.2)
    ring.alpha -= dt * 1.45
    return ring.alpha > 0
  })
  p.confetti = p.confetti.filter((c) => {
    c.life += dt
    c.vx *= 0.985
    c.vy += 320 * scale * dt
    c.x += c.vx * dt
    c.y += c.vy * dt
    c.rot += c.spin * dt
    return c.life < c.maxLife
  })
  p.shards = p.shards.filter((s) => {
    s.life += dt
    s.vy += 420 * scale * dt
    s.x += s.vx * dt
    s.y += s.vy * dt
    s.rot += s.spin * dt
    return s.life < s.maxLife
  })
}

/** Opacity of a confetti piece: holds, then fades out late. */
export function confettiAlpha(c: Pick<Confetti, 'life' | 'maxLife'>): number {
  return Math.max(0, 1 - (c.life / c.maxLife) ** 1.8)
}

export function shardAlpha(s: Pick<Shard, 'life' | 'maxLife'>): number {
  return Math.max(0, 1 - s.life / s.maxLife)
}
