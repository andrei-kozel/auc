/**
 * `can` and `canCommand` bound to the auction store's viewer (M4-03). Kept apart from
 * `capabilities.ts`, which the store itself imports, so that module stays a pure leaf.
 */
import { computed } from 'vue'
import type { PermissionName } from '@/shared/api/generated/commands'
import { bidAmountsHidden, can, canCommand, isStreamer, type CommandOptions } from './capabilities'
import { useAuctionStore } from './store'

/**
 * Every function reads the store, so a template or a computed that calls one follows `access`
 * messages and new snapshots.
 */
export function useCapabilities() {
  const store = useAuctionStore()
  const viewer = computed(() => store.viewer)
  return {
    viewer,
    /** The streamer (no viewer, or the `streamer` role): streamer-only controls (§3.3). */
    streamer: () => isStreamer(viewer.value),
    can: (p: PermissionName) => can(viewer.value, p),
    canCommand: (type: string, options?: CommandOptions) => canCommand(viewer.value, type, options),
    /**
     * Per-bid amounts shown masked: the streamer's Hide amounts (`hideAmounts`, which also governs
     * lot totals) or no `viewAmounts` (§6.3, the server leaves them out).
     */
    hideBidAmounts: (hideAmounts: boolean) => bidAmountsHidden(viewer.value, hideAmounts),
  }
}
