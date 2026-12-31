/**
 * Lot tables as files (M1 design §8.3): the exported .json (`LotsFile`), a pasted list (one lot
 * per line, `name` or `name,amount`) and CSV (RFC 4180, optional header, chosen name and cost
 * columns). Pure functions; the server validates again when the lots are saved or loaded.
 */
import {
  LotsFileFormat,
  LotsFileVersion,
  MaxBidAmount,
  MaxBidsPerAuction,
  type Link,
  type LotsFile,
  type SavedLot,
} from '@/shared/api/contract'
import { parseAmount } from '@/shared/lib/amount'
import { cleanName } from '@/shared/lib/cleanName'

// ── export ──

export function toLotsFile(
  table: { name: string; auctionType: string; typeLabel?: string; lots: SavedLot[] },
  now: Date = new Date(),
): LotsFile {
  const file: LotsFile = {
    format: LotsFileFormat,
    version: LotsFileVersion,
    exportedAt: now.toISOString(),
    name: table.name,
    auctionType: table.auctionType,
    lots: table.lots,
  }
  if (table.typeLabel) file.typeLabel = table.typeLabel
  return file
}

/** `auc-lots-{slug}-{yyyy-mm-dd}.json` */
export function lotsFileName(name: string, now: Date = new Date()): string {
  const slug =
    name
      .normalize('NFKD')
      .replace(/[̀-ͯ]/g, '')
      .toLowerCase()
      .replace(/[^\p{L}\p{N}]+/gu, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 60) || 'auction'
  const pad = (n: number) => String(n).padStart(2, '0')
  const date = `${now.getFullYear()}-${pad(now.getMonth() + 1)}-${pad(now.getDate())}`
  return `auc-lots-${slug}-${date}.json`
}

/** Saves a text file through the browser's download. */
export function downloadText(fileName: string, text: string, type = 'application/json'): void {
  const url = URL.createObjectURL(new Blob([text], { type }))
  const link = document.createElement('a')
  link.href = url
  link.download = fileName
  link.rel = 'noopener'
  document.body.append(link)
  link.click()
  link.remove()
  // Some browsers start reading the blob only after click() returns: revoking at once can cancel
  // the download. A minute is plenty and the blob is small.
  setTimeout(() => URL.revokeObjectURL(url), 60_000)
}

// ── import ──

/** A problem with one line/row (1-based) or with the whole input. */
export interface ImportIssue {
  line?: number
  code:
    | 'json'
    | 'format'
    | 'version'
    | 'shape'
    | 'name'
    | 'amount'
    | 'empty'
    | 'columns'
    | 'link'
    | 'locked'
    | 'tooBig'
  /** A warning: the lot was kept (e.g. a non-http link dropped). */
  warning?: boolean
}

/** Largest file or pasted text the importer reads (bytes / UTF-16 units). */
export const MaxImportBytes = 2 * 1024 * 1024

/** As the server (auction.cleanLinks): at most 10 links per lot, URLs of at most 2,048 bytes. */
export const MaxLinksPerLot = 10
const MaxLinkUrlBytes = 2048
const linkKindPattern = /^[a-z0-9_-]{1,32}$/
/** Control characters, whitespace and bidi overrides/isolates, which the server refuses in URLs. */
const unsafeUrlChars = /[\p{Cc}\s\u202A-\u202E\u2066-\u2069]/u
const utf8 = new TextEncoder()

/** Only absolute http(s) links with a host are kept from imported files (as the server). */
export function isWebLink(url: string): boolean {
  if (!url || unsafeUrlChars.test(url) || utf8.encode(url).length > MaxLinkUrlBytes) return false
  try {
    const parsed = new URL(url)
    return (parsed.protocol === 'https:' || parsed.protocol === 'http:') && parsed.hostname !== ''
  } catch {
    return false
  }
}

function validLink(value: unknown): value is Link {
  if (typeof value !== 'object' || value === null) return false
  const link = value as Partial<Link>
  return (
    typeof link.kind === 'string' &&
    linkKindPattern.test(link.kind) &&
    typeof link.url === 'string' &&
    isWebLink(link.url)
  )
}

export interface ImportResult {
  lots: SavedLot[]
  issues: ImportIssue[]
  /** From a LotsFile: its name and type. */
  name?: string
  auctionType?: string
  typeLabel?: string
}

