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
  }>(),
  { caption: undefined, density: 'comfortable', minWidth: undefined },
)
</script>

<template>
  <div class="a-table-scroll">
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
  width: 100%;
  overflow-x: auto;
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
  font-weight: var(--font-weight-semibold);
}

.a-table--sticky :deep(thead th) {
  position: sticky;
  top: 0;
  z-index: var(--z-sticky);
  background: var(--color-surface);
}
</style>
