import { nextTick, onBeforeUnmount, ref, watch, type Ref } from 'vue'

/**
 * A long text that shows a line or two, and all of it after a tap: whether it is cut, and whether
 * it is open. Measured a frame after the size changed: the answer changes the element, and doing
 * that inside the observer makes the browser report a loop.
 */
export function useCutText(el: Ref<HTMLElement | undefined>, text: () => string | undefined) {
  const cut = ref(false)
  const whole = ref(false)
  let frame = 0
  let sizes: ResizeObserver | undefined

  function measure() {
    const box = el.value
    if (!box || whole.value) return
    cut.value = box.scrollHeight > box.clientHeight + 1 || box.scrollWidth > box.clientWidth + 1
  }
  watch(el, (box) => {
    sizes?.disconnect()
    if (!box || typeof ResizeObserver === 'undefined') return
    sizes = new ResizeObserver(() => {
      cancelAnimationFrame(frame)
      frame = requestAnimationFrame(measure)
    })
    sizes.observe(box)
  })
  watch(text, () => {
    whole.value = false
    void nextTick(measure)
  })
  onBeforeUnmount(() => {
    sizes?.disconnect()
    cancelAnimationFrame(frame)
  })
  return { cut, whole }
}
