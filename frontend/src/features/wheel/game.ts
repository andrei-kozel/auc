/**
 * What the wheel page shows of a game (M7, m7-wheels-design §2, §7). The server draws every
 * round; these pure functions only turn its state into the wheel, the list and one line of text.
 * The rules of the next wheel are the verifier's (`tickets/verify.ts`), so there is one copy.
 */
import type { GameFormat, Spin, WheelGame, WheelSlot } from '@/shared/api/contract'
import { GameRules, type DrawSlot } from '@/features/tickets/verify'

export function isOver(game: Pick<WheelGame, 'left'>): boolean {
  return game.left.length <= 1
}

/** Is `spin` the latest round of `game`? */
export function isRoundOf(game: WheelGame, spin: Spin | null): spin is Spin {
  return !!spin && spin.game === game.id && spin.round === game.round
}

/** The slots that leave with `spin`: the one hit, or in a battle all the others. */
function losersOf(format: GameFormat, spin: Spin): WheelSlot[] {
  return spin.slots.filter((_, i) => (i === spin.winnerIndex) !== (format === 'battle'))
}

/**
 * The game as it was before its latest round, for as long as that round's wheel turns: whoever
 * leaves is still in, and a duel's lots still have the points they came with.
 */
export function beforeRound(game: WheelGame, spin: Spin): WheelGame {
  const points = new Map(game.left.map((slot) => [slot.key, slot.weight]))
  const losers = losersOf(game.format, spin)
  if (game.format === 'battle') for (const slot of spin.slots) points.set(slot.key, slot.weight)
  // The other formats' slices are not points: a lot has what it started with.
  else for (const { key } of losers) points.set(key, weightAtStart(game, key))
  return {
    ...game,
    left: game.slots
      .filter((slot) => points.has(slot.key))
      .map((slot) => ({ ...slot, weight: points.get(slot.key) ?? slot.weight })),
    out: game.out.slice(0, game.out.length - losers.length),
    round: game.round - 1,
  }
}

export function weightAtStart(game: WheelGame, key: string): number {
  return game.slots.find((slot) => slot.key === key)?.weight ?? 0
}

/** Σ weights at the start of the lots with no more than `weight`. */
export function atOrBelowAtStart(game: WheelGame, weight: number): number {
  return game.slots.reduce((sum, slot) => (slot.weight <= weight ? sum + slot.weight : sum), 0)
}

const exact = (slots: readonly WheelSlot[]): DrawSlot[] =>
  slots.map((slot) => ({ key: slot.key, weight: BigInt(slot.weight) }))

/**
 * The wheel of the next round (of a finished game: the lot that is left). A battle's bracket is
 * not part of its state, but follows from who left so far.
 */
export function nextWheel(game: WheelGame): WheelSlot[] {
  if (isOver(game)) return game.left
  const battle = game.format === 'battle'
  const rules = new GameRules(game.format, game.group, exact(battle ? game.slots : game.left))
  if (battle) {
    let at = 0
    while (rules.size > game.left.length) {
      const duel = rules.wheel()
      // A duel's losers left together: the next ones in the order of leaving.
      const losers = game.out.slice(at, at + duel.length - 1)
      at += losers.length
      rules.settle(
        duel,
        duel.findIndex((slot) => !losers.includes(slot.key)),
      )
    }
  }
  const names = new Map(game.slots.map((slot) => [slot.key, slot.name]))
  return rules.wheel().map(({ key, weight }) => {
    const name = names.get(key)
    return { key, weight: Number(weight), ...(name === undefined ? {} : { name }) }
  })
}

export type RoundResult =
  | { kind: 'dropped'; key: string }
  | { kind: 'duel'; winner: string; losers: string[]; points: number }

/** What a round changed. */
export function roundResult(game: WheelGame, spin: Spin): RoundResult {
  const hit = spin.slots[spin.winnerIndex]?.key ?? ''
  if (game.format !== 'battle') return { kind: 'dropped', key: hit }
  const losers = losersOf(game.format, spin)
  return {
    kind: 'duel',
    winner: hit,
    losers: losers.map((slot) => slot.key),
    points: losers.reduce((sum, slot) => sum + slot.weight, 0),
  }
}

/** A lot in the list of a game. */
export interface GameRow {
  key: string
  /** Points: as the game started, in a battle with those won since. */
  points: number
  /** Points won in duels. */
  won: number
  /** 0..100. Dropouts: the chance at the start, which is the real one; a battle: now. */
  chance: number
  out: boolean
}

/**
 * The game's lots: those still in, largest first (as they come when `hidden`: the order would
 * give the standings away), then those that left, latest first.
 */
export function gameRows(game: WheelGame, hidden: boolean): GameRow[] {
  const left = new Map(game.left.map((slot) => [slot.key, slot.weight]))
  const row = (slot: WheelSlot): GameRow => {
    const points = (game.format === 'battle' ? left.get(slot.key) : undefined) ?? slot.weight
    return {
      key: slot.key,
      points,
      won: points - slot.weight,
      chance: game.total > 0 ? (points / game.total) * 100 : 0,
      out: !left.has(slot.key),
    }
  }
  const rows = new Map(game.slots.map((slot) => [slot.key, row(slot)]))
  const still = [...rows.values()].filter((r) => !r.out)
  if (!hidden) still.sort((a, b) => b.points - a.points)
  const gone = [...game.out].reverse().flatMap((key) => rows.get(key) ?? [])
  return [...still, ...gone]
}
