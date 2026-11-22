/**
 * Settling the open channel-point redemptions of an ended auction (M3-05, m3-design §6.6, §8):
 * offered after every end that leaves open redemptions ("Accept all" preselected, dismissible)
 * and from the auction's history page. The dialog is app-wide, so it survives the wheel → board
 * navigation that often follows an end.
 */
import { defineStore } from 'pinia'
import { onScopeDispose, ref, shallowRef } from 'vue'
import { onRedemptions } from '@/shared/api/ws'
import type {
  SettleGroupSummary,
  SettleMode,
  SettlePreview,
  SettleResult,
} from '@/shared/api/contract'
import { redemptionsApi } from './api'

export interface ModeTotals {
  accepted: number
  acceptedAmount: number
  refunded: number
  refundedAmount: number
  /** The preview cannot say exactly (no per-mode totals; see `modeTotals`). */
  approx: boolean
}

const emptyGroup = { count: 0, amount: 0 }

function group(preview: SettlePreview, name: string): Pick<SettleGroupSummary, 'count' | 'amount'> {
  return preview.groups.find((g) => g.group === name) ?? emptyGroup
}

/**
 * What a mode accepts and refunds. Exact when the server sends per-mode totals (`modes`, proposed
 * to §7.2). From the groups alone, "refund all except first" is exact only when the winner lot is
 * a first lot (an end by top bid); otherwise winner-group redemptions may or may not be first.
 */
export function modeTotals(
  preview: SettlePreview,
  mode: SettleMode,
  winnerMethod?: string,
): ModeTotals {
  const exact = preview.modes?.find((m) => m.mode === mode)
  if (exact)
    return {
      accepted: exact.accepted,
      acceptedAmount: exact.acceptedAmount,
      refunded: exact.refunded,
      refundedAmount: exact.refundedAmount,
      approx: false,
    }
  const winner = group(preview, 'winner')
  const first = group(preview, 'first')
  const other = group(preview, 'other')
  const all = {
    count: winner.count + first.count + other.count,
    amount: winner.amount + first.amount + other.amount,
  }
  const split = (accept: { count: number; amount: number }, approx = false): ModeTotals => ({
    accepted: accept.count,
    acceptedAmount: accept.amount,
    refunded: all.count - accept.count,
    refundedAmount: all.amount - accept.amount,
    approx,
  })
  switch (mode) {
    case 'acceptAll':
      return split(all)
    case 'refundAll':
      return split(emptyGroup)
    case 'refundAllExceptWinner':
      return split(winner)
    case 'refundAllExceptFirst': {
      if (winnerMethod === 'topBid')
        return split({ count: first.count + winner.count, amount: first.amount + winner.amount })
      return split(first, winner.count > 0)
    }
  }
}

export interface SettleTarget {
  auctionId: string
  /** How the auction ended (`topBid`, `wheel`, `none`), if known. */
  winnerMethod?: string
}

export const useSettleStore = defineStore('settleRedemptions', () => {
  const target = shallowRef<SettleTarget | null>(null)
  const open = ref(false)
  const preview = shallowRef<SettlePreview | null>(null)
  const status = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
  const settling = ref(false)
  let generation = 0

  async function fetchPreview(auctionId: string): Promise<SettlePreview | null> {
    const mine = ++generation
    try {
      const result = await redemptionsApi.preview(auctionId)
      if (mine !== generation) return null
      return result
    } catch {
      if (mine === generation && open.value) status.value = 'error'
      return null
    }
  }

  /**
   * After an end: opens only when the auction left open redemptions. Failing quietly is fine:
   * they stay on the redemptions page and the history page offers Settle.
   */
  async function offer(next: SettleTarget): Promise<void> {
    const result = await fetchPreview(next.auctionId)
    if (!result || result.count <= 0) return
    target.value = next
    preview.value = result
    status.value = 'ready'
    open.value = true
  }

  /** From the history page: opens at once and loads. */
  async function show(next: SettleTarget): Promise<void> {
    target.value = next
    preview.value = null
    status.value = 'loading'
    open.value = true
    const result = await fetchPreview(next.auctionId)
    if (!result) return
    preview.value = result
    status.value = 'ready'
  }

  async function refresh(): Promise<void> {
    const current = target.value
    if (!current || !open.value) return
    const result = await fetchPreview(current.auctionId)
    if (!result || target.value !== current) return
    preview.value = result
    status.value = 'ready'
    // Settled elsewhere meanwhile (another tab, the redemptions page): nothing left to ask.
    if (result.count <= 0 && !settling.value) open.value = false
  }

  /** Settles up to the limit; stays open (refreshed) while more remain. Rejects with ApiError. */
  async function settle(mode: SettleMode): Promise<SettleResult> {
    const current = target.value
    if (!current) throw new Error('nothing to settle')
    settling.value = true
    try {
      const result = await redemptionsApi.settle(current.auctionId, mode)
      if (result.remaining > 0) await refresh()
      else open.value = false
      return result
    } finally {
      settling.value = false
    }
  }

  function dismiss(): void {
    open.value = false
  }

  const stop = onRedemptions(() => {
    if (!settling.value) void refresh()
  })
  onScopeDispose(stop)

  return { target, open, preview, status, settling, offer, show, refresh, settle, dismiss }
})
