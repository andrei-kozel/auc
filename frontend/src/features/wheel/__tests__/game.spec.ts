import { readdirSync, readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'
import type { GameFormat } from '@/shared/api/contract'
import { gameSim } from '../__fixtures__/gameSim'
import { beforeRound, gameRows, isOver, nextWheel, roundResult } from '../game'

const slots = [
  { key: 'a', weight: 500 },
  { key: 'b', weight: 100 },
  { key: 'c', weight: 100 },
  { key: 'd', weight: 300 },
]
const plain = (list: { key: string; weight: number }[]) => list.map((s) => `${s.key}:${s.weight}`)

describe('beforeRound', () => {
  it('a dropout: whoever leaves is still in, with its own points', () => {
    const sim = gameSim({ format: 'dropoutClassic', slots })
    const start = sim.game
    const one = sim.play('d')
    expect(one.spin.slots[3]?.weight).toBe(700)
    expect(beforeRound(one.game, one.spin)).toEqual(start)
    const two = sim.play('a')
    expect(beforeRound(two.game, two.spin)).toEqual(one.game)
  })

  it('a battle: the lots of the duel have the points they came with', () => {
    const sim = gameSim({ format: 'battle', slots })
    const start = sim.game
    const one = sim.play('c')
    expect(plain(one.game.left)).toEqual(['a:500', 'c:200', 'd:300'])
    expect(beforeRound(one.game, one.spin)).toEqual(start)
    const two = sim.play('a')
    expect(beforeRound(two.game, two.spin)).toEqual(one.game)
    const last = sim.play('c')
    expect(isOver(last.game)).toBe(true)
    expect(beforeRound(last.game, last.spin)).toEqual(two.game)
  })
})

describe('nextWheel', () => {
  it.each(['dropout', 'dropoutClassic', 'battle'] as const)(
    '%s: is the wheel the server spins next, every round',
    (format) => {
      const sim = gameSim({ format, slots })
      while (!isOver(sim.game)) {
        const next = nextWheel(sim.game)
        const { spin } = sim.play(next[next.length - 1]!.key)
        expect(plain(spin.slots)).toEqual(plain(next))
      }
      expect(nextWheel(sim.game)).toEqual(sim.game.left)
    },
  )

  it('follows the bracket of duels of three', () => {
    const seven = [5, 1, 1, 3, 9, 2, 4].map((weight, i) => ({ key: `k${i + 1}`, weight }))
    const sim = gameSim({ format: 'battle', group: 3, slots: seven })
    const sizes: number[] = []
    while (!isOver(sim.game)) {
      const next = nextWheel(sim.game)
      sizes.push(next.length)
      const { spin } = sim.play(next[1]!.key)
      expect(plain(spin.slots)).toEqual(plain(next))
    }
    expect(sizes).toEqual([3, 3, 3])
  })

  it('agrees with the shared vectors that a full game leaves their winner', () => {
    const dir = resolve(process.cwd(), '../backend/internal/auction/testdata/wheelgame')
    for (const file of readdirSync(dir)) {
      const v = JSON.parse(readFileSync(resolve(dir, file), 'utf8')) as {
        format: GameFormat | 'normal'
        group: number
        slots: { key: string; weight: string }[]
        out: string[] | null
        winner: string
      }
      if (v.format !== 'battle' || v.slots.some((s) => !Number.isSafeInteger(Number(s.weight))))
        continue
      const start = v.slots.map((s) => ({ key: s.key, weight: Number(s.weight) }))
      const sim = gameSim({ format: 'battle', group: v.group, slots: start })
      while (!isOver(sim.game)) {
        const duel = nextWheel(sim.game)
        const gone = v.out!.slice(sim.game.out.length, sim.game.out.length + duel.length - 1)
        sim.play(duel.find((s) => !gone.includes(s.key))!.key)
      }
      expect(sim.game.left[0]?.key).toBe(v.winner)
      expect(sim.game.out).toEqual(v.out)
    }
  })
})

describe('what a round changed, and the list', () => {
  it('names who dropped out', () => {
    const sim = gameSim({ format: 'dropout', slots })
    const { game, spin } = sim.play('a')
    expect(roundResult(game, spin)).toEqual({ kind: 'dropped', key: 'a' })
  })

  it('names the duel and the points taken', () => {
    const sim = gameSim({ format: 'battle', group: 3, slots })
    const { game, spin } = sim.play('d')
    expect(roundResult(game, spin)).toEqual({
      kind: 'duel',
      winner: 'd',
      losers: ['b', 'c'],
      points: 200,
    })
  })

  it('a dropout lists the chances of the start; who left comes last, latest first', () => {
    const sim = gameSim({ format: 'dropout', slots })
    sim.play('b')
    const { game } = sim.play('a')
    expect(gameRows(game, false).map((r) => [r.key, r.chance, r.out])).toEqual([
      ['d', 30, false],
      ['c', 10, false],
      ['a', 50, true],
      ['b', 10, true],
    ])
  })

  it('a battle adds the points won; hidden amounts keep the order of the table', () => {
    const sim = gameSim({ format: 'battle', slots })
    sim.play('b')
    const { game } = sim.play('d')
    expect(gameRows(game, false).map((r) => [r.key, r.points, r.won, r.chance])).toEqual([
      ['d', 800, 500, 80],
      ['b', 200, 100, 20],
      ['a', 500, 0, 50],
      ['c', 100, 0, 10],
    ])
    expect(gameRows(game, true).map((r) => r.key)).toEqual(['b', 'd', 'a', 'c'])
  })
})
