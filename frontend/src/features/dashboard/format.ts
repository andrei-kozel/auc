/** Formatting helpers of the dashboard (pure). */

/** Minor units as received (`MoneyTotal.amount`) in the currency's own decimals. */
export function formatMoney(minor: number, currency: string, locale: string): string {
  try {
    const format = new Intl.NumberFormat(locale, { style: 'currency', currency })
    const digits = format.resolvedOptions().maximumFractionDigits ?? 2
    return format.format(minor / 10 ** digits)
  } catch {
    return `${minor} ${currency}`
  }
}

/** A local `YYYY-MM-DD` as a Date at local midnight (for display only). */
export function dayDate(day: string): Date {
  const [y, m, d] = day.split('-').map(Number)
  return new Date(y ?? 1970, (m ?? 1) - 1, d ?? 1)
}

/** Weekday names, Monday first, in `locale` (`long` or `short`). */
export function weekdayNames(locale: string, width: 'long' | 'short'): string[] {
  const format = new Intl.DateTimeFormat(locale, { weekday: width })
  // 2024-01-01 was a Monday.
  return Array.from({ length: 7 }, (_, i) => format.format(new Date(2024, 0, 1 + i)))
}

/** Short bucket label: "16 Nov" for a week, "Nov 2026" for a month. */
export function bucketLabel(start: string, bucket: 'week' | 'month', locale: string): string {
  const date = dayDate(start)
  return bucket === 'month'
    ? new Intl.DateTimeFormat(locale, { month: 'short', year: 'numeric' }).format(date)
    : new Intl.DateTimeFormat(locale, { day: 'numeric', month: 'short' }).format(date)
}
