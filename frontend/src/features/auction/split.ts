/**
 * Split suggestions from a bid message (M1 design §7.3, SPEC "Bid queue"). Suggestions only:
 * the server validates the split. Supported:
 *   "30 Game A, 70 Game B"     amounts
 *   "25% Game A, 75% Game B"   percentages (largest-remainder rounding, Σ = bid amount)
 *   "Game A / Game B"          even split, the remainder to the first rows
 *   "50 #15"                   lot number 15
 * Rows are separated by "," ";" or new lines (a comma between digits is part of a number;
 * "/" splits rows that are not a lot name).
 * Rows without a number share what the numbered rows leave ("600 Hades II, rest Dune").
 * Names match lots case-insensitively by exact name.
 */
import { MaxSplitParts } from '@/shared/api/contract'

export interface SplitLot {
  id: string
  number: number
  name: string
}

export interface SplitRow {
  /** The row as written. */
  text: string
  /** The target as written (name or #number). */
  target: string
  lotId?: string
  /** Points for this row (derived for percent and even rows). */
  amount: number
  /** The percentage written, for percent rows. */
  percent?: number
  /** The row names its points ("30 Game A"); percent and "rest"/even rows do not. */
  pointsWritten?: true
}

const amountPattern = String.raw`\d{1,3}(?:[  ,.']\d{3})+|\d+`
const percentPattern = String.raw`\d{1,3}(?:[.,]\d{1,2})?`
const unitPattern = String.raw`(?:points?|pts?|баллов|балла|балл|б\.)(?=\s|$)`
const rowPattern = new RegExp(
  // The unit must end at a space or the end, so "100 Бэтмен" keeps its "Б"; an amount must be
  // followed by a space, a unit or the end, so "3D Pinball" is a name, not 3 points for "D Pinball".
  String.raw`^(?:(${percentPattern})\s*%|(${amountPattern})(?=\s|$|${unitPattern}))(?:\s*${unitPattern})?\s*(.*)$`,
  'iu',
)
// \b is ASCII-only in JS, so Cyrillic words end at a space or the end instead.
const fillerPattern = /^(?:(?:the\s+)?(?:rest|remainder)|остальное|остаток)(?=\s|$)\s*/iu
const prepositionPattern = /^(?:on|to|for|in|into|в|во|на|за)\s+/iu

/** The digits of a written amount; undefined when too long to be exact. */
function digits(text: string): number | undefined {
  const value = Number(text.replace(/[^\d]/g, ''))
  return Number.isSafeInteger(value) ? value : undefined
}

function cleanTarget(text: string): string {
  return text
    .trim()
    .replace(fillerPattern, '')
    .replace(prepositionPattern, '')
    .replace(/^[-–—:=>]+\s*/u, '')
    .trim()
}

function normalise(name: string): string {
  return name.trim().toLocaleLowerCase()
}

/** The lot a target refers to: "#15" by number, otherwise the exact name (any case). */
export function findLot(target: string, lots: readonly SplitLot[]): SplitLot | undefined {
  const byNumber = /^#\s*(\d+)$/.exec(target.trim())
  if (byNumber) return lots.find((lot) => lot.number === Number(byNumber[1]))
  const needle = normalise(target)
  if (!needle) return undefined
  return lots.find((lot) => normalise(lot.name) === needle)
}

function segments(message: string, lots: readonly SplitLot[]): string[] {
  const parts: string[] = []
  // A comma between two digits is a thousands or decimal separator ("1,000", "25,5%").
  for (const chunk of message.split(/[;\n\r]+|(?<!\d),|,(?!\d)/)) {
    const trimmed = chunk.trim()
    if (!trimmed) continue
    if (trimmed.includes('/') && !findLot(cleanTarget(trimmed), lots)) {
      for (const piece of trimmed.split('/')) if (piece.trim()) parts.push(piece.trim())
    } else {
      parts.push(trimmed)
    }
  }
  return parts
}

/**
 * Integer shares of `total` proportional to `weights`, summing to exactly `total`
 * (largest remainder; ties go to the earlier row).
 */
export function largestRemainder(weights: readonly number[], total: number): number[] {
  const sum = weights.reduce((s, w) => s + w, 0)
  if (sum <= 0 || total <= 0) return weights.map(() => 0)
  const raw = weights.map((w) => (w / sum) * total)
  const floors = raw.map(Math.floor)
  let left = total - floors.reduce((s, f) => s + f, 0)
  const order = raw
    .map((value, index) => ({ index, frac: value - Math.floor(value) }))
    .sort((a, b) => b.frac - a.frac || a.index - b.index)
  for (const { index } of order) {
    if (left <= 0) break
    floors[index] = (floors[index] ?? 0) + 1
    left -= 1
  }
  return floors
}

/**
 * Parses a percentage typed by the streamer ("25", "25.5", "25,5", "25 %"); undefined when it is
 * not a non-negative number.
 */
export function parsePercent(text: string): number | undefined {
  const trimmed = text.trim().replace(/\s*%$/u, '').replace(',', '.')
  if (!trimmed) return undefined
  const value = Number(trimmed)
  return Number.isFinite(value) && value >= 0 ? value : undefined
}

