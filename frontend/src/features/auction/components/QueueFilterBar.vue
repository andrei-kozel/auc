<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ASegmented } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import type { QueueFilter } from '../check'

/** All / Needs review / Rejected, each with its count, so a filter never hides bids silently. */
const props = defineProps<{
  counts: Record<QueueFilter, number>
  /** In a line with other controls on a phone: 44 px high, frame included. */
  slim?: boolean
}>()
const filter = defineModel<QueueFilter>({ required: true })

const { t } = useI18n()
const fmt = useFormat()
const options = computed(() =>
  (['all', 'review', 'rejected'] as const).map((value) => ({
    value,
    label: t(`aiCheck.filter.${value}`, { n: fmt.num(props.counts[value]) }),
  })),
)
</script>

<template>
  <ASegmented
    v-model="filter"
    class="queue-filter"
    :class="{ 'queue-filter--slim': slim }"
    :options="options"
    :label="t('aiCheck.filter.label')"
    size="sm"
    block
    data-test="queue-filter"
  />
</template>

<style scoped>
/* As wide as their words: three counts fit side by side at 360 px, in Russian too. */
.queue-filter :deep(.a-segmented__item) {
  flex: 1 1 auto;
  padding: 0 var(--space-2);
}

.queue-filter--slim {
  flex: 1 1 auto;
  flex-wrap: nowrap;
  gap: 0;
  padding: 0;
  background: var(--color-surface);
}

/* The frame around the chosen one is part of its target. */
.queue-filter--slim :deep(.a-segmented__item) {
  padding: 0 var(--space-1);
  border: var(--space-1) solid transparent;
  border-radius: var(--radius-md);
  background-clip: padding-box;
}

.queue-filter--slim :deep(.a-segmented__item[aria-checked='true']) {
  background-color: var(--color-surface-3);
  box-shadow: none;
}

/* A mouse needs less height than a finger, and the first bid needs every line (DT-08). */
@media (min-width: 900px) and (pointer: fine) {
  .queue-filter :deep(.a-segmented__item) {
    height: 28px;
  }
}

@media (max-width: 359px) {
  .queue-filter--slim :deep(.a-segmented__item) {
    padding: 0;
    font-size: var(--font-size-sm);
  }
}
</style>
