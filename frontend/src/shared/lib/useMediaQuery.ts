import { getCurrentScope, onScopeDispose, readonly, ref, type Ref } from 'vue'

/**
 * Whether a media query matches, following changes while the calling scope lives. Without
 * `matchMedia` (old browsers, tests) it is `fallback`.
 */
export function useMediaQuery(query: string, fallback = true): Readonly<Ref<boolean>> {
  const media = typeof window !== 'undefined' ? window.matchMedia?.(query) : undefined
  const matches = ref(media?.matches ?? fallback)
  if (media) {
    const onChange = (event: MediaQueryListEvent) => {
      matches.value = event.matches
    }
    media.addEventListener?.('change', onChange)
    if (getCurrentScope()) onScopeDispose(() => media.removeEventListener?.('change', onChange))
  }
  return readonly(matches)
}
