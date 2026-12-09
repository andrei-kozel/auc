/**
 * Date ranges of the dashboard (m5-design §5.2). The page works in whole local days; the API
 * takes RFC 3339 instants (`from` inclusive, `to` exclusive, normally local midnights) and an
 * IANA zone for bucketing.
 */

export type RangePreset = '30d' | '90d' | 'year' | 'custom'
export type Bucket = 'week' | 'month'

/** The server refuses `to − from` over 366 days. */
export const MaxRangeDays = 366

/** A range in local days, both ends included (what the date inputs show). */
export interface DayRange {
  from: string
  to: string
}

/** What every dashboard request is computed for. */
export interface DashboardFilter {
  /** RFC 3339 instants: local midnight of `DayRange.from`, local midnight after `DayRange.to`. */
  from: string
  to: string
  tz: string
  /** Auction type; `''` for all. */
  type: string
  /** Set on a moderator's dashboard (`?streamer=`). */
  streamer?: string
}

/** `YYYY-MM-DD` of a date in the browser's zone. */
export function isoDay(date: Date): string {
  const y = date.getFullYear()
  const m = String(date.getMonth() + 1).padStart(2, '0')
  const d = String(date.getDate()).padStart(2, '0')
  return `${y}-${m}-${d}`
}

/** A local date from `YYYY-MM-DD` (undefined when it does not parse). */
export function parseDay(day: string): Date | undefined {
  const match = /^(\d{4})-(\d{2})-(\d{2})$/.exec(day)
  if (!match) return undefined
  const date = new Date(Number(match[1]), Number(match[2]) - 1, Number(match[3]))
  return isoDay(date) === day ? date : undefined
}

function addDays(date: Date, days: number): Date {
  return new Date(date.getFullYear(), date.getMonth(), date.getDate() + days)
}

/** The days a preset covers, ending today. */
export function presetDays(preset: Exclude<RangePreset, 'custom'>, now = new Date()): DayRange {
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate())
  if (preset === 'year')
    return { from: isoDay(new Date(today.getFullYear(), 0, 1)), to: isoDay(today) }
  return { from: isoDay(addDays(today, preset === '30d' ? -29 : -89)), to: isoDay(today) }
}

/** Calendar days in a range, both ends included; NaN when a day does not parse. */
export function rangeLength(range: DayRange): number {
  const from = parseDay(range.from)
  const to = parseDay(range.to)
  if (!from || !to) return Number.NaN
  return (
    Math.round(
      (Date.UTC(to.getFullYear(), to.getMonth(), to.getDate()) -
        Date.UTC(from.getFullYear(), from.getMonth(), from.getDate())) /
        86_400_000,
    ) + 1
  )
}

export type RangeProblem = 'invalid' | 'order' | 'tooLong'

/** Why a custom range cannot be sent, or undefined when it can. */
export function rangeProblem(range: DayRange): RangeProblem | undefined {
  const days = rangeLength(range)
  if (Number.isNaN(days)) return 'invalid'
  if (days < 1) return 'order'
  if (days > MaxRangeDays) return 'tooLong'
  return undefined
}

/** The browser's IANA zone ("UTC" when the runtime does not say). */
export function browserZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

/** The request filter of a valid day range. */
export function toFilter(range: DayRange, type: string, streamer?: string): DashboardFilter {
  const from = parseDay(range.from)!
  const to = addDays(parseDay(range.to)!, 1)
  return {
    from: from.toISOString(),
    to: to.toISOString(),
    tz: browserZone(),
    type,
    ...(streamer ? { streamer } : {}),
  }
}
