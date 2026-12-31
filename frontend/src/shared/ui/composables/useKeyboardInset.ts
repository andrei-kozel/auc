import { onBeforeUnmount, ref, watch, type Ref } from 'vue'

/** Less than this is a browser's own toolbar coming or going, not a keyboard. */
const smallestKeyboard = 120

/**
 * The parts of a full-screen layer that the on-screen keyboard leaves out of view. An iPhone does
 * not shrink the page for the keyboard: it lays it over the page, and may slide the page up. Only
 * `visualViewport` tells what is left, so a dialog at the bottom edge has to ask.
 *
 * `null` while there is no keyboard: a pinch zoom is no keyboard either, and iOS can leave
 * `offsetTop` behind after the keyboard has gone, so it counts only together with a lost height.
 */
export function useKeyboardInset(layer: Ref<HTMLElement | undefined>) {
  const inset = ref<{ top: number; bottom: number } | null>(null)

  function measure() {
    const view = window.visualViewport
    const box = layer.value?.getBoundingClientRect()
    if (!view || !box || view.scale > 1.05 || box.height - view.height < smallestKeyboard) {
      inset.value = null
      return
    }
    const top = Math.max(0, Math.round(view.offsetTop - box.top))
    const bottom = Math.max(0, Math.round(box.bottom - view.offsetTop - view.height))
    if (inset.value?.top !== top || inset.value.bottom !== bottom) inset.value = { top, bottom }
  }

  function stop() {
    window.visualViewport?.removeEventListener('resize', measure)
    window.visualViewport?.removeEventListener('scroll', measure)
    inset.value = null
  }

  watch(
    layer,
    (el, _, onCleanup) => {
      if (!el) return
      window.visualViewport?.addEventListener('resize', measure)
      window.visualViewport?.addEventListener('scroll', measure)
      // Opened from another dialog, the keyboard can be there already.
      measure()
      onCleanup(stop)
    },
    { flush: 'post' },
  )
  onBeforeUnmount(() => typeof window !== 'undefined' && stop())

  return inset
}
