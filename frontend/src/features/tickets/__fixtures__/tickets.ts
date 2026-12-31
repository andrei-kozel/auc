/** Tickets for tests: draws really made from their numbers, so the page's check passes. */
import type { WheelTicket } from '@/shared/api/generated/dto'
import { repeatDraw, seedHash } from '../verify'

export const seed = '0f1e2d3c4b5a69788796a5b4c3d2e1f00f1e2d3c4b5a69788796a5b4c3d2e1f0'
export const ticketSlots = [
  { key: 'l1', number: 1, name: 'Elden Ring', weight: '100' },
  { key: 'l2', number: 2, name: 'Hades II', weight: '200' },
  { key: 'l3', number: 3, name: 'Frieren', weight: '700' },
  { key: 'l4', number: 4, weight: '9007199254740993' },
]

/** A finished ticket whose result follows from its number. */
export async function drawnTicket(
  format: 'normal' | 'dropout' | 'dropoutClassic' | 'battle' = 'dropout',
  overrides: Partial<WheelTicket> = {},
): Promise<WheelTicket> {
  const slots = ticketSlots.map((s) => ({ key: s.key, weight: BigInt(s.weight) }))
  const drawn = await repeatDraw(seed, { format, group: 2, show: 10, slots })
  return {
    id: 't-2',
    n: 2,
    state: 'done',
    hash: (await seedHash(seed))!,
    seed,
    createdAt: '2026-12-09T19:00:00Z',
    draw: { format, group: 2, show: 10, slots: ticketSlots, ...drawn },
    tickets: [
      { id: 't-1', n: 1, state: 'cancelled' },
      { id: 't-2', n: 2, state: 'done' },
      { id: 't-3', n: 3, state: 'waiting' },
    ],
    ...overrides,
  }
}
