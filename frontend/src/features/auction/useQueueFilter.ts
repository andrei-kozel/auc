import { computed, ref, watch } from 'vue'
import type { Bid } from '@/shared/api/contract'
import { matchesFilter, type QueueFilter } from './check'

/**
 * The queue's filter by AI result (M6-07). Offered only while a queued bid has a check; when it
 * goes away the queue shows everything again, so no bid stays hidden without the filter on screen.
 */
export function useQueueFilter(bids: () => readonly Bid[]) {
  const filter = ref<QueueFilter>('all')
  const available = computed(() => bids().some((bid) => bid.check))
  const counts = computed<Record<QueueFilter, number>>(() => {
    const result = { all: 0, review: 0, rejected: 0 }
    for (const bid of bids()) {
      result.all += 1
      if (matchesFilter(bid, 'review')) result.review += 1
      if (matchesFilter(bid, 'rejected')) result.rejected += 1
    }
    return result
  })
  const filtered = computed(() =>
    filter.value === 'all' || !available.value
      ? [...bids()]
      : bids().filter((bid) => matchesFilter(bid, filter.value)),
  )
  watch(available, (on) => {
    if (!on) filter.value = 'all'
  })
  return { filter, available, counts, filtered }
}
