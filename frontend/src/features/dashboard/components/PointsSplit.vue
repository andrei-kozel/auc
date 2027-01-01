<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DashboardSummary } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'

/** Where the points came from: a bar and the three parts, under each other or `wide` in a row. */
const props = defineProps<{ totals: DashboardSummary['totals']; wide?: boolean }>()
const { t } = useI18n()
const fmt = useFormat()

const split = computed(() => {
  const parts = [
    { key: 'channelPoints', value: props.totals.channelPoints },
    { key: 'donations', value: props.totals.donations },
    { key: 'manual', value: props.totals.manual },
  ] as const
  // Negative manual corrections can make a part negative: the bar shows only what was added.
  const positive = parts.reduce((sum, p) => sum + Math.max(0, p.value), 0)
  return parts.map((p) => ({
    ...p,
    share: positive > 0 ? (Math.max(0, p.value) / positive) * 100 : 0,
  }))
})
</script>

<template>
  <div class="split__bar" role="img" :aria-label="t('dashboard.kpi.split')">
    <span
      v-for="part in split"
      :key="part.key"
      :class="`split__segment--${part.key}`"
      :style="{ width: `${part.share}%` }"
    />
  </div>
  <dl class="split__parts" :class="{ 'split__parts--wide': wide }" data-test="kpi-split">
    <div v-for="part in split" :key="part.key" class="split__part">
      <dt>
        <span class="split__dot" :class="`split__segment--${part.key}`" aria-hidden="true" />
        {{ t(`dashboard.kpi.${part.key}`) }}
      </dt>
      <dd>{{ fmt.num(part.value) }}</dd>
    </div>
  </dl>
</template>

<style scoped>
.split__bar {
  display: flex;
  height: var(--space-2);
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.split__segment--channelPoints {
  background: var(--color-accent);
}

.split__segment--donations {
  background: var(--color-type-movies);
}

.split__segment--manual {
  background: var(--color-type-other);
}

.split__parts {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin: 0;
  font-size: var(--font-size-md);
}

/* A number too long to stand beside its label goes under it. */
.split__part {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 0 var(--space-3);
}

.split__part dt {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--color-text-2);
}

.split__part dd {
  margin: 0 0 0 auto;
  font-variant-numeric: tabular-nums;
}

.split__dot {
  width: var(--space-2);
  height: var(--space-2);
  border-radius: var(--radius-pill);
}

/* Beside each other, each number under its label. */
.split__parts--wide {
  flex-direction: row;
  justify-content: space-between;
  gap: var(--space-4);
}

.split__parts--wide > .split__part {
  flex-direction: column;
  line-height: 1.3;
}

.split__parts--wide dd {
  margin: 0;
  padding-inline-start: var(--space-4);
}
</style>
