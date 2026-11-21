/** Handle rules shared with the backend (ADR-0011): `^[a-z0-9_]{3,25}$`, stored lower-case. */
export const HANDLE_MIN_LENGTH = 3
export const HANDLE_MAX_LENGTH = 25
export const HANDLE_PATTERN = /^[a-z0-9_]{3,25}$/

export type LocalHandleProblem = 'tooShort' | 'tooLong' | 'invalidChars'

/** What the picker stores while the user types: lower-case, without a pasted leading `@`. */
export function normalizeHandle(input: string): string {
  return input.trim().replace(/^@+/, '').toLowerCase()
}

/** A rule the handle breaks before asking the server, or null. */
export function localHandleProblem(handle: string): LocalHandleProblem | null {
  if (/[^a-z0-9_]/.test(handle)) return 'invalidChars'
  if (handle.length > HANDLE_MAX_LENGTH) return 'tooLong'
  if (handle.length < HANDLE_MIN_LENGTH) return 'tooShort'
  return null
}
