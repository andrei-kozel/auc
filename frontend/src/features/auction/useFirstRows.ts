/**
 * A long list is drawn in two steps: what fills the first screen, then the rest once that is
 * painted (UX-26: drawing every lot at once held a phone for a third of a second). Without layout
 * (tests) everything is drawn at once.
 */
import { computed, getCurrentScope, onScopeDispose, ref } from 'vue'

export const firstRows = 20

export function useFirstRows<T>(list: () => readonly T[]) {
  const all = ref(typeof ResizeObserver === 'undefined')
  if (!all.value) {
    let timer: ReturnType<typeof setTimeout> | undefined
    const frame = requestAnimationFrame(() => {
      timer = setTimeout(() => {
        all.value = true
      })
    })
    if (getCurrentScope())
      onScopeDispose(() => {
        cancelAnimationFrame(frame)
        if (timer) clearTimeout(timer)
      })
  }
  return computed(() => (all.value ? list() : list().slice(0, firstRows)))
}
