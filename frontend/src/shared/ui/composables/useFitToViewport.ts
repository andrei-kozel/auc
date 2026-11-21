import { onBeforeUnmount, onMounted, type Ref } from 'vue'

/**
 * Keeps `el` no taller than the space from its top (or `stickyTop` once it sticks) to the
 * viewport bottom minus `bottomGap`, as a CSS variable (`--fit-max-height`) the element uses as
 * its max-height. Re-measured on scroll, resize and size changes of `watchEl` (the layout around
 * it). Below `minHeight` the page scrolls instead.
 */
export function useFitToViewport(
  el: Ref<HTMLElement | undefined>,
  options: {
    stickyTop: number
    bottomGap: number
    minHeight: number
    watchEl?: Ref<HTMLElement | undefined>
  },
) {
  let frame = 0
  let observer: ResizeObserver | undefined

  function fit() {
    frame = 0
    const node = el.value
    if (!node) return
    const top = Math.max(node.getBoundingClientRect().top, options.stickyTop)
    const max = Math.max(options.minHeight, window.innerHeight - top - options.bottomGap)
    node.style.setProperty('--fit-max-height', `${Math.floor(max)}px`)
  }

  function schedule() {
    if (!frame) frame = requestAnimationFrame(fit)
  }

  onMounted(() => {
    fit()
    window.addEventListener('scroll', schedule, { passive: true })
    window.addEventListener('resize', schedule)
    if (typeof ResizeObserver !== 'undefined') {
      observer = new ResizeObserver(schedule)
      const watched = options.watchEl?.value ?? el.value
      if (watched) observer.observe(watched)
    }
  })

  onBeforeUnmount(() => {
    window.removeEventListener('scroll', schedule)
    window.removeEventListener('resize', schedule)
    observer?.disconnect()
    if (frame) cancelAnimationFrame(frame)
  })

  return { fit }
}
