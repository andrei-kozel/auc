import { getCurrentScope, onScopeDispose, readonly, ref, type Ref } from 'vue'
import { breakpoints } from '@/shared/ui'

/**
 * The width from which the moderator view shows the desktop board (m4-design §8: ≥ 1024 px
 * reuses the board components). Below it the one-column phone layout is used.
 */
export const wideQuery = `(min-width: ${breakpoints.lg}px)`

/**
 * Whether the window is wide enough for the desktop board, following resizes while the calling
 * scope lives. Without `matchMedia` (old browsers, tests) the desktop board is assumed.
 */
export function useWideLayout(): Readonly<Ref<boolean>> {
  const media = typeof window !== 'undefined' ? window.matchMedia?.(wideQuery) : undefined
  const wide = ref(media?.matches ?? true)
  if (media) {
    const onChange = (event: MediaQueryListEvent) => {
      wide.value = event.matches
    }
    media.addEventListener?.('change', onChange)
    if (getCurrentScope()) onScopeDispose(() => media.removeEventListener?.('change', onChange))
  }
  return readonly(wide)
}
