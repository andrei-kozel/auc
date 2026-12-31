/** How an auction's winner was found (`Winner.method`), as the screens tell it. */

type Translate = (key: string, named?: Record<string, unknown>) => string

/** The wheel picked the winner: with one spin, or with a game (M7). */
export function pickedByWheel(method: string): boolean {
  return method === 'wheel' || method === 'dropout' || method === 'battle'
}

/** A label for the method; one from a newer server reads as its raw value. */
export function methodText(method: string, t: Translate): string {
  return method === 'topBid' || pickedByWheel(method) ? t(`public.method.${method}`) : method
}
