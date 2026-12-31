import { computed, onScopeDispose, watch } from 'vue'
import type { Bid } from '@/shared/api/contract'
import { onRealtimeOpen } from '@/shared/api/ws'
import { useAiAvailability } from './availability'

/** One copy per bid, so a card re-renders only when its bid changes. */
const stripped = new WeakMap<Bid, Bid>()

function withoutCheck(bid: Bid): Bid {
  if (!bid.check) return bid
  let copy = stripped.get(bid)
  if (!copy) {
    copy = { ...bid }
    delete copy.check
    stripped.set(bid, copy)
  }
  return copy
}

/**
 * The queue as it may be shown: while AI checks are switched off the bids come without their
 * results, so the cards, the filter and the suggested lot, title and refund know nothing of AI.
 *
 * Nothing announces the switch. It is read when the queue has a result to show, and again when
 * that answer may be old: a result arrives while AI counts as off, one says it was turned off,
 * the connection comes back, or the person returns to the tab.
 */
export function useShownChecks(bids: () => Bid[]) {
  const ai = useAiAvailability()
  const count = computed(() => bids().filter((bid) => bid.check).length)
  const turnedOff = computed(() => bids().filter((bid) => bid.check?.reason === 'off').length)

  function refresh() {
    if (count.value > 0) ai.refresh()
  }
  watch(
    [count, turnedOff],
    ([now, off], [before = 0, offBefore = 0]) => {
      if (before === 0 || off > offBefore || (now > before && !ai.available)) refresh()
    },
    { immediate: true },
  )
  const onVisible = () => {
    if (document.visibilityState === 'visible') refresh()
  }
  document.addEventListener('visibilitychange', onVisible)
  const stopOpen = onRealtimeOpen(refresh)
  onScopeDispose(() => {
    document.removeEventListener('visibilitychange', onVisible)
    stopOpen()
  })

  return computed(() =>
    ai.available || count.value === 0 ? bids() : bids().map((bid) => withoutCheck(bid)),
  )
}