/** What an import is checked against; the server checks the same again. */
export interface ImportLimits {
  /** The auction's bid cap (`limits.maxBids`); the default config's when unknown. */
  maxBids?: number
  /** Locked basis points already in the table the lots are added to (append). */
  lockedBase?: number
}

/**
 * A lot amount the server accepts in a saved table: at most MaxBids × MaxBidAmount (domain
 * ValidateSavedLots), since it is split into bids of at most MaxBidAmount.
 */
function validAmount(value: number | undefined, limits: ImportLimits = {}): value is number {
  const max = (limits.maxBids ?? MaxBidsPerAuction) * MaxBidAmount
  return value !== undefined && Number.isSafeInteger(value) && value >= 0 && value <= max
}

/** Bid records the server creates for these lots: one per MaxBidAmount (or part) of each. */
export function bidsNeeded(lots: readonly SavedLot[]): number {
  return lots.reduce((n, lot) => n + Math.ceil(Math.max(0, lot.amount) / MaxBidAmount), 0)
}

function savedLot(
  value: unknown,
  limits: ImportLimits,
): { lot: SavedLot; droppedLinks: number } | ImportIssue['code'] {
  if (typeof value !== 'object' || value === null) return 'shape'
  const raw = value as Record<string, unknown>
  const name = cleanName(raw.name)
  if (!name) return 'name'
  const amount = raw.amount === undefined ? 0 : raw.amount
  if (typeof amount !== 'number' || !validAmount(amount, limits)) return 'amount'
  const lot: SavedLot = { name, amount }
  let droppedLinks = 0
  if (typeof raw.type === 'string' && raw.type) lot.type = raw.type
  if (Array.isArray(raw.links)) {
    const links = raw.links
      .filter(validLink)
      .slice(0, MaxLinksPerLot)
      .map((l) => ({ kind: l.kind, url: l.url }))
    droppedLinks = raw.links.length - links.length
    if (links.length) lot.links = links
  }
  if (raw.pinned === true) lot.pinned = true
  if (
    typeof raw.lockedBp === 'number' &&
    Number.isInteger(raw.lockedBp) &&
    raw.lockedBp >= 1 &&
    raw.lockedBp <= 9999
  )
    lot.lockedBp = raw.lockedBp
  return { lot, droppedLinks }
}

/** Parses an exported `auc.lots` file. Unknown format or version → an issue, no lots. */
export function parseLotsFile(text: string, limits: ImportLimits = {}): ImportResult {
  let data: unknown
  try {
    data = JSON.parse(text)
  } catch {
    return { lots: [], issues: [{ code: 'json' }] }
  }
  if (typeof data !== 'object' || data === null) return { lots: [], issues: [{ code: 'format' }] }
  const file = data as Partial<LotsFile>
  if (file.format !== LotsFileFormat) return { lots: [], issues: [{ code: 'format' }] }
  if (file.version !== LotsFileVersion) return { lots: [], issues: [{ code: 'version' }] }
  if (!Array.isArray(file.lots)) return { lots: [], issues: [{ code: 'shape' }] }
  const lots: SavedLot[] = []
  const issues: ImportIssue[] = []
  /** Locked shares must add up to less than 100 % (10,000 bp), as the server checks. */
  let lockedSum = limits.lockedBase ?? 0
  file.lots.forEach((value, index) => {
    const parsed = savedLot(value, limits)
    if (typeof parsed === 'string') {
      issues.push({ line: index + 1, code: parsed })
      return
    }
    const { lot } = parsed
    if (lot.lockedBp !== undefined) {
      if (lockedSum + lot.lockedBp >= 10_000) {
        delete lot.lockedBp
        issues.push({ line: index + 1, code: 'locked', warning: true })
      } else {
        lockedSum += lot.lockedBp
      }
    }
    lots.push(lot)
    if (parsed.droppedLinks > 0) issues.push({ line: index + 1, code: 'link', warning: true })
  })
  if (lots.length === 0 && issues.length === 0) issues.push({ code: 'empty' })
  const result: ImportResult = { lots, issues }
  // The table's name goes along as the source's name: the server refuses the same characters there.
  const tableName = cleanName(file.name, Infinity)
  if (tableName) result.name = tableName
  if (typeof file.auctionType === 'string') result.auctionType = file.auctionType
  if (typeof file.typeLabel === 'string' && file.typeLabel) result.typeLabel = file.typeLabel
  return result
}

