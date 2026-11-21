import { MaxCenterImageUrlLength } from '@/shared/api/contract'

/**
 * Client copy of the server's centre-image URL rule (m2-design §7.2): parses, https, a host,
 * no user name or password, at most 2,048 characters, no whitespace or control characters.
 */
export function validCentreUrl(value: string): boolean {
  if (!value || value.length > MaxCenterImageUrlLength) return false
  if (/\s/.test(value) || hasControl(value)) return false
  try {
    const url = new URL(value)
    return url.protocol === 'https:' && url.hostname !== '' && !url.username && !url.password
  } catch {
    return false
  }
}

/** C0 and C1 control characters (checked by code, not a regex: lint forbids control ranges). */
export function hasControl(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f)) return true
  }
  return false
}
