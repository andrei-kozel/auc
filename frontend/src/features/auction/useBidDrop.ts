/** A lot as a drop target for queued bids: the handlers for its element and whether one hovers. */
import { ref } from 'vue'
import { BidDragType } from './amountInput'

export function useBidDrop(allowed: () => boolean, drop: (bidId: string) => void) {
  const dropping = ref(false)

  function accepts(event: DragEvent): boolean {
    return allowed() && Boolean(event.dataTransfer?.types.includes(BidDragType))
  }

  function over(event: DragEvent) {
    if (!accepts(event)) return
    event.preventDefault()
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
    dropping.value = true
  }

  const target = {
    dragover: over,
    dragenter: over,
    dragleave(event: DragEvent) {
      const next = event.relatedTarget as Node | null
      if (next && (event.currentTarget as HTMLElement).contains(next)) return
      dropping.value = false
    },
    drop(event: DragEvent) {
      dropping.value = false
      if (!accepts(event)) return
      event.preventDefault()
      const bidId = event.dataTransfer?.getData(BidDragType)
      if (bidId) drop(bidId)
    },
  }
  return { dropping, target }
}
