import type { Winner } from '@/shared/api/contract'

/**
 * A winner's chances (m2-design §2.1): its own `effective / poolTotal` and that of any lot at or
 * below it `atOrBelow / poolTotal`, in percent. Null when the pool is unknown (ended before M2,
 * or without a winner).
 */
export function winnerChances(
  winner: Winner | undefined,
): { chance: number; atOrBelow: number } | null {
  if (!winner?.lotName || !winner.poolTotal || winner.poolTotal <= 0) return null
  return {
    chance: (winner.effective / winner.poolTotal) * 100,
    atOrBelow: ((winner.atOrBelow ?? 0) / winner.poolTotal) * 100,
  }
}
