/** Admin display helpers (English; the admin area is not translated). */

const dateTimeFormat = new Intl.DateTimeFormat('en-GB', {
  dateStyle: 'medium',
  timeStyle: 'short',
})

/** "31 Dec 2026, 19:20" with spaces that do not break: a date stays on one line in tables. */
export function dateTime(iso?: string | null): string {
  if (!iso) return '—'
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '—' : dateTimeFormat.format(d).replace(/ /g, '\u00a0')
}

/**
 * A typed date and time ("2026-12-31T23:59", local unless it names a zone) as ISO; undefined when
 * it is not one. Stricter than `Date`, which reads "5" as May 2001 and 31 February as 3 March.
 */
export function parseDateTime(text: string): string | undefined {
  const typed = text.trim()
  const match = /^(\d{4})-(\d{2})-(\d{2})([T ]\d{2}:\d{2}(:\d{2})?(Z|[+-]\d{2}:\d{2})?)?$/.exec(
    typed,
  )
  if (!match) return undefined
  const [year, month, day] = [Number(match[1]), Number(match[2]), Number(match[3])]
  if (day > new Date(Date.UTC(year, month, 0)).getUTCDate()) return undefined
  const date = new Date(typed.replace(' ', 'T'))
  return Number.isNaN(date.getTime()) ? undefined : date.toISOString()
}

/** The state of a plan override, as the server applies it (expires_at > now). */
export function overrideState(
  o: { expiresAt?: string; revokedAt?: string },
  now = Date.now(),
): string {
  if (o.revokedAt) return `revoked ${dateTime(o.revokedAt)}`
  return o.expiresAt && Date.parse(o.expiresAt) <= now ? 'expired' : 'active'
}

const count = new Intl.NumberFormat('en-GB')

export function number(value: number): string {
  return count.format(value)
}

/** Millionths of a US dollar: cents, and finer below a dollar (one check costs $0.0004). */
export function usd(micros: number): string {
  const digits = micros > 0 && micros < 1_000_000 ? 4 : 2
  return `$${(micros / 1_000_000).toFixed(digits)}`
}

/** Shortens an id for tables; the full id is in the title attribute. */
export function shortId(id?: string): string {
  return id ? id.slice(0, 8) : '—'
}

export function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}