/**
 * Points as percentages with two decimals. A complete split (every row known, Σ = total) is
 * distributed with largest remainder so the percentages add up to exactly 100 and convert back
 * to the same points.
 */
export function toPercents(
  points: readonly (number | undefined)[],
  total: number,
): (number | undefined)[] {
  const known = points.every((p) => p !== undefined)
  const sum = points.reduce<number>((s, p) => s + (p ?? 0), 0)
  if (known && total > 0 && sum === total) {
    return largestRemainder(points as number[], 10_000).map((h) => h / 100)
  }
  return points.map((p) =>
    p === undefined ? undefined : Math.round((p / Math.max(1, total)) * 10_000) / 100,
  )
}

/** `count` equal percentages with two decimals adding up to exactly `of` (default 100). */
export function evenPercents(count: number, of = 100): number[] {
  return evenSplit(Math.round(of * 100), count).map((h) => h / 100)
}

/** Splits `total` evenly over `count` rows; the remainder goes to the first rows. */
export function evenSplit(total: number, count: number): number[] {
  if (count <= 0) return []
  const base = Math.floor(Math.max(0, total) / count)
  const extra = Math.max(0, total) - base * count
  return Array.from({ length: count }, (_, i) => base + (i < extra ? 1 : 0))
}

/** Parses a bid message into split rows (at most MaxSplitParts). */
export function parseSplit(
  message: string,
  bidAmount: number,
  lots: readonly SplitLot[],
): SplitRow[] {
  const parsed = segments(message ?? '', lots)
    .slice(0, MaxSplitParts)
    .map((text) => {
      // A row that is exactly a lot's name ("1917", "2077") is that lot, not an amount.
      const exact = findLot(cleanTarget(text), lots) ? undefined : rowPattern.exec(text)
      const percent = exact?.[1] !== undefined ? Number(exact[1].replace(',', '.')) : undefined
      const amount = exact?.[2] !== undefined ? digits(exact[2]) : undefined
      const match = percent !== undefined || amount !== undefined ? exact : null
      const target = cleanTarget(match ? (match[3] ?? '') : text)
      return { text, target, percent, amount }
    })
    .filter((row) => row.target || row.percent !== undefined || row.amount !== undefined)

  const percentRows = parsed.filter((row) => row.percent !== undefined)
  const percentSum = percentRows.reduce((s, row) => s + (row.percent ?? 0), 0)
  const allPercent = percentRows.length === parsed.length && parsed.length > 0
  const percentPoints =
    allPercent && Math.abs(percentSum - 100) < 1e-9
      ? largestRemainder(
          percentRows.map((row) => row.percent ?? 0),
          bidAmount,
        )
      : percentRows.map((row) => Math.floor(((row.percent ?? 0) * bidAmount) / 100))

  let p = 0
  const fixed = parsed.map((row) => {
    if (row.percent !== undefined) return percentPoints[p++] ?? 0
    return row.amount
  })
  const used = fixed.reduce<number>((s, value) => s + (value ?? 0), 0)
  const open = fixed.filter((value) => value === undefined).length
  const shares = evenSplit(bidAmount - used, open)
  let s = 0

  return parsed.map((row, index) => {
    const value = fixed[index] ?? shares[s++] ?? 0
    const lot = findLot(row.target, lots)
    const result: SplitRow = { text: row.text, target: row.target, amount: value }
    if (lot) result.lotId = lot.id
    if (row.percent !== undefined) result.percent = row.percent
    if (row.amount !== undefined) result.pointsWritten = true
    return result
  })
}

export type SplitProblem = 'rows' | 'tooMany' | 'lot' | 'duplicate' | 'amount' | 'sum'

/** Why a split cannot be applied yet (first problem), or undefined when it can. */
export function splitProblem(
  rows: readonly { lotId?: string; amount: number | undefined }[],
  bidAmount: number,
): SplitProblem | undefined {
  if (rows.length < 2) return 'rows'
  if (rows.length > MaxSplitParts) return 'tooMany'
  if (rows.some((row) => !row.lotId)) return 'lot'
  if (new Set(rows.map((row) => row.lotId)).size !== rows.length) return 'duplicate'
  if (
    rows.some((row) => row.amount === undefined || !Number.isInteger(row.amount) || row.amount < 1)
  )
    return 'amount'
  if (rows.reduce((s, row) => s + (row.amount ?? 0), 0) !== bidAmount) return 'sum'
  return undefined
}

export type SplitMode = 'points' | 'percent'

/**
 * The modes the split dialog offers, in order (the first is the default).
 *
 * - The bid's amount known, amounts shown: points and percent.
 * - Hide amounts on: percent only (points would show the amount).
 * - The amount unknown (a viewer without View amounts, m4-design §6.3): none. `queue.split`
 *   carries points per part (`SplitPart.amount`), and every mode, percent and even included,
 *   turns into points through the bid's amount; without it no part can be built.
 */
export function splitModes(amount: number | undefined, hideAmounts: boolean): SplitMode[] {
  if (amount === undefined) return []
  return hideAmounts ? ['percent'] : ['points', 'percent']
}
