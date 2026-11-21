<script setup lang="ts">
withDefaults(
  defineProps<{
    /** Leader / selected row: accent-soft fill. */
    highlighted?: boolean
    /** Flash ring for a live edit by someone else. */
    flash?: boolean
    selected?: boolean
  }>(),
  { selected: undefined },
)
</script>

<template>
  <tr
    class="a-tr"
    :class="{ 'a-tr--highlighted': highlighted, 'a-tr--flash': flash }"
    :aria-selected="selected"
  >
    <slot />
  </tr>
</template>

<style scoped>
.a-tr {
  transition: background-color var(--duration-fast) var(--ease-standard);
}

tbody > .a-tr:hover {
  background: var(--color-surface-2);
}

.a-tr--highlighted,
tbody > .a-tr--highlighted:hover {
  background: var(--color-accent-soft);
}

.a-tr--highlighted > :deep(td:first-child) {
  border-radius: var(--radius-control) 0 0 var(--radius-control);
}

.a-tr--highlighted > :deep(td:last-child) {
  border-radius: 0 var(--radius-control) var(--radius-control) 0;
}

.a-tr--flash {
  animation: a-flash var(--duration-flash) var(--ease-in-out) infinite;
}
</style>
