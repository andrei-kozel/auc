/**
 * Parses a whole-number amount typed by a person or found in a file: "1500", "1 500",
 * "1,500", "1.500", "1'500", "+300", "−200". Grouping separators are accepted only in
 * groups of three, so "1.5" or "12,34" are rejected rather than misread. Returns undefined
 * when the text is not a whole number.
 */
export function parseAmount(text: string): number | undefined {
  // A grouping "," or "." next to a space is a list, not a number ("7, 100", "1 ,000").
  if (/[.,]\s|\s[.,]/u.test(text.trim())) return undefined
  let value = text
    .trim()
    .replace(/[\s  _']/g, '')
    .replace(/[’]/g, '')
  let sign = 1
  if (/^[-−]/.test(value)) {
    sign = -1
    value = value.slice(1)
  } else if (value.startsWith('+')) {
    value = value.slice(1)
  }
  // One grouping separator throughout: "1,000,000" or "1.000.000", never "1,000.000".
  if (/^\d{1,3}([.,])\d{3}(?:\1\d{3})*$/.test(value)) value = value.replace(/[.,]/g, '')
  if (!/^\d+$/.test(value)) return undefined
  const result = sign * Number(value)
  if (!Number.isSafeInteger(result)) return undefined
  return result === 0 ? 0 : result // "-0" is 0
}

/**
 * Parses a duration typed on the timer: "1:30" (m:ss), "1:02:03" (h:mm:ss) or a bare number
 * of minutes ("5"). Returns milliseconds, or undefined.
 */
export function parseDuration(text: string): number | undefined {
  const value = text.trim()
  const safe = (ms: number) => (Number.isSafeInteger(ms) ? ms : undefined)
  if (/^\d+$/.test(value)) return safe(Number(value) * 60_000)
  const parts = value.split(':')
  if (parts.length < 2 || parts.length > 3) return undefined
  if (!parts.every((part) => /^\d+$/.test(part))) return undefined
  const numbers = parts.map(Number)
  const [a = 0, b = 0, c] = numbers
  if (c === undefined) {
    if (b > 59) return undefined
    return safe((a * 60 + b) * 1000)
  }
  if (b > 59 || c > 59) return undefined
  return safe((a * 3600 + b * 60 + c) * 1000)
}
