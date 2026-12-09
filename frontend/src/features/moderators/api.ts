/** Moderator invites over HTTP (M4-01). The token travels in the body, never in a URL. */
import { api } from '@/shared/api/http'
import type {
  InviteCreate,
  InviteCreated,
  InvitePreview,
  Moderating,
  ModeratorList,
} from '@/shared/api/contract'
import type { InviteToken } from '@/shared/api/generated/dto'

const moderatorsPath = '/api/v1/moderators'
const invitesPath = '/api/v1/invites'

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
