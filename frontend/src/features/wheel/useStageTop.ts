import { onBeforeUnmount, onMounted, ref, watch, type Ref } from 'vue'

/**
 * How far down the page the wheel starts, so that all of it fits into the window (UX-10). A fixed
 * number was always wrong for somebody: the format's explanation, a warning and the result line
 * above the wheel take one to six lines. While `held` (a spin) the wheel keeps its size.
 */
export function useStageTop(stage: Ref<HTMLElement | undefined>, held: () => boolean) {
  const top = ref<number>()
  let observer: ResizeObserver | undefined

  function measure() {
    if (!stage.value || (held() && top.value !== undefined)) return
    const { top: y } = stage.value.getBoundingClientRect()
    top.value = Math.round(y + window.scrollY)
  }

  onMounted(() => {
    if (typeof ResizeObserver === 'undefined') return
    observer = new ResizeObserver(measure)
    // Whatever grows above the wheel makes its card, or the page around it, taller.
    watch(
      stage,
      (el) => {
        observer?.disconnect()
        const card = el?.parentElement
        if (!card) return
        for (const box of [card, card.closest('.wheel')]) if (box) observer?.observe(box)
      },
      { immediate: true, flush: 'post' },
    )
  })
  watch(held, (now) => !now && measure(), { flush: 'post' })
  onBeforeUnmount(() => observer?.disconnect())

  return top
}
