/** Admin display helpers (English; the admin area is not translated). */

const dateTimeFormat = new Intl.DateTimeFormat('en-GB', {
  dateStyle: 'medium',
  timeStyle: 'short',
})

export function dateTime(iso?: string | null): string {
  if (!iso) return '—'
  const d = new Date(iso)
  return Number.isNaN(d.getTime()) ? '—' : dateTimeFormat.format(d)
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
