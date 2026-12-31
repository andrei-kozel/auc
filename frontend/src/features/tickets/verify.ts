/**
 * Repeats the draws of a verifiable spin or game in the visitor's browser (M7-03,
 * m7-wheels-design §4). It follows `backend/internal/auction/{game,seal}.go` step by step and is
 * checked against the same vectors (`testdata/wheelgame`). It imports nothing on purpose: this
 * one file is all there is to read for anyone who wants to check the check.
 *
 * - The fingerprint is SHA-256 of the seed's 32 bytes.
 * - Number k of a step is the first 8 bytes (big-endian) of HMAC-SHA256(seed, "auc-wheel-1\n" +
 *   step + "\n" + digest + "\n" + k). Numbers from ⌊2⁶⁴/n⌋·n up are skipped, the rest are taken
 *   mod n, so every result below n is equally likely.
 * - The digest is SHA-256 of one "key:weight\n" line per lot, as the spin or game started.
 *
 * Weights are BigInt: draws are 64-bit numbers, more than a JavaScript number holds.
 */

export interface DrawSlot {
  key: string
  weight: bigint
}

export type DrawFormat = 'normal' | 'dropout' | 'dropoutClassic' | 'battle'

const encoder = new TextEncoder()
const two64 = 1n << 64n
/** The slice of the smallest lot in a dropout; heavier lots get less. */
const dropoutScale = 1_000_000n

function toHex(bytes: ArrayBuffer): string {
  return [...new Uint8Array(bytes)].map((b) => b.toString(16).padStart(2, '0')).join('')
}

/** The bytes of a hex string; undefined when it is not one. */
function fromHex(hex: string): Uint8Array<ArrayBuffer> | undefined {
  if (hex.length % 2 !== 0 || !/^[0-9a-f]+$/i.test(hex)) return undefined
  const out = new Uint8Array(hex.length / 2)
  for (let i = 0; i < out.length; i++) out[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16)
  return out
}

async function sha256(data: Uint8Array<ArrayBuffer>): Promise<string> {
  return toHex(await crypto.subtle.digest('SHA-256', data))
}

/** The fingerprint of a seed (hex). */
export async function seedHash(seed: string): Promise<string | undefined> {
  const bytes = fromHex(seed)
  return bytes?.length === 32 ? sha256(bytes) : undefined
}

export function slotsDigest(slots: readonly DrawSlot[]): Promise<string> {
  return sha256(encoder.encode(slots.map((s) => `${s.key}:${s.weight}\n`).join('')))
}

/** The numbers of one step: each call draws the next one below `n`. */
export type Draws = (n: bigint) => Promise<bigint>

export async function drawsOf(seed: string, slots: readonly DrawSlot[]) {
  const bytes = fromHex(seed)
  if (bytes?.length !== 32) throw new RangeError('the seed is not 32 bytes of hex')
  const algorithm = { name: 'HMAC', hash: 'SHA-256' }
  const key = await crypto.subtle.importKey('raw', bytes, algorithm, false, ['sign'])
  const digest = await slotsDigest(slots)
  return (step: string): Draws => {
    let k = 0
    return async (n) => {
      if (n <= 0n) throw new RangeError('nothing to draw from')
      const limit = two64 - (two64 % n)
      for (;;) {
        const message = encoder.encode(`auc-wheel-1\n${step}\n${digest}\n${k}`)
        k += 1
        const mac = await crypto.subtle.sign('HMAC', key, message)
        const value = new DataView(mac).getBigUint64(0, false)
        if (value < limit) return value % n
      }
    }
  }
}

function totalOf(slots: readonly DrawSlot[]): bigint {
  return slots.reduce((sum, s) => sum + s.weight, 0n)
}

/** The slot that number `ticket` falls on. */
function slotAt(slots: readonly DrawSlot[], ticket: bigint): number {
  let end = 0n
  for (const [i, slot] of slots.entries()) {
    end += slot.weight
    if (ticket < end) return i
  }
  throw new RangeError('the number lies outside the wheel')
}

/** A wheel game's rules: which lots are on the next wheel, and what its result changes. */
export class GameRules {
  /** Lots still in, in table order, with their current points. */
  private readonly points: Map<string, bigint>
  /** Battle: lots that have not played in this bracket round, smallest first. */
  private waiting: string[] = []

  constructor(
    readonly format: Exclude<DrawFormat, 'normal'>,
    readonly group: number,
    slots: readonly DrawSlot[],
  ) {
    this.points = new Map(slots.map((s) => [s.key, s.weight]))
  }

  get size(): number {
    return this.points.size
  }

  left(): DrawSlot[] {
    return [...this.points].map(([key, weight]) => ({ key, weight }))
  }

  /** The wheel of the next round. */
  wheel(): DrawSlot[] {
    if (this.format === 'battle') return this.duel()
    const left = this.left()
    if (this.format === 'dropoutClassic') {
      // The real chance to go: the points of all the others.
      const total = totalOf(left)
      return left.map((s) => ({ key: s.key, weight: total - s.weight }))
    }
    const smallest = left.reduce((min, s) => (s.weight < min ? s.weight : min), left[0]!.weight)
    return left.map((s) => {
      const slice = (smallest * dropoutScale) / s.weight
      return { key: s.key, weight: slice > 1n ? slice : 1n }
    })
  }

