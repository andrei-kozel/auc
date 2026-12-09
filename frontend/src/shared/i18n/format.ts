import { computed } from 'vue'
import { useI18n } from 'vue-i18n'

const cache = new Map<string, Intl.NumberFormat | Intl.DateTimeFormat>()

function numberFormat(locale: string, options: Intl.NumberFormatOptions): Intl.NumberFormat {
  const key = `n|${locale}|${JSON.stringify(options)}`
  let format = cache.get(key) as Intl.NumberFormat | undefined
  if (!format) {
    format = new Intl.NumberFormat(locale, options)
    cache.set(key, format)
  }
  return format
}

function dateFormat(locale: string, options: Intl.DateTimeFormatOptions): Intl.DateTimeFormat {
  const key = `d|${locale}|${JSON.stringify(options)}`
  let format = cache.get(key) as Intl.DateTimeFormat | undefined
  if (!format) {
    format = new Intl.DateTimeFormat(locale, options)
    cache.set(key, format)
  }
  return format
}

/** Whole numbers (amounts, counts) in the locale's grouping. */
export function formatNumber(value: number, locale: string): string {
  return numberFormat(locale, { maximumFractionDigits: 0 }).format(value)
}

/** A percentage with exactly two decimals (winning chance, SPEC). */
export function formatPercent(value: number, locale: string): string {
  return numberFormat(locale, { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(value)
}

/** What a date that cannot be read shows (Intl throws RangeError on an invalid Date). */
const unknownDate = '—'

function formatWith(
  value: string | number | Date,
  locale: string,
  options: Intl.DateTimeFormatOptions,
): string {
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? unknownDate : dateFormat(locale, options).format(date)
}

export function formatDate(value: string | number | Date, locale: string): string {
  return formatWith(value, locale, { dateStyle: 'medium' })
}

export function formatDateTime(value: string | number | Date, locale: string): string {
  return formatWith(value, locale, { dateStyle: 'medium', timeStyle: 'short' })
}

export function formatTime(value: string | number | Date, locale: string): string {
  return formatWith(value, locale, { timeStyle: 'short' })
}

const relativeUnits: [Intl.RelativeTimeFormatUnit, number][] = [
  ['day', 86_400_000],
  ['hour', 3_600_000],
  ['minute', 60_000],
]

/** "in 23 hours", "через 2 дня": the largest whole unit (minutes at least); past dates read "ago". */
export function formatRelative(
  value: string | number | Date,
  locale: string,
  now = Date.now(),
): string {
  const ms = new Date(value).getTime() - now
  if (Number.isNaN(ms)) return unknownDate
  const rtf = new Intl.RelativeTimeFormat(locale, { numeric: 'always' })
  const [unit, size] = relativeUnits.find(([, s]) => Math.abs(ms) >= s) ?? relativeUnits[2]!
  return rtf.format(Math.round(ms / size), unit)
}

/** What a hidden amount shows: always the same width. */
export const maskedAmount = '•••••'

export type CountKind =
  'lots' | 'bids' | 'bidRecords' | 'contributors' | 'moreProblems' | 'items' | 'rows'

/** Locale-aware formatters bound to the current UI language. */
export function useFormat() {
  const { locale, t } = useI18n({ useScope: 'global' })
  const current = computed(() => locale.value)
  return {
    num: (value: number) => formatNumber(value, current.value),
    pct: (value: number) => formatPercent(value, current.value),
    date: (value: string | number | Date) => formatDate(value, current.value),
    dateTime: (value: string | number | Date) => formatDateTime(value, current.value),
    time: (value: string | number | Date) => formatTime(value, current.value),
    relative: (value: string | number | Date, now?: number) =>
      formatRelative(value, current.value, now),
    /**
     * An amount, or a fixed-width mask when amounts are hidden (blind auctions): the mask must
     * not reveal how many digits the number has.
     */
    amount: (value: number, hidden?: boolean) =>
      hidden ? maskedAmount : formatNumber(value, current.value),
    /** "1 lot", "3 lots"; "1 лот", "3 лота", "5 лотов" (plural forms in messages.count). */
    count: (kind: CountKind, n: number) =>
      t(`count.${kind}`, { n: formatNumber(n, current.value) }, n),
  }
}
