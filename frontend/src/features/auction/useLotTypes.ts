/**
 * Lot types on the board. A lot takes the auction's type unless it was given another: while they
 * are all the same, repeating it at every lot says nothing and takes room from the names (UX-04).
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Lot } from '@/shared/api/contract'
import { useSettingsStore } from '@/features/settings/store'
import { lotTypeLabel } from './auctionTypes'
import { useAuctionStore } from './store'
import { useCapabilities } from './useCapabilities'

/** Whether any lot has another type than the auction. */
export function useTypesDiffer() {
  const store = useAuctionStore()
  return computed(() => store.orderedLots.some((lot) => lot.type !== store.meta?.type))
}

export function useLotTypeText(lot: () => Lot) {
  const { t } = useI18n()
  const store = useAuctionStore()
  const settings = useSettingsStore()
  const caps = useCapabilities()
  // On a moderated board the settings are the moderator's own, not the streamer's.
  return computed(() =>
    lotTypeLabel(lot().type, store.meta, t, caps.streamer() ? settings.settings.auctionTypes : []),
  )
}
