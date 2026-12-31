/**
 * What the wheel shows: segments with a name and a colour per slot, from a spin, the auction's
 * lots or the own list. Built once per change (never per frame) and drawn by WheelCanvas.
 */
import type { Lot, Spin, WheelItem, WheelSlot } from '@/shared/api/contract'
import { layoutSegments, type Segment } from './geometry'

/** Order of the four wheel colours (design "3 · Wheel"): 1, 2, 4, 3, 1, 2, 4, 3, … */
const colourOrder = [1, 2, 4, 3] as const

/** The wheel colour (1..4, `--color-wheel-N`) of the n-th segment round the wheel (0-based). */
export function colourOf(index: number): number {
  return colourOrder[((index % 4) + 4) % 4] ?? 1
}

/**
 * Colours of `count` segments in drawing order such that no two neighbours match, including
 * the last and the first (QA BUG-03: colouring by lot put equal colours side by side once
 * dividing spread the pieces, or when lot numbers had gaps). The pieces of a divided lot may
 * differ; the slot list shows each lot's first piece.
 */
export function segmentColours(count: number): number[] {
  const out = Array.from({ length: count }, (_, i) => colourOf(i))
  if (count > 2 && out[count - 1] === out[0]) {
    const avoid = new Set([out[count - 2], out[0]])
    out[count - 1] = [1, 2, 3, 4].find((c) => !avoid.has(c)) ?? 1
  }
  return out
}

export interface WheelSlotView {
  /** Lot id (auction) or "" (own list). */
  key: string
  /** Display name ("" when the lot is gone; the views show "—"). */
  name: string
  weight: number
  /** Colour of the slot's first segment: 1..4 → `--color-wheel-N` / `--color-on-wheel-N`. */
  colour: number
}

export interface WheelModel {
  slots: WheelSlotView[]
  segments: Segment[]
  /** Colour (1..4) of each segment, neighbours always different. */
  colours: number[]
  total: number
  /** Changes whenever anything drawn changes (names, colours, layout). */
  signature: string
}

type SlotInput = Omit<WheelSlotView, 'colour'>

function signatureOf(slots: WheelSlotView[], segments: Segment[]): string {
  let text = `${slots.length}|${segments.length}`
  for (const slot of slots) text += `|${slot.name}\u0000${slot.colour}`
  for (const segment of segments) text += `|${segment.slot}:${segment.len}`
  return text
}

function modelOf(input: SlotInput[], segments: Segment[], total?: number): WheelModel {
  const colours = segmentColours(segments.length)
  const first = new Map<number, number>()
  segments.forEach((segment, i) => {
    if (!first.has(segment.slot)) first.set(segment.slot, colours[i] ?? 1)
  })
  const slots = input.map((slot, i) => ({ ...slot, colour: first.get(i) ?? colourOf(i) }))
  return {
    slots,
    segments,
    colours,
    total: total ?? slots.reduce((sum, slot) => sum + slot.weight, 0),
    signature: signatureOf(slots, segments),
  }
}

export const emptyModel: WheelModel = {
  slots: [],
  segments: [],
  colours: [],
  total: 0,
  signature: '0|0',
}

/**
 * The auction wheel at rest: lots with an effective amount that were not taken off the wheel, in
 * table (server) order.
 */
export function lotsModel(
  lots: readonly Lot[],
  dividing: number,
  off: readonly string[] = [],
): WheelModel {
  const slots = lots
    .filter((lot) => lot.effective > 0 && !off.includes(lot.id))
    .map((lot) => ({ key: lot.id, name: lot.name, weight: lot.effective }))
  return modelOf(
    slots,
    layoutSegments(
      slots.map((s) => s.weight),
      dividing,
    ),
  )
}

/** The own list at rest. */
export function itemsModel(items: readonly WheelItem[], dividing: number): WheelModel {
  const slots = items.map((item) => ({ key: '', name: item.name, weight: item.amount }))
  return modelOf(
    slots,
    layoutSegments(
      slots.map((s) => s.weight),
      dividing,
    ),
  )
}

/** A game's wheel between two rounds (`nextWheel`); `nameOf` gives a lot's current name. */
export function gameModel(
  wheel: readonly WheelSlot[],
  dividing: number,
  nameOf: (slot: WheelSlot) => string,
): WheelModel {
  const slots = wheel.map((slot) => ({ key: slot.key, name: nameOf(slot), weight: slot.weight }))
  return modelOf(
    slots,
    layoutSegments(
      slots.map((s) => s.weight),
      dividing,
    ),
  )
}

/**
 * A spin's wheel: exactly the slots and segments the server drew. Auction slots take the lot's
 * current name (a renamed lot shows its new name; a deleted one shows "—").
 */
export function spinModel(spin: Spin, lotById?: (id: string) => Lot | undefined): WheelModel {
  const slots = spin.slots.map((slot) => {
    const lot = slot.key && lotById ? lotById(slot.key) : undefined
    // Auction slots carry no names: the lot's current name, "" once it is deleted.
    return { key: slot.key, name: lot?.name ?? slot.name ?? '', weight: slot.weight }
  })
  return modelOf(slots, spin.segments, spin.total)
}

/** Chance (0..100) of a weight in a pool. */
export function percentOf(weight: number, total: number): number {
  return total > 0 ? (weight / total) * 100 : 0
}
