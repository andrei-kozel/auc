import type { Ref } from 'vue'
import { breakpoints } from '@/shared/ui'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'

/**
 * The width from which the moderator view shows the desktop board (m4-design §8: ≥ 1024 px
 * reuses the board components). Below it the one-column phone layout is used.
 */
export const wideQuery = `(min-width: ${breakpoints.lg}px)`

/** Whether the window is wide enough for the desktop board; assumed without `matchMedia`. */
export function useWideLayout(): Readonly<Ref<boolean>> {
  return useMediaQuery(wideQuery)
}
