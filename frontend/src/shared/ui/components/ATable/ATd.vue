<script setup lang="ts">
withDefaults(
  defineProps<{
    align?: 'start' | 'end' | 'center'
    /** Tabular figures, right-aligned by convention. */
    numeric?: boolean
    /** Muted text (row number, meta). */
    muted?: boolean
  }>(),
  { align: undefined },
)
</script>

<template>
  <td
    class="a-td"
    :class="[
      `a-td--${align ?? (numeric ? 'end' : 'start')}`,
      { 'a-num': numeric, 'a-td--muted': muted },
    ]"
  >
    <slot />
  </td>
</template>

<style scoped>
.a-td {
  height: var(--a-table-row, 46px);
  padding: 0 var(--space-2);
  border-bottom: var(--border-width) solid var(--color-border);
  vertical-align: middle;
}

.a-td--start {
  text-align: left;
}

.a-td--end {
  text-align: right;
}

.a-td--center {
  text-align: center;
}

.a-td--muted {
  color: var(--color-text-2);
  font-weight: var(--font-weight-semibold);
}
</style>
