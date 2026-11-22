/** Redemptions REST calls (M3-05, M3-06; m3-design §6.6, §7.1). */
import { api } from '@/shared/api/http'
import type {
  RedemptionActionKind,
  RedemptionActionResult,
  RedemptionList,
  RedemptionView,
  SettleMode,
  SettlePreview,
  SettleResult,
} from '@/shared/api/contract'

const auctionPath = (auctionId: string) =>
  `/api/v1/auctions/${encodeURIComponent(auctionId)}/redemptions`

export const redemptionsApi = {
  /** Newest first (`recent`) or the open ones of ended auctions (`unsettled`), ≤ 50 a page. */
  list(view: RedemptionView, cursor?: string, signal?: AbortSignal): Promise<RedemptionList> {
    const query = new URLSearchParams({ view })
    if (cursor) query.set('cursor', cursor)
    return api.get<RedemptionList>(`/api/v1/redemptions?${query.toString()}`, { signal })
  },
  /** Accept or refund up to 500 redemptions; rows that can't change come back as skipped. */
  action(action: RedemptionActionKind, ids: string[]): Promise<RedemptionActionResult> {
    return api.post<RedemptionActionResult>('/api/v1/redemptions/actions', { action, ids })
  },
  /** Open redemptions of an ended auction, grouped for the settle dialog (409 not_ended). */
  preview(auctionId: string, signal?: AbortSignal): Promise<SettlePreview> {
    return api.get<SettlePreview>(auctionPath(auctionId), { signal })
  },
  settle(auctionId: string, mode: SettleMode): Promise<SettleResult> {
    return api.post<SettleResult>(`${auctionPath(auctionId)}/settle`, { mode })
  },
}
