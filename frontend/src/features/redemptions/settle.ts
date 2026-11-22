/**
 * Settling the open channel-point redemptions of an ended auction (M3-05, m3-design §6.6, §8):
 * offered after every end that leaves open redemptions ("Accept all" preselected, dismissible)
 * and from the auction's history page. The dialog is app-wide, so it survives the wheel → board
 * navigation that often follows an end.
 */
import { defineStore } from 'pinia'
import { onScopeDispose, ref, shallowRef, watch } from 'vue'
import { getRealtimeClient, onRealtimeOpen, onRedemptions } from '@/shared/api/ws'
import type {
  SettleMode,
  SettleModeSummary,
  SettlePreview,
  SettleResult,
} from '@/shared/api/contract'
import { createReloader } from '@/shared/lib/reloader'
import { redemptionsApi } from './api'

/** What a mode would accept and refund, exactly as the server computes it (`modes`). */
export function modeTotals(
  preview: SettlePreview,
  mode: SettleMode,
): SettleModeSummary | undefined {
  return preview.modes.find((m) => m.mode === mode)
}

export interface SettleTarget {
  auctionId: string
}

export const useSettleStore = defineStore('settleRedemptions', () => {
  const target = shallowRef<SettleTarget | null>(null)
  const open = ref(false)
  const preview = shallowRef<SettlePreview | null>(null)
  const status = ref<'idle' | 'loading' | 'ready' | 'error'>('idle')
  const settling = ref(false)
  /** Bumped whenever the target changes, so an older preview never shows for a newer one. */
  let generation = 0

  async function fetchPreview(auctionId: string): Promise<SettlePreview | null> {
    const mine = ++generation
    try {
      const result = await redemptionsApi.preview(auctionId)
      return mine === generation ? result : null
    } catch {
      if (mine === generation && open.value && !preview.value) status.value = 'error'
      return null
    }
  }

  /** Message-driven refreshes of the open dialog: one in flight, throttled (review M4, L1). */
  const refresher = createReloader(
    () => {
      const current = target.value
      if (!current || !open.value) return Promise.resolve(null)
      const mine = generation
      return redemptionsApi
        .preview(current.auctionId)
        .then((result) => (mine === generation && target.value === current ? result : null))
    },
    (result) => {
      if (!result) return
      preview.value = result
      status.value = 'ready'
      // Settled elsewhere meanwhile (another tab, the redemptions page): nothing left to ask.
      if (result.count <= 0 && !settling.value) open.value = false
    },
    () => {
      if (open.value && !preview.value) status.value = 'error'
    },
  )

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

  /**
   * From the history page: opens at once and loads. Resolves false (and closes) when nothing is
   * open any more, so the caller can say so instead of showing an empty dialog.
   */
  async function show(next: SettleTarget): Promise<boolean> {
    target.value = next
    preview.value = null
    status.value = 'loading'
    open.value = true
    const result = await fetchPreview(next.auctionId)
    // Failed (the dialog shows the error and Retry) or superseded by another target.
    if (!result) return open.value
    if (result.count <= 0) {
      open.value = false
      status.value = 'idle'
      return false
    }
    preview.value = result
    status.value = 'ready'
    return true
  }

  function refresh(): Promise<void> {
    return refresher.load().catch(() => {})
  }

  /** The dialog's Retry after a failed load: shows loading again while it asks (review L29). */
  function retry(): Promise<void> {
    if (!preview.value) status.value = 'loading'
    return refresher.load().then(
      () => {
        // The answer was dropped (target changed meanwhile): do not stay on a skeleton.
        if (status.value === 'loading' && !preview.value) status.value = 'error'
      },
      () => {},
    )
  }

  /** Settles up to the limit; stays open (refreshed) while more remain. Rejects with ApiError. */
  async function settle(mode: SettleMode): Promise<SettleResult> {
    const current = target.value
    if (!current) throw new Error('nothing to settle')
    settling.value = true
    try {
      const result = await redemptionsApi.settle(current.auctionId, mode)
      if (result.remaining > 0) {
        // More than the limit (9,999): the dialog stays for the rest. If its counts cannot be
        // refreshed they are the ones before this settle: show the error and Retry instead of
        // stale numbers (review L29).
        const refreshed = await refresher.load().then(
          () => true,
          () => false,
        )
        if (!refreshed && target.value === current && open.value) {
          preview.value = null
          status.value = 'error'
        }
      } else {
        // A refresh still on its way must not reopen or repaint a settled dialog.
        refresher.invalidate()
        open.value = false
      }
      return result
    } finally {
      settling.value = false
    }
  }

  function dismiss(): void {
    open.value = false
  }

  /** Logout: forget the dialog of that account. */
  function reset(): void {
    generation += 1
    // Also drops a refresh waiting out the throttle (review M16).
    refresher.cancel()
    target.value = null
    preview.value = null
    status.value = 'idle'
    open.value = false
  }

  function changed(): void {
    if (open.value && !settling.value) refresher.schedule()
  }
  const stop = onRedemptions(changed)
  // A reconnect may have missed a message.
  const stopOpen = onRealtimeOpen(changed)

  // The dialog is app-wide: on pages that do not hold the socket (/history, /account, an empty
  // board) it would close after a few seconds and the dialog would stop hearing about settles
  // elsewhere (review M27). Hold it while the dialog is open.
  let releaseSocket: (() => void) | undefined
  watch(
    open,
    (isOpen) => {
      if (isOpen && !releaseSocket) releaseSocket = getRealtimeClient().hold()
      else if (!isOpen && releaseSocket) {
        releaseSocket()
        releaseSocket = undefined
      }
    },
    { flush: 'sync' },
  )

  onScopeDispose(() => {
    stop()
    stopOpen()
    releaseSocket?.()
    releaseSocket = undefined
    refresher.dispose()
  })

  return {
    target,
    open,
    preview,
    status,
    settling,
    offer,
    show,
    refresh,
    retry,
    settle,
    dismiss,
    reset,
  }
})
