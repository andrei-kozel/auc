/**
 * Own wheel list import (SPEC "Wheel", m2-design §5): pasted text or a `.txt`/`.csv` file, one
 * participant per line as `name,amount`; the amount defaults to 1. The server validates again
 * (`ValidateWheelItems`); this gives the streamer line-level feedback before saving.
 */
import { MaxBidAmount, MaxLotNameLength, MaxWheelItems, MaxWheelTotal } from '@/shared/api/contract'
import type { WheelItem } from '@/shared/api/contract'
import { parseAmount } from '@/shared/lib/amount'
import { hasControl } from './centreUrl'
import { detectDelimiter, parseCsv } from '@/features/auction/lotsFile'

/** Largest file or pasted text read (the PUT body limit is 1 MiB). */
export const MaxWheelImportBytes = 512 * 1024

export interface WheelImportIssue {
  /** 1-based line (or CSV row). */
  line: number
  code: 'name' | 'amount'
}

export interface WheelImportResult {
  items: WheelItem[]
  issues: WheelImportIssue[]
  /** Lines dropped because the list would exceed MaxWheelItems. */
  overflow: number
}

/**
 * Characters a name may not contain (lot-name rules, M1 §12): C0/C1 controls, bidi overrides and
 * isolates. Controls are checked by `hasControl`.
 */
const forbidden = /[\u202a-\u202e\u2066-\u2069]/
/** Invisible characters that do not count as a name on their own. */
const invisible = /[\s\u200b-\u200f\u2060\ufeff\u00ad]/g

/** A cleaned item name (trimmed, inner whitespace collapsed), or undefined when not allowed. */
export function cleanWheelName(value: string | undefined): string | undefined {
  if (value === undefined) return undefined
  // Line breaks inside a quoted CSV field become spaces; other controls are refused.
  const flat = value.replace(/[\t\r\n]+/g, ' ')
  if (hasControl(flat) || forbidden.test(flat)) return undefined
  const name = flat.trim().replace(/\s+/g, ' ')
  if (!name || !name.replace(invisible, '') || [...name].length > MaxLotNameLength) return undefined
  return name
}

export function validWheelAmount(value: number | undefined): value is number {
  return value !== undefined && Number.isSafeInteger(value) && value >= 1 && value <= MaxBidAmount
}

function unquote(text: string): string {
  const value = text.trim()
  if (value.length >= 2 && value.startsWith('"') && value.endsWith('"'))
    return value.slice(1, -1).replace(/""/g, '"')
  return value
}

class Collector {
  readonly items: WheelItem[] = []
  readonly issues: WheelImportIssue[] = []
  overflow = 0
  private total = 0

  constructor(private readonly room: number) {}

  add(line: number, rawName: string | undefined, rawAmount: string | undefined) {
    const name = cleanWheelName(rawName === undefined ? undefined : unquote(rawName))
    if (!name) {
      this.issues.push({ line, code: 'name' })
      return
    }
    const text = rawAmount?.trim() ?? ''
    const amount = text === '' ? 1 : parseAmount(text)
    if (!validWheelAmount(amount) || this.total + amount > MaxWheelTotal) {
      this.issues.push({ line, code: 'amount' })
      return
    }
    if (this.items.length >= this.room) {
      this.overflow += 1
      return
    }
    this.total += amount
    this.items.push({ name, amount })
  }

  result(): WheelImportResult {
    return { items: this.items, issues: this.issues, overflow: this.overflow }
  }
}

/**
 * Text of an imported file: UTF-8 when it is valid UTF-8, otherwise Windows-1251 (the usual
 * encoding of Russian spreadsheets saved as CSV), which the view mentions.
 */
export function decodeImportFile(buffer: ArrayBuffer): {
  text: string
  encoding: 'utf-8' | 'windows-1251'
} {
  try {
    return { text: new TextDecoder('utf-8', { fatal: true }).decode(buffer), encoding: 'utf-8' }
  } catch {
    return { text: new TextDecoder('windows-1251').decode(buffer), encoding: 'windows-1251' }
  }
}

/**
 * Pasted text or a `.txt` file: `name` or `name,amount` per line (also `;` or a tab). The
 * amount is what follows the last separator when it starts with a digit (a bad one is reported);
 * otherwise the whole line is the name ("Hades, Part II" stays one name with amount 1).
 */
export function parseWheelText(text: string, room = MaxWheelItems): WheelImportResult {
  const out = new Collector(room)
  text
    .replace(/^\ufeff/, '')
    .split(/\r\n|\r|\n/)
    .forEach((raw, index) => {
      const line = raw.trim()
      if (!line) return
      const match = /^(.*)[,;\t]\s*([^,;\t]*)$/.exec(line)
      const tail = (match?.[2] ?? '').trim()
      if (!match) out.add(index + 1, line, '')
      else if (tail === '') out.add(index + 1, match[1], '')
      // A last field that starts like a number is the amount, even when it is not a valid one
      // ("Bob,5.5", "Bob,1e3", "Bob,5 pts"): reported, never silently glued to the name.
      else if (/^[+\-−]?\d/.test(tail)) out.add(index + 1, match[1], tail)
      else out.add(index + 1, line, '')
    })
  return out.result()
}

/**
 * A `.csv` file: the first column is the name, the second (optional) the amount. Quoted fields
 * and `,`/`;`/tab delimiters are understood; a header row (amount column not a number while the
 * next row's is) is skipped.
 */
export function parseWheelCsv(text: string, room = MaxWheelItems): WheelImportResult {
  const rows = parseCsv(text, detectDelimiter(text))
  const out = new Collector(room)
  const header =
    rows.length > 1 &&
    parseAmount(rows[0]?.[1] ?? '') === undefined &&
    (rows[0]?.[1] ?? '').trim() !== '' &&
    parseAmount(rows[1]?.[1] ?? '') !== undefined
  rows.forEach((row, index) => {
    if (header && index === 0) return
    out.add(index + 1, row[0], row[1])
  })
  return out.result()
}

/** Chooses the parser by file name: `.csv` → CSV, anything else → lines. */
export function parseWheelFile(name: string, text: string, room = MaxWheelItems) {
  return /\.csv$/i.test(name) ? parseWheelCsv(text, room) : parseWheelText(text, room)
}
