/** Moderator invites over HTTP (M4-01). The token travels in the body, never in a URL. */
import { api } from '@/shared/api/http'
import { getEarly } from '@/shared/api/early'
import { moderatingPath } from '@/shared/api/paths'
import type {
  InviteCreate,
  InviteCreated,
  InvitePreview,
  Moderating,
  ModeratingList,
  Moderator,
  ModeratorList,
  ModeratorUpdate,
} from '@/shared/api/contract'
import type { InviteToken } from '@/shared/api/generated/dto'

const moderatorsPath = '/api/v1/moderators'
const invitesPath = '/api/v1/invites'

/**
 * Where "Import from Twitch" goes: a top-level navigation (not fetch), since it ends on Twitch's
 * consent page and comes back with a redirect carrying the result.
 */
export function moderatorImportUrl(returnTo = '/settings#moderators'): string {
  return `${moderatorsPath}/twitch/import?returnTo=${encodeURIComponent(returnTo)}`
}

export function listModerators(): Promise<ModeratorList> {
  return api.get<ModeratorList>(moderatorsPath)
}

export function createInvite(body: InviteCreate): Promise<InviteCreated> {
  return api.post<InviteCreated>(`${moderatorsPath}/invites`, body)
}

export async function revokeInvite(id: string): Promise<void> {
  await api.delete(`${moderatorsPath}/invites/${encodeURIComponent(id)}`)
}

export function previewInvite(token: string): Promise<InvitePreview> {
  const body: InviteToken = { token }
  return api.post<InvitePreview>(`${invitesPath}/preview`, body)
}

export function acceptInvite(token: string): Promise<Moderating> {
  const body: InviteToken = { token }
  return api.post<Moderating>(`${invitesPath}/accept`, body)
}

/** A stale `version` is a 409 `conflict`; the error's `seq` is the current version. */
export function updateModerator(id: string, body: ModeratorUpdate): Promise<Moderator> {
  return api.put<Moderator>(`${moderatorsPath}/${encodeURIComponent(id)}`, body)
}

/** Removes an active or pending moderator. */
export async function removeModerator(id: string): Promise<void> {
  await api.delete(`${moderatorsPath}/${encodeURIComponent(id)}`)
}

/** The streamers the signed-in user moderates. */
export function listModerating(): Promise<ModeratingList> {
  return getEarly<ModeratingList>(moderatingPath)
}

/** A moderator gives up moderating `streamerId`. */
export async function leaveStreamer(streamerId: string): Promise<void> {
  await api.delete(`${moderatingPath}/${encodeURIComponent(streamerId)}`)
}
