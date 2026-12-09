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

/** Shortens an id for tables; the full id is in the title attribute. */
export function shortId(id?: string): string {
  return id ? id.slice(0, 8) : '—'
}

export function errorText(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}