/** Text that is meant as a number: digits with grouping separators or a sign, nothing else. */
const numberLike = /^[\s\d.,'’+\-−]*\d[\s\d.,'’+\-−]*$/u

/**
 * Splits `name<sep>amount` at the first separator followed by nothing but one number, so the
 * amount may use "," as a thousands separator ("Hades, 1,000" → Hades, 1000) and the name may
 * contain separators and numbers ("Warhammer 40,000, 500", "Final Fantasy VII, 7, 100").
 * A comma between two digits belongs to a number, never splits; a tail that still holds a
 * separator followed by a space is more list, not one amount. `amount` is null when the line has
 * no amount, and undefined when it ends in a number that is not a valid amount.
 */
function splitListLine(line: string): { name: string; amount: number | null | undefined } {
  const digit = (ch: string | undefined) => ch !== undefined && ch >= '0' && ch <= '9'
  for (let i = 0; i < line.length; i++) {
    const ch = line[i]
    if (ch !== ',' && ch !== ';' && ch !== '\t') continue
    if (ch === ',' && digit(line[i - 1]) && digit(line[i + 1])) continue
    const tail = line.slice(i + 1).trim()
    if (/[,;\t]\s|\t/u.test(tail)) continue
    if (numberLike.test(tail)) return { name: line.slice(0, i), amount: parseAmount(tail) }
  }
  return { name: line, amount: null }
}

/**
 * A pasted list: one lot per line, `name` or `name,amount` (also `name;amount` or a tab).
 * The amount may use thousands separators; a line without one is a name ("Hades, Part II"
 * stays one name) worth 0. A line ending in a number that is not a valid amount is refused
 * rather than imported with the number in its name.
 */
export function parseLotList(text: string, limits: ImportLimits = {}): ImportResult {
  const lots: SavedLot[] = []
  const issues: ImportIssue[] = []
  text.split(/\r?\n/).forEach((raw, index) => {
    const line = raw.trim()
    if (!line) return
    const split = splitListLine(line)
    if (split.amount === undefined) {
      issues.push({ line: index + 1, code: 'amount' })
      return
    }
    const name = split.name
    const amount = split.amount ?? 0
    const clean = cleanName(name)
    if (!clean) issues.push({ line: index + 1, code: 'name' })
    else if (!validAmount(amount, limits)) issues.push({ line: index + 1, code: 'amount' })
    else lots.push({ name: clean, amount })
  })
  if (lots.length === 0 && issues.length === 0) issues.push({ code: 'empty' })
  return { lots, issues }
}

/** The likely CSV delimiter of the first line: comma, semicolon (spreadsheets in many locales) or tab. */
export function detectDelimiter(text: string): string {
  const first = text.split(/\r?\n/, 1)[0] ?? ''
  let inQuotes = false
  const counts: Record<string, number> = { ',': 0, ';': 0, '\t': 0 }
  for (const ch of first) {
    if (ch === '"') inQuotes = !inQuotes
    else if (!inQuotes && ch in counts) counts[ch] = (counts[ch] ?? 0) + 1
  }
  const [best, count] = Object.entries(counts).sort((a, b) => b[1] - a[1])[0] ?? [',', 0]
  return count > 0 ? best : ','
}

/** RFC 4180 CSV → rows of fields (quoted fields, "" escapes, CRLF or LF, a trailing newline). */
export function parseCsv(text: string, delimiter = detectDelimiter(text)): string[][] {
  const rows: string[][] = []
  let row: string[] = []
  let field = ''
  let quoted = false
  let i = 0
  const input = text.replace(/^﻿/, '')
  while (i < input.length) {
    const ch = input[i]
    if (quoted) {
      if (ch === '"') {
        if (input[i + 1] === '"') {
          field += '"'
          i += 2
          continue
        }
        quoted = false
      } else {
        field += ch
      }
      i += 1
      continue
    }
    if (ch === '"' && field === '') {
      quoted = true
    } else if (ch === delimiter) {
      row.push(field)
      field = ''
    } else if (ch === '\n' || ch === '\r') {
      row.push(field)
      rows.push(row)
      row = []
      field = ''
      if (ch === '\r' && input[i + 1] === '\n') i += 1
    } else {
      field += ch
    }
    i += 1
  }
  if (field !== '' || row.length > 0) {
    row.push(field)
    rows.push(row)
  }
  return rows.filter((r) => r.some((cell) => cell.trim() !== ''))
}

