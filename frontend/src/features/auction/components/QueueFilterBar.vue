<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ASegmented } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import type { QueueFilter } from '../check'

/** All / Needs review / Rejected, each with its count, so a filter never hides bids silently. */
const props = defineProps<{ counts: Record<QueueFilter, number> }>()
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
</style>
