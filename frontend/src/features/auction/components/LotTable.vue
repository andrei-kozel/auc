<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ATable, ATh } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import LotRow from './LotRow.vue'

/** The lot table (design 1). Rows come sorted and filtered by the board. */
const props = defineProps<{
  lots: Lot[]
  showChances: boolean
  hideAmounts: boolean
  readonly: boolean
  /** More than 100 lots: no animations (SPEC). */
  static?: boolean
}>()
const emit = defineEmits<{
  dropBid: [lotId: string, bidId: string]
  bids: [lotId: string]
  merge: [lotId: string]
}>()

const { t } = useI18n()
const store = useAuctionStore()

const maxChance = computed(() =>
  props.lots.reduce((max, lot) => Math.max(max, store.chance(lot.id) ?? 0), 0),
)
</script>

<template>
  <ATable
    :caption="t('lots.tableCaption')"
    hide-caption
    sticky-header
    min-width="860px"
    class="lot-table"
    :class="{ 'lot-table--static': static }"
  >
    <thead>
      <tr>
        <ATh width="56px">{{ t('lots.colNumber') }}</ATh>
        <ATh>{{ t('lots.colLot') }}</ATh>
        <ATh width="110px">{{ t('lots.colType') }}</ATh>
        <ATh align="end" width="110px">{{ t('lots.colTotal') }}</ATh>
        <ATh v-if="showChances" width="150px">{{ t('lots.colChance') }}</ATh>
        <ATh width="190px">{{ t('lots.colContributors') }}</ATh>
        <ATh align="end" width="120px"
          ><span class="a-visually-hidden">{{ t('lots.colActions') }}</span></ATh
        >
      </tr>
    </thead>
    <tbody>
      <LotRow
        v-for="lot in lots"
        :key="lot.id"
        :lot="lot"
        :chance="store.chance(lot.id)"
        :leader="store.leaderId === lot.id"
        :contributors="store.contributors(lot.id)"
        :show-chances="showChances"
        :hide-amounts="hideAmounts"
        :readonly="readonly"
        :max-chance="maxChance"
        @drop-bid="(bidId) => emit('dropBid', lot.id, bidId)"
        @bids="emit('bids', lot.id)"
        @merge="emit('merge', lot.id)"
      />
    </tbody>
  </ATable>
</template>

<style scoped>
.lot-table--static :deep(*) {
  transition: none !important;
  animation: none !important;
}
</style>
