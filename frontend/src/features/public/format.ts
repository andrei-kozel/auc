/** Small, pure formatting helpers of the public pages (no store, no I/O). */

type Translate = (key: string, named?: Record<string, unknown>) => string

/** "2 h 10 min", "55 min", "< 1 min": wall clock from creation to end (PD5-25). */
export function durationText(ms: number, t: Translate): string {
  const minutes = Math.floor(Math.max(0, ms) / 60_000)
  if (minutes < 1) return t('public.duration.underMinute')
  const h = Math.floor(minutes / 60)
  const m = minutes % 60
  if (h === 0) return t('public.duration.minutes', { m })
  return m === 0 ? t('public.duration.hours', { h }) : t('public.duration.hoursMinutes', { h, m })
}

/** Basis points as a percentage number (5400 → 54) for `useFormat().pct`. */
export function bpToPercent(bp: number): number {
  return bp / 100
}

/** `topBid` | `wheel` → a label; anything else (a future method) reads as its raw value. */
export function methodText(method: string, t: Translate): string {
  if (method === 'wheel') return t('public.method.wheel')
  if (method === 'topBid') return t('public.method.topBid')
  return method
}

/** Today's date in the browser's zone as `YYYY-MM-DD` (date inputs and the API's `from`/`to`). */
export function isoDay(date: Date): string {
  const y = date.getFullYear()
  const m = String(date.getMonth() + 1).padStart(2, '0')
  const d = String(date.getDate()).padStart(2, '0')
  return `${y}-${m}-${d}`
}

/** Days from `from` to `to` (both `YYYY-MM-DD`); NaN when either is not a date. */
export function daysBetween(from: string, to: string): number {
  return (Date.parse(`${to}T00:00:00Z`) - Date.parse(`${from}T00:00:00Z`)) / 86_400_000
}

/** The server refuses longer date ranges (m5-design §3.1). */
export const MaxRangeDays = 366

/** The host of a link for "Open on …" labels; the URL itself when it does not parse. */
export function linkHost(url: string): string {
  try {
    return new URL(url).host.replace(/^www\./, '')
  } catch {
    return url
  }
}

/** Only http(s) links are rendered as links (a lot link is streamer-typed data). */
export function safeHref(url: string): string | undefined {
  try {
    const parsed = new URL(url)
    return parsed.protocol === 'https:' || parsed.protocol === 'http:' ? parsed.href : undefined
  } catch {
    return undefined
  }
}
