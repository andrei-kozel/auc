<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, useTemplateRef } from 'vue'

withDefaults(
  defineProps<{
    /** Visible or screen-reader caption. */
    caption?: string
    hideCaption?: boolean
    /** comfortable 46 px rows (lot table) · compact 36 px */
    density?: 'comfortable' | 'compact'
    stickyHeader?: boolean
    /** Below this width the table scrolls sideways instead of squashing (e.g. "840px"). */
    minWidth?: string
    /** Scroll vertically inside this height (keeps the sticky header; used for long lists). */
    maxHeight?: string
    /** Grow to fill a flex column and scroll inside it (the header stays sticky). */
    fill?: boolean
  }>(),
  { caption: undefined, density: 'comfortable', minWidth: undefined, maxHeight: undefined },
)

/** Columns are hidden on that side: the edge fades out, so the table looks like it slides. */
const before = ref(false)
const after = ref(false)
const scroller = useTemplateRef<HTMLElement>('scroller')

function measure() {
  const el = scroller.value
  if (!el) return
  before.value = el.scrollLeft > 1
  after.value = el.scrollLeft < el.scrollWidth - el.clientWidth - 1
}

let observer: ResizeObserver | undefined
onMounted(() => {
  measure()
  if (typeof ResizeObserver === 'undefined' || !scroller.value) return
  observer = new ResizeObserver(measure)
  // The table too: its rows come and go without the box around it changing.
  for (const el of [scroller.value, ...scroller.value.children]) observer.observe(el)
})
onBeforeUnmount(() => observer?.disconnect())
</script>

<template>
  <div
    ref="scroller"
    class="a-table-scroll"
    :class="{
      'a-table-scroll--fill': fill,
      'a-table-scroll--before': before,
      'a-table-scroll--after': after,
    }"
    :style="maxHeight ? { maxHeight, overflowY: 'auto' } : undefined"
    @scroll.passive="measure"
  >
    <table
      class="a-table"
      :class="[`a-table--${density}`, { 'a-table--sticky': stickyHeader }]"
      :style="minWidth ? { minWidth } : undefined"
    >
      <caption v-if="caption" :class="{ 'a-visually-hidden': hideCaption }">
        {{
          caption
        }}
      </caption>
      <slot />
    </table>
  </div>
</template>

<style scoped>
.a-table-scroll {
  position: relative;
  width: 100%;
  overflow-x: auto;
  /* Only maxHeight tables scroll vertically; nothing in a row may add an inner scrollbar. */
  overflow-y: hidden;
}

/* A soft edge where the table goes on (UX-14). */
.a-table-scroll--before,
.a-table-scroll--after {
  --edge-before: 0px;
  --edge-after: 0px;
  mask-image: linear-gradient(
    to right,
    transparent,
    #000 var(--edge-before),
    #000 calc(100% - var(--edge-after)),
    transparent
  );
}

.a-table-scroll--before {
  --edge-before: var(--space-8);
}

.a-table-scroll--after {
  --edge-after: var(--space-8);
}

.a-table-scroll--fill {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
}

.a-table {
  --a-table-row: 46px;
  width: 100%;
  border-collapse: separate;
  border-spacing: 0;
  font-size: var(--font-size-base);
}

.a-table--compact {
  --a-table-row: 36px;
}

.a-table caption {
  padding-bottom: var(--space-2);
  text-align: left;
  font-weight: var(--font-weight-medium);
}

.a-table--sticky :deep(thead th) {
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
  background: var(--color-surface);
}
</style>
