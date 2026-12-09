/**
 * The streamer's public-page controls (m5-design §3.2): page settings, hiding an auction, and
 * nicknames hidden from the public pages. Streamer only; each write purges the edge cache.
 */
import { api } from '@/shared/api/http'
import type {
  AuctionVisibility,
  PublicRedaction,
  PublicRedactionCreate,
  PublicRedactionList,
  PublicSettings,
} from '@/shared/api/generated/dto'

const settingsPath = '/api/v1/public-settings'
const redactionsPath = '/api/v1/public-redactions'

export const publicPageApi = {
  settings: () => api.get<PublicSettings>(settingsPath),
  /** Sends the version read; a stale one is a 409 `conflict`. */
  saveSettings: (body: PublicSettings) => api.put<PublicSettings>(settingsPath, body),
  setAuctionHidden: async (auctionId: string, hidden: boolean) => {
    const body: AuctionVisibility = { hidden }
    await api.put(`/api/v1/auctions/${encodeURIComponent(auctionId)}/visibility`, body)
  },
  redactions: () => api.get<PublicRedactionList>(redactionsPath),
  hideNickname: (participantId: string) => {
    const body: PublicRedactionCreate = { participantId }
    return api.post<PublicRedaction>(redactionsPath, body)
  },
  /** 403 `forbidden` for one an admin made. */
  unhide: async (id: string) => {
    await api.delete(`${redactionsPath}/${encodeURIComponent(id)}`)
  },
}
