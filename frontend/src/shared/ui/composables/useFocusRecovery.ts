import { nextTick, onBeforeUnmount, onMounted, watch, type Ref, type WatchSource } from 'vue'

const focusable =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

/**
 * Keeps keyboard focus in a list when the focused item disappears (placed, deleted, moved by
 * someone else): focus goes to the item now at the same position (or the last one), else to
 * `fallback`. Focus that left the list on purpose is never moved.
 */
export function useFocusRecovery(
  container: Ref<HTMLElement | undefined | null>,
  itemSelector: string,
  changes: WatchSource,
  fallback?: () => HTMLElement | undefined | null,
) {
  let lastFocused: Element | null = null
  let lastIndex = -1

  function onFocusIn(event: FocusEvent) {
    const root = container.value
    const target = event.target as Element | null
    const item = target?.closest(itemSelector)
    if (!root || !item || !root.contains(item)) return
    lastFocused = target
    lastIndex = [...root.querySelectorAll(itemSelector)].indexOf(item)
  }

  watch(
    changes,
    async () => {
      await nextTick()
      const root = container.value
      if (!root || !lastFocused || lastFocused.isConnected) return
      const active = document.activeElement
      if (active && active !== document.body && active.isConnected) return
      const items = root.querySelectorAll<HTMLElement>(itemSelector)
      const item = items[Math.min(lastIndex, items.length - 1)]
      const next = item?.querySelector<HTMLElement>(focusable) ?? fallback?.()
      lastFocused = null
      next?.focus()
    },
    { flush: 'post' },
  )

  onMounted(() => document.addEventListener('focusin', onFocusIn))
  onBeforeUnmount(() => document.removeEventListener('focusin', onFocusIn))
}
