import { nextTick, onBeforeUnmount, onMounted, watch, type Ref, type WatchSource } from 'vue'

const focusable =
  'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

/**
 * Keeps keyboard focus in a list when the focused item disappears (placed, deleted, moved by
 * someone else): focus goes to the item now at the same position (or the last one), else to
 * `fallback`. Focus that left the list on purpose is never moved, and is forgotten.
 *
 * `stillListed(item)` says whether a removed item's entry still exists (a windowed list unmounts
 * rows that scroll out of view); such an item did not disappear, so focus is not moved.
 */
export function useFocusRecovery(
  container: Ref<HTMLElement | undefined | null>,
  itemSelector: string,
  changes: WatchSource,
  fallback?: () => HTMLElement | undefined | null,
  stillListed?: (item: Element) => boolean,
) {
  let lastFocused: Element | null = null
  let lastItem: Element | null = null
  let lastIndex = -1
  let leaveTimer: ReturnType<typeof setTimeout> | undefined

  function forget() {
    lastFocused = null
    lastItem = null
  }

  /**
   * Focus went into a floating layer (a popover menu) that belongs to the remembered item: it is
   * still "in" the item, e.g. a row's menu whose Delete removes the row.
   */
  function inOwnLayer(target: Element): boolean {
    let layer = target.closest('[data-owner]')
    while (layer) {
      const owner = document.getElementById(layer.getAttribute('data-owner') ?? '')
      if (!owner) return false
      if (lastItem?.contains(owner)) return true
      layer = owner.closest('[data-owner]')
    }
    return false
  }

  function onFocusIn(event: FocusEvent) {
    const root = container.value
    const target = event.target as Element | null
    const item = target?.closest(itemSelector)
    if (!root || !target || !item || !root.contains(item)) {
      // Focus moved to something outside the list: that was on purpose, unless it went into the
      // item's own popover (its menu).
      if (target && inOwnLayer(target)) return
      if (lastFocused?.isConnected) forget()
      return
    }
    lastFocused = target
    lastItem = item
    lastIndex = [...root.querySelectorAll(itemSelector)].indexOf(item)
  }

  function onFocusOut(event: FocusEvent) {
    const target = event.target as Element | null
    if (!target || target !== lastFocused || event.relatedTarget) return
    // Focus went to the page itself: a click on empty space, or the element is being removed
    // (some browsers fire blur during removal). Decide once the DOM has settled: an element still
    // in the document was left on purpose.
    clearTimeout(leaveTimer)
    leaveTimer = setTimeout(() => {
      if (lastFocused === target && target.isConnected && !target.contains(document.activeElement))
        forget()
    }, 0)
  }

  watch(
    changes,
    async () => {
      await nextTick()
      // The container itself may be gone (a list that unmounts when empty): use the fallback.
      const root = container.value
      if (!lastFocused || lastFocused.isConnected) return
      const active = document.activeElement
      if (active && active !== document.body && active.isConnected) return
      if (lastItem && stillListed?.(lastItem)) {
        forget()
        return
      }
      const items = root ? [...root.querySelectorAll<HTMLElement>(itemSelector)] : []
      const item = items[Math.min(lastIndex, items.length - 1)]
      const next = item?.querySelector<HTMLElement>(focusable) ?? fallback?.()
      forget()
      next?.focus()
    },
    { flush: 'post' },
  )

  onMounted(() => {
    document.addEventListener('focusin', onFocusIn)
    document.addEventListener('focusout', onFocusOut)
  })
  onBeforeUnmount(() => {
    clearTimeout(leaveTimer)
    document.removeEventListener('focusin', onFocusIn)
    document.removeEventListener('focusout', onFocusOut)
  })
}
