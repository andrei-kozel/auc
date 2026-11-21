import { getCurrentScope, onScopeDispose, readonly, ref, type Ref } from 'vue'

const QUERY = '(prefers-reduced-motion: reduce)'

/**
 * Whether the user asked for reduced motion (`prefers-reduced-motion: reduce`), following
 * changes of the OS setting while the calling scope lives.
 */
export function useReducedMotion(): Readonly<Ref<boolean>> {
  const media = typeof window !== 'undefined' ? window.matchMedia?.(QUERY) : undefined
  const reduced = ref(media?.matches ?? false)
  if (media) {
    const onChange = (event: MediaQueryListEvent) => {
      reduced.value = event.matches
    }
    media.addEventListener?.('change', onChange)
    if (getCurrentScope()) onScopeDispose(() => media.removeEventListener?.('change', onChange))
  }
  return readonly(reduced)
}
