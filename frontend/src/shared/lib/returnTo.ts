const BASE = 'http://return-to.invalid'
/** Same limit as the backend's SafeReturnTo: 512 bytes of UTF-8. */
const MAX_BYTES = 512
const encoder = new TextEncoder()

/**
 * Returns `value` when it is a safe in-app path to go back to after login or onboarding,
 * otherwise `fallback`. Safe means: a string starting with exactly one `/`, no backslashes,
 * whitespace or control characters (browsers strip or rewrite those, which can turn
 * `/\evil.com` or `/\t/evil.com` into a protocol-relative URL), and it resolves to our own
 * origin. Query arrays (`?returnTo=a&returnTo=b`) use their first value.
 */
export function sanitizeReturnTo(value: unknown, fallback = '/'): string {
  const raw = Array.isArray(value) ? value[0] : value
  if (typeof raw !== 'string' || raw.length === 0 || raw.length > MAX_BYTES) return fallback
  if (encoder.encode(raw).length > MAX_BYTES) return fallback
  if (!raw.startsWith('/') || raw.startsWith('//')) return fallback
  if (/[\\\s\p{Cc}]/u.test(raw)) return fallback
  try {
    if (new URL(raw, BASE).origin !== BASE) return fallback
  } catch {
    return fallback
  }
  return raw
}

/** Pages that only make sense before signing in or picking a handle. */
const authPages = new Set(['/login', '/onboarding/handle'])

/**
 * Where to go after login or onboarding: a safe `returnTo`, but never back to the login page or
 * the handle picker themselves (in any spelling: `/login/`, `/login?x`, `/login#y`). If one of
 * them carries its own `returnTo`, that one is followed instead (a few levels at most).
 */
export function afterAuthTarget(value: unknown, depth = 0): string {
  const target = sanitizeReturnTo(value)
  const url = new URL(target, BASE)
  const path = url.pathname.replace(/\/+$/, '') || '/'
  if (!authPages.has(path)) return target
  const inner = url.searchParams.get('returnTo')
  return inner && depth < 3 ? afterAuthTarget(inner, depth + 1) : '/'
}
