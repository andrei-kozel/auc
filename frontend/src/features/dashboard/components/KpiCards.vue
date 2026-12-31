<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DashboardSummary } from '@/shared/api/generated/dto'
import { useFormat } from '@/shared/i18n/format'
import { useMediaQuery } from '@/shared/lib/useMediaQuery'
import { formatMoney } from '../format'
import PointsSplit from './PointsSplit.vue'

/** Auctions, points (with where they came from), active viewers and money donations. */
const props = defineProps<{ summary: DashboardSummary }>()
const { t, locale } = useI18n()
const fmt = useFormat()
/** The split of the points has a card of its own. */
const wide = useMediaQuery('(min-width: 900px)')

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
      <PointsSplit v-if="!wide" :totals="summary.totals" />
    </div>
    <div class="kpi">
      <span class="kpi__label">{{ t('dashboard.kpi.viewers') }}</span>
      <span class="kpi__value" data-test="kpi-viewers">{{ fmt.num(summary.activeViewers) }}</span>
    </div>
    <div v-if="wide" class="kpi kpi--split">
      <PointsSplit :totals="summary.totals" wide />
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

/* Low cards of one height, the split of the points in one of its own (DT-11): beside the numbers
   where all fit; else, and with the money, in a second row. */
@media (min-width: 900px) {
  .kpis {
    grid-template-columns: repeat(6, minmax(0, 1fr));
  }

  .kpi {
    grid-column: span 2;
    gap: var(--space-1);
    justify-content: center;
    min-height: 84px;
    padding-block: var(--space-3);
  }

  .kpi--split {
    grid-column: 1 / -1;
    gap: var(--space-2);
  }

  .kpi--wide,
  .kpi--split:has(+ .kpi--wide) {
    grid-column: span 3;
  }
}

@media (min-width: 1200px) {
  .kpis:not(:has(.kpi--wide)) {
    grid-template-columns:
      minmax(max-content, 1fr) minmax(max-content, 1.2fr) minmax(max-content, 1fr)
      minmax(0, 2.6fr);
  }

  .kpis:not(:has(.kpi--wide)) > .kpi {
    grid-column: auto;
  }
}
</style>
