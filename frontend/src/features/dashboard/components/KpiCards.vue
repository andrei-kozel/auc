<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DashboardSummary } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { formatMoney } from '../format'

/** Auctions, points (with where they came from), active viewers and money donations. */
const props = defineProps<{ summary: DashboardSummary }>()
const { t, locale } = useI18n()
const fmt = useFormat()

const split = computed(() => {
  const totals = props.summary.totals
  const parts = [
    { key: 'channelPoints', value: totals.channelPoints },
    { key: 'donations', value: totals.donations },
    { key: 'manual', value: totals.manual },
  ] as const
  // Negative manual corrections can make a part negative: the bar shows only what was added.
  const positive = parts.reduce((sum, p) => sum + Math.max(0, p.value), 0)
  return parts.map((p) => ({
    ...p,
    share: positive > 0 ? (Math.max(0, p.value) / positive) * 100 : 0,
  }))
})

const money = computed(() =>
  props.summary.totals.money
    .map((m) => formatMoney(m.amount, m.currency, locale.value))
    .join(' · '),
)
</script>

<template>
  <section class="kpis" :aria-label="t('dashboard.kpi.label')" data-test="dashboard-kpis">
    <div class="kpi">
      <span class="kpi__label">{{ t('dashboard.kpi.auctions') }}</span>
      <span class="kpi__value" data-test="kpi-auctions">{{ fmt.num(summary.auctions.total) }}</span>
    </div>
    <div class="kpi kpi--accent">
      <span class="kpi__label">{{ t('dashboard.kpi.points') }}</span>
      <span class="kpi__value" data-testid="truncation-check" data-test="kpi-points">{{
        fmt.num(summary.totals.points)
      }}</span>
      <div class="kpi__split" role="img" :aria-label="t('dashboard.kpi.split')">
        <span
          v-for="part in split"
          :key="part.key"
          class="kpi__segment"
          :class="`kpi__segment--${part.key}`"
          :style="{ width: `${part.share}%` }"
        />
      </div>
      <dl class="kpi__parts" data-test="kpi-split">
        <div v-for="part in split" :key="part.key" class="kpi__part">
          <dt>
            <span class="kpi__dot" :class="`kpi__segment--${part.key}`" aria-hidden="true" />
            {{ t(`dashboard.kpi.${part.key}`) }}
          </dt>
          <dd>{{ fmt.num(part.value) }}</dd>
        </div>
      </dl>
    </div>
    <div class="kpi">
      <span class="kpi__label">{{ t('dashboard.kpi.viewers') }}</span>
      <span class="kpi__value" data-test="kpi-viewers">{{ fmt.num(summary.activeViewers) }}</span>
    </div>
    <div v-if="summary.totals.money.length" class="kpi kpi--wide">
      <span class="kpi__label">{{ t('dashboard.kpi.money') }}</span>
      <span
        class="kpi__value kpi__value--money"
        data-testid="truncation-check"
        data-test="kpi-money"
        >{{ money }}</span
      >
    </div>
  </section>
</template>

<style scoped>
.kpis {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  grid-auto-flow: dense;
  gap: var(--space-3);
}

.kpi {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

/* Two columns: auctions and viewers side by side, the points and the money across both. */
.kpi--accent,
.kpi--wide {
  grid-column: 1 / -1;
}

/* Wider, all (four with the money) are in one row and one height. */
@media (min-width: 768px) {
  .kpis {
    grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
    gap: var(--space-4);
  }

  .kpi--accent,
  .kpi--wide {
    grid-column: auto;
  }
}

.kpi__label {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.kpi__value {
  font-family: var(--font-display);
  font-size: var(--font-size-4xl);
  font-weight: var(--font-weight-semibold);
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}

/* Side by side on a phone: a label of two lines does not push its number out of line. */
@media (max-width: 767px) {
  .kpi__value {
    margin-top: auto;
  }
}

.kpi__value--money {
  font-size: var(--font-size-2xl);
}

.kpi__split {
  display: flex;
  height: var(--space-2);
  overflow: hidden;
  border-radius: var(--radius-pill);
  background: var(--color-surface-3);
}

.kpi__segment--channelPoints {
  background: var(--color-accent);
}

.kpi__segment--donations {
  background: var(--color-type-movies);
}

.kpi__segment--manual {
  background: var(--color-type-other);
}

.kpi__parts {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin: 0;
  font-size: var(--font-size-md);
}

/* A number too long to stand beside its label goes under it. */
.kpi__part {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  gap: 0 var(--space-3);
}

.kpi__part dt {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  color: var(--color-text-2);
}

.kpi__part dd {
  margin: 0 0 0 auto;
  font-variant-numeric: tabular-nums;
}

.kpi__dot {
  width: var(--space-2);
  height: var(--space-2);
  border-radius: var(--radius-pill);
}
</style>
