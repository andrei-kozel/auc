<script setup lang="ts">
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
</script>

<template>
  <div
    class="a-table-scroll"
    :class="{ 'a-table-scroll--fill': fill }"
    :style="maxHeight ? { maxHeight, overflowY: 'auto' } : undefined"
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
