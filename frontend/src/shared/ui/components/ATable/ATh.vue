<script setup lang="ts">
import AIcon from '../AIcon/AIcon.vue'

export type SortDirection = 'ascending' | 'descending' | 'none'

withDefaults(
  defineProps<{
    align?: 'start' | 'end' | 'center'
    /** Makes the header a sort button; emits "sort". */
    sort?: SortDirection
    scope?: 'col' | 'row'
    width?: string
  }>(),
  { align: 'start', sort: undefined, scope: 'col', width: undefined },
)

const emit = defineEmits<{ sort: [] }>()
</script>

<template>
  <th
    class="a-th"
    :class="`a-th--${align}`"
    :scope="scope"
    :aria-sort="sort"
    :style="width ? { width } : undefined"
  >
    <button v-if="sort" type="button" class="a-th__sort" @click="emit('sort')">
      <slot />
      <AIcon
        name="chevron-down"
        :size="12"
        class="a-th__icon"
        :class="{ 'a-th__icon--asc': sort === 'ascending', 'a-th__icon--none': sort === 'none' }"
      />
    </button>
    <slot v-else />
  </th>
</template>

<style scoped>
.a-th {
  height: 34px;
  padding: 0 var(--space-2);
  border-bottom: var(--border-width) solid var(--color-border);
  color: var(--color-text-2);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-bold);
  letter-spacing: var(--letter-spacing-label);
  text-transform: uppercase;
  white-space: nowrap;
}

.a-th--start {
  text-align: left;
}

.a-th--end {
  text-align: right;
}

.a-th--center {
  text-align: center;
}

.a-th__sort {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  padding: 0;
  border: 0;
  border-radius: var(--radius-xs);
  background: transparent;
  color: inherit;
  font: inherit;
  letter-spacing: inherit;
  text-transform: inherit;
}

.a-th__sort:hover {
  color: var(--color-text);
}

.a-th__icon {
  transition: transform var(--duration-fast) var(--ease-standard);
}

.a-th__icon--asc {
  transform: rotate(180deg);
}

.a-th__icon--none {
  opacity: 0.4;
}
</style>
