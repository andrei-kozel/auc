import { MaxCenterImageUrlLength } from '@/shared/api/contract'

/**
 * Client copy of the server's centre-image URL rule (m2-design §7.2, Go `settings.CheckImageURL`):
 * at most 2,048 bytes of UTF-8, no whitespace, control or invisible format characters, and a
 * URL Go's `url.Parse` takes with scheme https, a host and no user info. The browser's URL
 * parser is laxer than Go's, so the differences are checked by hand (M3 review M18):
 * `https:host` (no `//`), an empty user info (`https://@host`), a backslash or `%` in the host,
 * and a malformed `%` escape outside the query.
 */
export function validCentreUrl(value: string): boolean {
  if (!value || utf8Length(value) > MaxCenterImageUrlLength) return false
  if (/[\s\p{Cf}\p{Cs}]/u.test(value) || hasControl(value)) return false
  const authority = /^https:\/\/([^/?#]*)/i.exec(value)?.[1]
  if (authority === undefined || /[@\\%]/.test(authority)) return false
  if (/%(?![0-9a-f]{2})/i.test(withoutQuery(value))) return false
  try {
    const url = new URL(value)
    return url.protocol === 'https:' && url.hostname !== '' && !url.username && !url.password
  } catch {
    return false
  }
}

function utf8Length(value: string): number {
  return new TextEncoder().encode(value).length
}

/** The URL without its query, which Go stores unchecked. */
function withoutQuery(value: string): string {
  const hash = value.indexOf('#')
  const head = hash < 0 ? value : value.slice(0, hash)
  const tail = hash < 0 ? '' : value.slice(hash)
  const query = head.indexOf('?')
  return (query < 0 ? head : head.slice(0, query)) + tail
}

/** C0 and C1 control characters (checked by code, not a regex: lint forbids control ranges). */
export function hasControl(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f)) return true
  }
  return false
}
