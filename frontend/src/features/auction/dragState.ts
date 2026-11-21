import { shallowRef } from 'vue'
import type { Bid } from '@/shared/api/contract'

/**
 * The queued bid being dragged in this tab (HTML5 DnD hides the payload until drop, so the
 * lot rows read it here to show "Drop to add N pts"). Keyboard users use "Place in lot…".
 */
export const draggingBid = shallowRef<Bid | null>(null)
