/** A wheel game played the way the server plays it, with the hits chosen by the test. */
import type { GameFormat, Seal, Spin, WheelGame, WheelSlot } from '@/shared/api/contract'
import { T0_MS } from '@/features/auction/__fixtures__/builders'
import { GameRules, type DrawSlot } from '@/features/tickets/verify'
import { layoutSegments, stopPosOf } from '../geometry'

const exact = (slots: readonly WheelSlot[]): DrawSlot[] =>
  slots.map((slot) => ({ key: slot.key, weight: BigInt(slot.weight) }))

function roundsOf(format: GameFormat, group: number, slots: readonly WheelSlot[]): number {
  const rules = new GameRules(format, group, exact(slots))
  let rounds = 0
  for (; rules.size > 1; rounds++) rules.settle(rules.wheel(), 0)
  return rounds
}

export interface GameSim {
  readonly game: WheelGame
  /** Plays a round that hits `key`. */
  play: (key: string, overrides?: Partial<Spin>) => { game: WheelGame; spin: Spin }
}

export function gameSim(options: {
  format: GameFormat
  slots: WheelSlot[]
  group?: number
  id?: string
  seal?: Seal
}): GameSim {
  const { format, slots, group = 2, id = 'g-1', seal } = options
  const rules = new GameRules(format, group, exact(slots))
  const withNames = (list: readonly DrawSlot[]) =>
    list.map(({ key, weight }) => {
      const name = slots.find((slot) => slot.key === key)?.name
      return { key, weight: Number(weight), ...(name === undefined ? {} : { name }) }
    })
  let game: WheelGame = {
    id,
    format,
    group,
    slots,
    total: slots.reduce((sum, slot) => sum + slot.weight, 0),
    left: slots,
    out: [],
    opened: 0,
    round: 0,
    rounds: roundsOf(format, group, slots),
    current: true,
    ...(seal ? { seal } : {}),
  }
  return {
    get game() {
      return game
    },
    play(key, overrides = {}) {
      const wheel = rules.wheel()
      const hit = wheel.findIndex((slot) => slot.key === key)
      if (hit < 0) throw new Error(`${key} is not on the wheel of round ${game.round + 1}`)
      const drawn = withNames(wheel)
      const weights = drawn.map((slot) => slot.weight)
      const segments = layoutSegments(weights, 1)
      const ticket = weights.slice(0, hit).reduce((sum, weight) => sum + weight, 0)
      const out = [...game.out, ...rules.settle(wheel, hit)]
      const round = game.round + 1
      game = { ...game, left: withNames(rules.left()), out, round }
      const spin: Spin = {
        id: `${id}-r${round}`,
        slots: drawn,
        segments,
        total: weights.reduce((sum, weight) => sum + weight, 0),
        stopPos: stopPosOf(weights, segments, 1, ticket),
        winnerIndex: hit,
        atOrBelow: 0,
        prevStopPos: 0,
        prevTotal: 0,
        startAtMs: T0_MS + 500,
        durationMs: 5000,
        dividing: 1,
        current: true,
        game: id,
        round,
        ...overrides,
      }
      return { game, spin }
    },
  }
}
