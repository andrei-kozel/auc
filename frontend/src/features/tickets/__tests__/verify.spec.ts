import { readdirSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import {
  GameRules,
  checkTicket,
  drawsOf,
  repeatDraw,
  seedHash,
  slotsDigest,
  type DrawFormat,
  type DrawSlot,
  type TicketClaim,
} from '../verify'

/** One of the domain's shared vectors (written by its Go tests). */
interface Vector {
  name: string
  seed: string
  hash: string
  format: DrawFormat
  group: number
  show: number
  slots: { key: string; weight: string }[]
  digest: string
  draws: string[]
  out: string[] | null
  winner: string
  drawn: string[]
}

const dir = resolve(process.cwd(), '../backend/internal/auction/testdata/wheelgame')
const vectors = readdirSync(dir)
  .filter((file) => file.endsWith('.json'))
  .map((file) => JSON.parse(readFileSync(resolve(dir, file), 'utf8')) as Vector)

const exact = (slots: Vector['slots']): DrawSlot[] =>
  slots.map((s) => ({ key: s.key, weight: BigInt(s.weight) }))

const claimOf = (v: Vector): TicketClaim & { draw: NonNullable<TicketClaim['draw']> } => ({
  hash: v.hash,
  seed: v.seed,
  draw: {
    format: v.format,
    group: v.group,
    show: v.show,
    slots: v.slots,
    out: v.out ?? [],
    winner: v.winner,
    drawn: v.drawn,
  },
})

describe('shared vectors', () => {
  it('cover every format', () => {
    expect(vectors).toHaveLength(9)
    expect(new Set(vectors.map((v) => v.format)).size).toBe(4)
  })

  it.each(vectors)('$name: hash, digest, numbers and result', async (v) => {
    const slots = exact(v.slots)
    expect(await seedHash(v.seed)).toBe(v.hash)
    expect(await slotsDigest(slots)).toBe(v.digest)
    const draw = (await drawsOf(v.seed, slots))(v.format === 'normal' ? 'spin' : 'start')
    const total = slots.reduce((sum, s) => sum + s.weight, 0n)
    for (const number of v.draws) expect(String(await draw(total))).toBe(number)
    expect(await repeatDraw(v.seed, { ...v, slots })).toEqual({
      winner: v.winner,
      out: v.out ?? [],
      drawn: v.drawn,
    })
    expect(await checkTicket(claimOf(v))).toEqual({ seed: true, result: true })
    // An older ticket does not list its numbers.
    const older = claimOf(v)
    older.draw.drawn = []
    expect(await checkTicket(older)).toEqual({ seed: true, result: true })
  })
})

describe('checkTicket', () => {
  const game = vectors.find((v) => v.name === 'dropout')!
  const spin = vectors.find((v) => v.name === 'normal')!

  it('has nothing to say while the number is secret', async () => {
    expect(await checkTicket({ hash: spin.hash })).toBeUndefined()
  })

  it('finds another winner, another order and other weights', async () => {
    const other = spin.slots.find((s) => s.key !== spin.winner)!.key
    const a = claimOf(spin)
    a.draw.winner = other
    expect(await checkTicket(a)).toEqual({ seed: true, result: false })

    const b = claimOf(game)
    b.draw.out = [...b.draw.out].reverse()
    expect(await checkTicket(b)).toEqual({ seed: true, result: false })

    const c = claimOf(game)
    c.draw.slots = c.draw.slots.map((s) => ({ ...s, weight: `${s.weight}0` }))
    // The digest is over the weights: every number changes, and the order with them.
    expect(await checkTicket(c)).toEqual({ seed: true, result: false })
  })

  it('finds a changed weight although the same lot wins', async () => {
    const claim = claimOf(spin)
    const others = claim.draw.slots.findIndex((s) => s.key !== spin.winner)
    let same: TicketClaim | undefined
    for (let more = 1n; more < 200n && !same; more++) {
      const slots = claim.draw.slots.map((s, i) =>
        i === others ? { ...s, weight: String(BigInt(s.weight) + more) } : s,
      )
      const again = await repeatDraw(spin.seed, { ...spin, slots: exact(slots) })
      if (again.winner === spin.winner) same = { ...claim, draw: { ...claim.draw, slots } }
    }
    expect(await checkTicket(same!)).toEqual({ seed: true, result: false })
    // Without the numbers nobody could tell.
    expect(await checkTicket({ ...same!, draw: { ...same!.draw!, drawn: [] } })).toEqual({
      seed: true,
      result: true,
    })
  })

  it('finds one changed number among many', async () => {
    const claim = claimOf(game)
    claim.draw.drawn = game.drawn.map((n, i) => (i === 1 ? `${n}1` : n))
    expect(await checkTicket(claim)).toEqual({ seed: true, result: false })
  })

  it('finds a number that is not the one promised', async () => {
    const swapped = { ...claimOf(spin), hash: game.hash === spin.hash ? '0'.repeat(64) : game.hash }
    expect((await checkTicket(swapped))?.seed).toBe(false)
    expect((await checkTicket({ ...claimOf(spin), seed: 'zz' }))?.seed).toBe(false)
  })

  it('refuses what no draw could start from', async () => {
    for (const weight of ['0', '-1', '1.5', '1e3', '', '01']) {
      const claim = claimOf(spin)
      claim.draw.slots = [{ key: spin.winner, weight }]
      expect(await checkTicket(claim)).toEqual({ seed: true, result: false })
    }
    const twice = claimOf(game)
    twice.draw.slots = [...twice.draw.slots, twice.draw.slots[0]!]
    expect((await checkTicket(twice))?.result).toBe(false)
  })

  it('a game that was given up has only its number to check', async () => {
    const claim = claimOf(game)
    delete claim.draw.winner
    claim.draw.out = []
    expect(await checkTicket(claim)).toEqual({ seed: true })
  })
})

describe('repeatDraw', () => {
  it('a duel that would end the game unseen is spun, not opened', async () => {
    // Three lots, duels of three, two to spin for: nothing opens, one spin decides.
    const seed = vectors[0]!.seed
    const slots = [1, 2, 3].map((n) => ({ key: `k${n}`, weight: BigInt(n) }))
    const ticket = await (await drawsOf(seed, slots))('round/1')(6n)
    const winner = ticket < 1n ? 'k1' : ticket < 3n ? 'k2' : 'k3'
    expect(await repeatDraw(seed, { format: 'battle', group: 3, show: 2, slots })).toEqual({
      winner,
      out: ['k1', 'k2', 'k3'].filter((key) => key !== winner),
      drawn: [String(ticket)],
    })
  })
})

describe('GameRules', () => {
  const slots = (...weights: number[]) =>
    weights.map((w, i) => ({ key: `k${i + 1}`, weight: BigInt(w) }))
  const plain = (list: DrawSlot[]) => list.map((s) => `${s.key}:${s.weight}`)

  it('dropout: small lots get the large slices, at least 1', () => {
    const game = new GameRules('dropout', 2, slots(1, 3, 2_000_000))
    expect(plain(game.wheel())).toEqual(['k1:1000000', 'k2:333333', 'k3:1'])
  })

  it('classic: a slice is the points of all the others', () => {
    expect(plain(new GameRules('dropoutClassic', 2, slots(1, 3, 6)).wheel())).toEqual([
      'k1:9',
      'k2:7',
      'k3:4',
    ])
  })

  it('battle: smallest first, a leftover goes through, then a new bracket', () => {
    const game = new GameRules('battle', 2, slots(5, 1, 1, 3, 9))
    expect(plain(game.wheel())).toEqual(['k2:1', 'k3:1'])
    expect(game.settle(game.wheel(), 1)).toEqual(['k2'])
    expect(plain(game.wheel())).toEqual(['k4:3', 'k1:5'])
    expect(game.settle(game.wheel(), 0)).toEqual(['k1'])
    // k5 is left over: everyone plays again.
    expect(plain(game.wheel())).toEqual(['k3:2', 'k4:8'])
    expect(plain(game.left())).toEqual(['k3:2', 'k4:8', 'k5:9'])
  })
})
