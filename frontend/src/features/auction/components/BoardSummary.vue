<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AKpi } from '@/shared/ui'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { useAuctionStore } from '../store'
import { topLots } from '../derive'

/** Summary tiles above the table (design 1), including the M1-12 limits. */
const props = defineProps<{ hideAmounts: boolean }>()

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()

const masked = maskedAmount
const limits = computed(() => store.live?.limits)

function limitDelta(count: number, max: number | undefined) {
  if (!max) return { delta: undefined, tone: 'neutral' as const }
  if (count >= max) return { delta: t('summary.atLimit'), tone: 'danger' as const }
  if (count >= max * 0.9) return { delta: t('summary.nearLimit'), tone: 'danger' as const }
  return { delta: undefined, tone: 'neutral' as const }
}

const bids = computed(() => limitDelta(store.bidCount, limits.value?.maxBids))
const lots = computed(() => limitDelta(store.lotCount, limits.value?.maxLots))

const leader = computed(() => {
  const id = store.leaderId
  const lot = id ? store.lotById(id) : undefined
  if (lot) {
    const chance = store.chance(lot.id)
    return {
      name: lot.name,
      detail: t('summary.leadingValue', {
        amount: props.hideAmounts ? masked : fmt.num(lot.effective),
        chance: chance === null ? '—' : fmt.pct(chance),
      }),
    }
  }
  const tied = topLots(store.orderedLots)
  return {
    name: tied.length > 1 ? t('summary.leadingTie') : t('summary.leadingNone'),
    detail: undefined,
  }
})
</script>

<template>
  <section class="summary" :aria-label="t('summary.label')" data-test="board-summary">
    <AKpi
      :label="t('summary.total')"
      :value="
        hideAmounts ? masked : t('summary.totalValue', { amount: fmt.num(store.totalAmount) })
      "
      data-test="summary-total"
    />
    <AKpi
      :label="t('summary.bids')"
      :value="
        t('summary.ofLimit', { count: fmt.num(store.bidCount), max: fmt.num(limits?.maxBids ?? 0) })
      "
      :delta="bids.delta"
      :delta-tone="bids.tone"
      data-test="summary-bids"
    />
    <AKpi
      :label="t('summary.lots')"
      :value="
        t('summary.ofLimit', { count: fmt.num(store.lotCount), max: fmt.num(limits?.maxLots ?? 0) })
      "
      :delta="lots.delta"
      :delta-tone="lots.tone"
      data-test="summary-lots"
    />
    <AKpi
      v-if="store.isLive"
      :label="t('summary.leading')"
      :value="leader.name"
      :delta="hideAmounts ? undefined : leader.detail"
      delta-tone="neutral"
      accent
      data-test="summary-leader"
    />
  </section>
</template>

<style scoped>
.summary {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(220px, 1fr));
  gap: var(--space-4);
}
</style>
