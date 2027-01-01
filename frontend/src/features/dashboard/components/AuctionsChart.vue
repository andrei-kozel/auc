<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ASegmented } from '@/shared/ui'
import type { DashboardBucket } from '@/shared/api/generated/dto'
import { BuiltinAuctionTypes } from '@/shared/api/contract'
import { chipType } from '@/features/auction/auctionTypes'
import type { Bucket } from '../range'
import { bucketLabel } from '../format'

/**
 * Auctions per week or month, stacked by type (custom types count as "Other"). Each bar is a
 * list item with its count in words, so the chart reads without the picture.
 */
const props = defineProps<{ series: DashboardBucket[] }>()
const bucket = defineModel<Bucket>('bucket', { required: true })
const { t, locale } = useI18n()

const options = computed(() => [
  { value: 'week' as const, label: t('dashboard.chart.bucketWeek') },
  { value: 'month' as const, label: t('dashboard.chart.bucketMonth') },
])

const max = computed(() => Math.max(1, ...props.series.map((b) => b.count)))

const bars = computed(() =>
  props.series.map((b) => {
    const byType = new Map<string, number>()
    for (const part of b.byType) {
      const key = chipType(part.type)
      byType.set(key, (byType.get(key) ?? 0) + part.count)
    }
    const label = bucketLabel(b.start, bucket.value, locale.value)
    return {
      start: b.start,
      label,
      text: t('dashboard.chart.bar', { date: label, n: b.count }, b.count),
      height: (b.count / max.value) * 100,
      segments: BuiltinAuctionTypes.filter((type) => byType.has(type)).map((type) => ({
        type,
        share: b.count ? ((byType.get(type) ?? 0) / b.count) * 100 : 0,
      })),
    }
  }),
)
const empty = computed(() => props.series.every((b) => b.count === 0))
</script>

<template>
  <section class="chart" data-test="dashboard-chart">
    <header class="chart__head">
      <h2 class="chart__title">{{ t(`dashboard.chart.${bucket}`) }}</h2>
      <ASegmented
        v-model="bucket"
        :options="options"
        :label="t('dashboard.chart.bucket')"
        size="sm"
      />
    </header>
    <p v-if="empty" class="chart__empty">{{ t('dashboard.chart.empty') }}</p>
    <template v-else>
      <ol class="chart__bars">
        <li v-for="bar in bars" :key="bar.start" class="chart__bar" data-test="chart-bar">
          <span class="a-visually-hidden">{{ bar.text }}</span>
          <span class="chart__stack" :style="{ height: `${bar.height}%` }" aria-hidden="true">
            <span
              v-for="segment in bar.segments"
              :key="segment.type"
              class="chart__segment"
              :style="{
                height: `${segment.share}%`,
                background: `var(--color-type-${segment.type})`,
              }"
            />
          </span>
          <span class="chart__label" aria-hidden="true">{{ bar.label }}</span>
        </li>
      </ol>
      <ul class="chart__legend" :aria-label="t('dashboard.chart.legend')">
        <li v-for="type in BuiltinAuctionTypes" :key="type" class="chart__key">
          <span
            class="chart__dot"
            :style="{ background: `var(--color-type-${type})` }"
            aria-hidden="true"
          />
          {{ t(`auctionTypes.${type}`) }}
        </li>
      </ul>
    </template>
  </section>
</template>

<style scoped>
.chart {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.chart__head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-3);
}

.chart__title {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.chart__empty {
  color: var(--color-text-2);
}

.chart__bars {
  display: flex;
  align-items: stretch;
  gap: var(--space-1);
  flex: 1 0 auto;
  height: calc(var(--space-16) * 3);
  margin: 0;
  padding: 0 0 var(--space-6);
  position: relative;
  overflow-x: auto;
  list-style: none;
}

.chart__bar {
  position: relative;
  display: flex;
  flex: 1 0 var(--space-4);
  /* A few bars stay bars instead of filling the chart. */
  max-width: var(--space-12);
  flex-direction: column;
  justify-content: flex-end;
  min-width: var(--space-4);
}

.chart__stack {
  display: flex;
  flex-direction: column-reverse;
  min-height: var(--space-0-5);
  overflow: hidden;
  border-radius: var(--radius-xs) var(--radius-xs) 0 0;
  background: var(--color-surface-3);
}

.chart__segment {
  display: block;
  width: 100%;
}

.chart__label {
  position: absolute;
  top: 100%;
  left: 50%;
  margin-top: var(--space-1);
  transform: translateX(-50%);
  color: var(--color-text-3);
  font-size: var(--font-size-2xs);
  white-space: nowrap;
}

/* The end labels stay inside the chart. */
.chart__bar:first-child .chart__label {
  left: 0;
  transform: none;
}

.chart__bar:last-child:not(:first-child) .chart__label {
  right: 0;
  left: auto;
  transform: none;
}

/* Every other label when bars are narrow. */
.chart__bars:has(> :nth-child(9)) .chart__bar:nth-child(even) .chart__label {
  visibility: hidden;
}

.chart__legend {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1) var(--space-4);
  margin: 0;
  padding: 0;
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  list-style: none;
}

.chart__key {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1-5);
}

.chart__dot {
  width: var(--space-2);
  height: var(--space-2);
  border-radius: var(--radius-pill);
}
</style>
