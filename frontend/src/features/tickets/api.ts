/** The public ticket of a verifiable spin (M7-03): anonymous, like every public page. */
import { ApiError } from '@/shared/api/http'
import { CodeInternal, type WheelTicket } from '@/shared/api/generated/dto'
import { publicFetch } from '@/features/public/api'

export async function fetchTicket(id: string, signal?: AbortSignal): Promise<WheelTicket> {
  const { data } = await publicFetch<WheelTicket>(`/api/public/tickets/${encodeURIComponent(id)}`, {
    signal,
  })
  if (!data) throw new ApiError(304, CodeInternal, 'HTTP 304 without a validator')
  return data
}