/** Guesses whether the first CSV row is a header: its cost cell is not a number but later ones are. */
export function looksLikeHeader(rows: string[][], costColumn: number | null): boolean {
  if (rows.length < 2) return false
  if (costColumn === null) return false
  const first = rows[0]?.[costColumn] ?? ''
  const second = rows[1]?.[costColumn] ?? ''
  return parseAmount(first) === undefined && parseAmount(second) !== undefined
}

/** Words of a header cell, most telling first: "Amount" wins over "Bids" (en and ru). */
const amountWords =
  'amount sum total cost points price score value pts bid bids сумма сумму итого всего стоимость баллы баллов очки цена ставка ставки'.split(
    ' ',
  )
const nameWords =
  'name title lot game item movie film название наименование имя лот игра фильм'.split(' ')
const idWords = 'id uuid no nr num number index row № # номер ид код'.split(' ')

function wordsOf(cell: string | undefined): string[] {
  return (cell ?? '').toLowerCase().match(/[\p{L}\p{N}]+|[№#]/gu) ?? []
}

/** The column whose header has one of `words` (the earliest word wins) and none of `not`. */
function columnNamed(header: string[][], words: string[], not: string[]): number {
  for (const word of words) {
    const index = header.findIndex(
      (cell) => cell.includes(word) && !cell.some((other) => not.includes(other)),
    )
    if (index !== -1) return index
  }
  return -1
}

export interface CsvColumns {
  nameColumn: number
  /** null: no column of amounts. */
  costColumn: number | null
  header: boolean
}

/**
 * The columns a CSV most likely means. A header that names them decides (`id;name;amount`);
 * otherwise the amount is the last column of numbers and the name the first of text. A column
 * whose header calls it an id or a number is never taken for the amount.
 */
export function guessCsvColumns(rows: string[][]): CsvColumns {
  const last = rows[rows.length - 1] ?? []
  const isNumber = (cell: string) => /^\s*\d[\d\s.,']*$/.test(cell)
  // A first row with a number in it holds a lot, whatever its name is ("Total War;300").
  const first = rows.length > 1 && !rows[0]?.some(isNumber) ? (rows[0] ?? []) : []
  const header = first.map(wordsOf)
  const isId = (index: number) => !!header[index]?.some((word) => idWords.includes(word))

  const namedCost = columnNamed(header, amountWords, idWords)
  const numbers = last.map((cell, index) => isNumber(cell) && !isId(index))
  const cost = namedCost !== -1 ? namedCost : numbers.lastIndexOf(true)

  const others = header.map((cell, index) => (index === cost ? [] : cell))
  const namedName = columnNamed(others, nameWords, idWords)
  const text = last.findIndex((cell, index) => index !== cost && !isId(index) && !isNumber(cell))
  const costColumn = cost === -1 ? null : cost
  return {
    nameColumn: namedName !== -1 ? namedName : Math.max(text, 0),
    costColumn,
    // Two known names make a header even where the amounts below it are no numbers.
    header:
      looksLikeHeader(rows, costColumn) ||
      [namedCost !== -1, namedName !== -1, header.some((_, i) => isId(i))].filter(Boolean).length >=
        2,
  }
}

/**
 * Lots from CSV rows: the name column and an optional cost column (null = amount 0).
 * Costs accept spaces and thousands separators; an empty cost is 0.
 */
export function csvToLots(
  rows: string[][],
  options: { nameColumn: number; costColumn: number | null; header: boolean } & ImportLimits,
): ImportResult {
  const lots: SavedLot[] = []
  const issues: ImportIssue[] = []
  const start = options.header ? 1 : 0
  for (let index = start; index < rows.length; index++) {
    const row = rows[index] ?? []
    const name = cleanName(row[options.nameColumn])
    const rawCost = options.costColumn === null ? '' : (row[options.costColumn] ?? '').trim()
    const amount = rawCost === '' ? 0 : parseAmount(rawCost)
    if (!name) issues.push({ line: index + 1, code: 'name' })
    else if (!validAmount(amount, options)) issues.push({ line: index + 1, code: 'amount' })
    else lots.push({ name, amount })
  }
  if (lots.length === 0 && issues.length === 0) issues.push({ code: 'empty' })
  return { lots, issues }
}
