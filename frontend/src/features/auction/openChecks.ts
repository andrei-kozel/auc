import { reactive } from 'vue'

/**
 * The bids whose AI reasons someone opened (DT-08): the reasons start closed, and the choice stays
 * while the board is open, also when a card leaves the list and comes back (filter, order). Ids
 * only, in memory only.
 */
const openChecks = reactive(new Set<string>())

export const isCheckOpen = (bidId: string) => openChecks.has(bidId)

export function setCheckOpen(bidId: string, open: boolean) {
  if (open) openChecks.add(bidId)
  else openChecks.delete(bidId)
}

/** The queue has left the screen. */
export const closeAllChecks = () => openChecks.clear()
