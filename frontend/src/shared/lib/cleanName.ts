import { MaxLotNameLength } from '@/shared/api/contract'

/** Control characters (NUL, C0/C1) and bidi overrides/isolates: no name may hold them. */
const forbidden = /[\p{Cc}\u202A-\u202E\u2066-\u2069]/u
/** Invisible characters, which are no name on their own (zero-width space, soft hyphen, ...). */
const invisible = /[\s\p{Cf}]/gu

/**
 * A lot-like name as the server takes it (Go `auction.CleanText`): trimmed, none of the
 * `forbidden` characters, something visible in it and at most `max` characters; undefined when
 * the server would refuse it. Inner whitespace collapses to one space, and so do tabs and line
 * breaks (a quoted CSV cell may hold them), which the server would refuse.
 */
export function cleanName(value: unknown, max = MaxLotNameLength): string | undefined {
  if (typeof value !== 'string') return undefined
  const flat = value.replace(/[\t\r\n]+/g, ' ')
  if (forbidden.test(flat)) return undefined
  const name = flat.trim().replace(/\s+/g, ' ')
  if (!name.replace(invisible, '') || [...name].length > max) return undefined
  return name
}