  /**
   * The next duel: the smallest lots that have not played in this bracket round. One left over
   * goes through, and a new bracket round starts with everyone.
   */
  private duel(): DrawSlot[] {
    if (this.waiting.length < 2) {
      this.waiting = this.left()
        .sort((a, b) => (a.weight < b.weight ? -1 : a.weight > b.weight ? 1 : 0))
        .map((s) => s.key)
    }
    return this.waiting
      .slice(0, this.group)
      .map((key) => ({ key, weight: this.points.get(key) ?? 0n }))
  }

  /** Applies a round's result (slot `hit` of `wheel`); returns the keys that leave. */
  settle(wheel: readonly DrawSlot[], hit: number): string[] {
    const battle = this.format === 'battle'
    const out = wheel.filter((_, i) => (i === hit) !== battle).map((s) => s.key)
    if (battle) {
      this.points.set(wheel[hit]!.key, totalOf(wheel))
      this.waiting = this.waiting.slice(wheel.length)
    }
    for (const key of out) this.points.delete(key)
    return out
  }
}

/** Draws a slot of `wheel`; with `skip`, never that lot (a dropout's winner, drawn first). */
async function drawSlot(wheel: readonly DrawSlot[], draw: Draws, skip?: string): Promise<number> {
  const at = skip === undefined ? -1 : wheel.findIndex((s) => s.key === skip)
  const skipped = wheel[at]?.weight ?? 0n
  let ticket = await draw(totalOf(wheel) - skipped)
  if (at >= 0 && ticket >= totalOf(wheel.slice(0, at))) ticket += skipped
  return slotAt(wheel, ticket)
}

export interface DrawInput {
  format: DrawFormat
  /** Battle: lots per duel. */
  group: number
  /** Games: rounds are played at once until this many lots are left. */
  show: number
  slots: readonly DrawSlot[]
}

export interface DrawResult {
  winner: string
  /** Games: the keys that left, first to last. */
  out: string[]
  /** Every number drawn, in order: as it came from the seed, below the size of its wheel. */
  drawn: string[]
}

/** Plays a spin or a whole game from its seed. */
export async function repeatDraw(seed: string, input: DrawInput): Promise<DrawResult> {
  const { format, slots } = input
  const steps = await drawsOf(seed, slots)
  const drawn: string[] = []
  const step = (name: string): Draws => {
    const draw = steps(name)
    return async (n) => {
      const number = await draw(n)
      drawn.push(String(number))
      return number
    }
  }
  if (format === 'normal') {
    return { winner: slots[await drawSlot(slots, step('spin'))]!.key, out: [], drawn }
  }
  if (slots.length < 2 || input.show < 2 || (format === 'battle' && input.group < 2))
    throw new RangeError('not a game')
  const game = new GameRules(format, input.group, slots)
  const start = step('start')
  const winner = format === 'dropout' ? slots[await drawSlot(slots, start)]!.key : undefined
  const out: string[] = []
  const play = async (draw: Draws) => {
    const wheel = game.wheel()
    out.push(...game.settle(wheel, await drawSlot(wheel, draw, winner)))
  }
  // A big duel that would end the game unseen is not part of the opening: it is spun.
  while (game.size > input.show) {
    const leaving = format === 'battle' ? game.wheel().length - 1 : 1
    if (game.size - leaving < 2) break
    await play(start)
  }
  for (let round = 1; game.size > 1; round++) await play(step(`round/${round}`))
  return { winner: game.left()[0]!.key, out, drawn }
}

/** What a ticket says: the fields of `WheelTicket` the check needs. */
export interface TicketClaim {
  hash: string
  seed?: string
  draw?: {
    format: DrawFormat
    group?: number
    show?: number
    slots: readonly { key: string; weight: string }[]
    out: readonly string[]
    winner?: string
    /** Decimal strings; empty on tickets made before they were listed. */
    drawn?: readonly string[]
  }
}

export interface TicketCheck {
  /** The number shown afterwards is the one whose fingerprint was shown before. */
  seed: boolean
  /** The result follows from that number; undefined when the ticket has no result. */
  result?: boolean
}

function sameList(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((key, i) => key === b[i])
}

/** Exact weights; undefined unless every one is a whole number > 0 and no lot is there twice. */
function slotsOf(claimed: readonly { key: string; weight: string }[]): DrawSlot[] | undefined {
  if (!claimed.every((s) => /^[1-9]\d{0,18}$/.test(s.weight))) return undefined
  if (claimed.length === 0 || new Set(claimed.map((s) => s.key)).size !== claimed.length)
    return undefined
  return claimed.map((s) => ({ key: s.key, weight: BigInt(s.weight) }))
}

/** Checks an opened ticket. Undefined while its number is still secret. */
export async function checkTicket(ticket: TicketClaim): Promise<TicketCheck | undefined> {
  const { seed, draw } = ticket
  if (!seed) return undefined
  const hash = await seedHash(seed)
  const check: TicketCheck = { seed: hash !== undefined && hash === ticket.hash.toLowerCase() }
  if (!draw?.winner) return check
  const slots = slotsOf(draw.slots)
  if (hash === undefined || !slots) return { ...check, result: false }
  try {
    const group = draw.group ?? 2
    const again = await repeatDraw(seed, { ...draw, group, show: draw.show ?? 10, slots })
    // The numbers too: other weights can lead to the same lot, but not to the same numbers.
    check.result =
      again.winner === draw.winner &&
      sameList(again.out, draw.out) &&
      (!draw.drawn?.length || sameList(again.drawn, draw.drawn))
  } catch (error) {
    // Nothing a real draw could start from. Any other error is ours, not the ticket's.
    if (!(error instanceof RangeError)) throw error
    check.result = false
  }
  return check
}
