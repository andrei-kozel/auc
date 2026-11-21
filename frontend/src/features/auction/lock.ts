/**
 * Converts a typed percentage ("25", "25.5", "25,55 %") to basis points for `lot.lock`
 * (M1 design §2.2: 1..9999). At most two decimals. Returns undefined when invalid.
 */
export function percentToBp(text: string): number | undefined {
  const value = text.trim().replace(/\s*%$/, '').replace(',', '.')
  if (!/^\d{1,2}(\.\d{1,2})?$/.test(value)) return undefined
  const bp = Math.round(Number(value) * 100)
  return bp >= 1 && bp <= 9999 ? bp : undefined
}

/** Basis points → a percentage string with up to two decimals ("25.5"). */
export function bpToPercent(bp: number): string {
  return String(bp / 100)
}

/** Σ locked bp of the other lots plus `bp` must stay below 10000 (checked by the server too). */
export function lockSumOk(otherLockedBp: number, bp: number): boolean {
  return otherLockedBp + bp < 10000
}
