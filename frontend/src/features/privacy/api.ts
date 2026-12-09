import { api } from '@/shared/api/http'
import type {
  PrivacyRequestCreate,
  PrivacyRequestCreated,
  PrivacyStatus,
  PrivacyStatusRequest,
} from '@/shared/api/generated/dto'

/** Privacy requests (M5-09, m5-design §8.1): POSTs under /api/v1, session optional. */
export const privacyApi = {
  create: (body: PrivacyRequestCreate) =>
    api.post<PrivacyRequestCreated>('/api/v1/privacy-requests', body),
  status: (body: PrivacyStatusRequest) =>
    api.post<PrivacyStatus>('/api/v1/privacy-requests/status', body),
}

export const MaxHandles = 10
export const MaxNicknames = 10
export const MaxNicknameRunes = 64
export const MaxDetails = 1000

const handlePattern = /^[a-z0-9_]{3,25}$/

/** Handles typed by a person: separated by spaces, commas or lines; `@` and case ignored. */
export function parseHandles(text: string): { handles: string[]; invalid: string[] } {
  const handles: string[] = []
  const invalid: string[] = []
  for (const raw of text.split(/[\s,;]+/)) {
    const value = raw.replace(/^@/, '').toLowerCase()
    if (!value) continue
    if (!handlePattern.test(value)) invalid.push(raw)
    else if (!handles.includes(value)) handles.push(value)
  }
  return { handles, invalid }
}

/** Nicknames, one per line (they may contain spaces). */
export function parseNicknames(text: string): string[] {
  const names: string[] = []
  for (const line of text.split('\n')) {
    const value = line.trim()
    if (value && !names.includes(value)) names.push(value)
  }
  return names
}

/** The status page address; the id and token travel in the fragment, never in a log. */
export function statusLink(origin: string, id: string, token: string): string {
  return `${origin}/privacy/status#id=${encodeURIComponent(id)}&k=${encodeURIComponent(token)}`
}

/** `#id=…&k=…` → the status request, or undefined when either is missing. */
export function parseStatusFragment(hash: string): PrivacyStatusRequest | undefined {
  const params = new URLSearchParams(hash.replace(/^#/, ''))
  const id = params.get('id')
  const token = params.get('k')
  return id && token ? { id, token } : undefined
}
