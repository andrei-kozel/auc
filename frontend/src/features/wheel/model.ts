/**
 * What the wheel shows: segments with a name and a colour per slot, from a spin, the auction's
 * lots or the own list. Built once per change (never per frame) and drawn by WheelCanvas.
 */
import type { Lot, Spin, WheelItem } from '@/shared/api/contract'
import { layoutSegments, type Segment } from './geometry'

/** Order of the four wheel colours (design "3 · Wheel"): 1, 2, 4, 3, 1, 2, 4, 3, … */
const colourOrder = [1, 2, 4, 3] as const

/** The wheel colour (1..4, `--color-wheel-N`) of the n-th lot or item (0-based). */
export function colourOf(index: number): number {
  return colourOrder[((index % 4) + 4) % 4] ?? 1
}

export interface WheelSlotView {
  /** Lot id (auction) or "" (own list). */
  key: string
  /** Display name ("" when the lot is gone; the views show "—"). */
  name: string
  weight: number
  /** 1..4 → `--color-wheel-N` / `--color-on-wheel-N`. */
  colour: number
}

export interface WheelModel {
  slots: WheelSlotView[]
  segments: Segment[]
  total: number
  /** Changes whenever anything drawn changes (names, colours, layout). */
  signature: string
}

function signatureOf(slots: WheelSlotView[], segments: Segment[]): string {
  let text = `${slots.length}|${segments.length}`
  for (const slot of slots) text += `|${slot.name}\u0000${slot.colour}`
  for (const segment of segments) text += `|${segment.slot}:${segment.len}`
  return text
}

function modelOf(slots: WheelSlotView[], segments: Segment[]): WheelModel {
  const total = slots.reduce((sum, slot) => sum + slot.weight, 0)
  return { slots, segments, total, signature: signatureOf(slots, segments) }
}

export const emptyModel: WheelModel = { slots: [], segments: [], total: 0, signature: '0|0' }

/** The auction wheel at rest: lots with an effective amount, in table (server) order. */
export function lotsModel(lots: readonly Lot[], dividing: number): WheelModel {
  const slots = lots
    .filter((lot) => lot.effective > 0)
    .map((lot) => ({
      key: lot.id,
      name: lot.name,
      weight: lot.effective,
      colour: colourOf(lot.number - 1),
    }))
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
  const slots = items.map((item, index) => ({
    key: '',
    name: item.name,
    weight: item.amount,
    colour: colourOf(index),
  }))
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
 * current name and number (a renamed lot shows its new name; a deleted one its stored name).
 */
export function spinModel(spin: Spin, lotById?: (id: string) => Lot | undefined): WheelModel {
  const slots = spin.slots.map((slot, index) => {
    const lot = slot.key && lotById ? lotById(slot.key) : undefined
    return {
      key: slot.key,
      // Auction slots carry no names: the lot's current name, "" once it is deleted.
      name: lot?.name ?? slot.name ?? '',
      weight: slot.weight,
      colour: colourOf(lot ? lot.number - 1 : index),
    }
  })
  return { ...modelOf(slots, spin.segments), total: spin.total }
}

/** Chance (0..100) of a weight in a pool. */
export function percentOf(weight: number, total: number): number {
  return total > 0 ? (weight / total) * 100 : 0
}
