/**
 * The filled-in privacy form while its author logs in with Twitch: the round trip leaves the app,
 * and what was typed (nicknames, details) must not travel in an address. It stays in this tab's
 * sessionStorage, for the page it was typed on, until the request is sent.
 */
const storageKey = 'auc.privacyDraft'

export interface PrivacyDraft {
  kind: string
  handles: string
  nicknames: string
  details: string
  verifyTwitch: boolean
}

export function saveDraft(page: string, draft: PrivacyDraft): void {
  try {
    sessionStorage.setItem(storageKey, JSON.stringify({ page, draft }))
  } catch {
    /* storage unavailable: the form is empty after the login */
  }
}

export function readDraft(page: string): PrivacyDraft | undefined {
  try {
    const saved = JSON.parse(sessionStorage.getItem(storageKey) ?? 'null') as {
      page?: unknown
      draft?: Partial<Record<keyof PrivacyDraft, unknown>>
    } | null
    if (saved?.page !== page || !saved.draft) return undefined
    const { kind, handles, nicknames, details, verifyTwitch } = saved.draft
    if (
      typeof kind !== 'string' ||
      typeof handles !== 'string' ||
      typeof nicknames !== 'string' ||
      typeof details !== 'string'
    )
      return undefined
    return { kind, handles, nicknames, details, verifyTwitch: verifyTwitch === true }
  } catch {
    return undefined
  }
}

export function clearDraft(): void {
  try {
    sessionStorage.removeItem(storageKey)
  } catch {
    /* nothing to clear */
  }
}
