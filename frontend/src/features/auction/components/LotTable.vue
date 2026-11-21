<script setup lang="ts">
import { computed, nextTick, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ATable, ATh, useFocusRecovery } from '@/shared/ui'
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
  editing: [lotId: string, on: boolean]
  bids: [lotId: string]
  merge: [lotId: string]
}>()

const { t } = useI18n()
const store = useAuctionStore()

const maxChance = computed(() =>
  props.lots.reduce((max, lot) => Math.max(max, store.chance(lot.id) ?? 0), 0),
)

// ── windowing: above this many rows only the visible slice (plus overscan) is rendered ──
const windowFrom = 200
const overscan = 12
const virtual = computed(() => props.lots.length > windowFrom)
const table = ref<InstanceType<typeof ATable>>()
const scrollTop = ref(0)
const viewport = ref(720)
const rowHeight = ref(47)
const columns = computed(() => (props.showChances ? 7 : 6))

function scroller(): HTMLElement | undefined {
  return (table.value?.$el as HTMLElement | undefined) ?? undefined
}

function measure() {
  const el = scroller()
  if (!el) return
  if (el.clientHeight > 0) viewport.value = el.clientHeight
  const row = el.querySelector<HTMLElement>('tbody tr[data-test="lot-row"]')
  if (row && row.offsetHeight > 0) rowHeight.value = row.offsetHeight
}

function onScroll(event: Event) {
  // Vue batches the resulting re-render into one per tick, so no extra throttling is needed.
  const el = (event.currentTarget as HTMLElement | null) ?? scroller()
  if (!virtual.value || !el) return
  scrollTop.value = el.scrollTop
  measure()
}

const start = computed(() =>
  virtual.value ? Math.max(0, Math.floor(scrollTop.value / rowHeight.value) - overscan) : 0,
)
const end = computed(() =>
  virtual.value
    ? Math.min(
        props.lots.length,
        Math.ceil((scrollTop.value + viewport.value) / rowHeight.value) + overscan,
      )
    : props.lots.length,
)
const rows = computed(() => (virtual.value ? props.lots.slice(start.value, end.value) : props.lots))
const padTop = computed(() => start.value * rowHeight.value)
const padBottom = computed(() => (props.lots.length - end.value) * rowHeight.value)

const tableEl = computed(() => scroller())
// After a deleted or merged lot's row disappears, keep focus on the row now in its place.
useFocusRecovery(tableEl, 'tr[data-test="lot-row"]', rows)

onMounted(() => void nextTick(measure))
watch(virtual, (on) => {
  if (on) void nextTick(measure)
})
</script>

<template>
  <ATable
    ref="table"
    :caption="t('lots.tableCaption')"
    hide-caption
    sticky-header
    min-width="860px"
    class="lot-table"
    :class="{ 'lot-table--static': static }"
    :max-height="virtual ? 'max(480px, calc(100dvh - 200px))' : undefined"
    @scroll.passive="onScroll"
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
      <tr v-if="padTop > 0" aria-hidden="true" class="lot-table__pad">
        <td :colspan="columns" :style="{ height: `${padTop}px` }" />
      </tr>
      <LotRow
        v-for="lot in rows"
        :key="lot.id"
        :lot="lot"
        :chance="store.chance(lot.id)"
        :leader="store.leaderId === lot.id"
        :show-chances="showChances"
        :hide-amounts="hideAmounts"
        :readonly="readonly"
        :max-chance="maxChance"
        @drop-bid="(bidId) => emit('dropBid', lot.id, bidId)"
        @bids="emit('bids', lot.id)"
        @merge="emit('merge', lot.id)"
        @editing="(on) => emit('editing', lot.id, on)"
      />
      <tr v-if="padBottom > 0" aria-hidden="true" class="lot-table__pad">
        <td :colspan="columns" :style="{ height: `${padBottom}px` }" />
      </tr>
    </tbody>
  </ATable>
</template>

<style scoped>
.lot-table__pad td {
  padding: 0;
  border: 0;
}

.lot-table--static :deep(*) {
  transition: none !important;
  animation: none !important;
}
</style>
