<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AIcon, ATable, ATh, useFocusRecovery } from '@/shared/ui'
import type { Lot } from '@/shared/api/contract'
import { useAuctionStore } from '../store'
import { useFirstRows } from '../useFirstRows'
import { useTypesDiffer } from '../useLotTypes'
import LotRow from './LotRow.vue'

/** The lot table (design 1). Rows come sorted and filtered by the board. */
const props = defineProps<{
  lots: Lot[]
  /** "number", else by amount: its column has the arrow. */
  lotSort?: string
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

const byNumber = computed(() => props.lotSort === 'number')
/** The Type column shows only while it tells the lots apart (UX-04). */
const showType = useTypesDiffer()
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
const columns = computed(() => 5 + Number(props.showChances) + Number(showType.value))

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
  virtual.value
    ? Math.min(
        Math.max(0, Math.floor(scrollTop.value / rowHeight.value) - overscan),
        Math.max(0, props.lots.length - 1),
      )
    : 0,
)
const end = computed(() =>
  virtual.value
    ? Math.max(
        start.value,
        Math.min(
          props.lots.length,
          Math.ceil((scrollTop.value + viewport.value) / rowHeight.value) + overscan,
        ),
      )
    : props.lots.length,
)
const rows = useFirstRows(() =>
  virtual.value ? props.lots.slice(start.value, end.value) : props.lots,
)
const padTop = computed(() => start.value * rowHeight.value)
const padBottom = computed(() => (props.lots.length - end.value) * rowHeight.value)

/** Keeps the remembered scroll position inside the table after the lot count drops. */
function clampScroll() {
  const max = Math.max(0, props.lots.length * rowHeight.value - viewport.value)
  if (scrollTop.value <= max) return
  scrollTop.value = max
  const el = scroller()
  if (el) el.scrollTop = max
}

const tableEl = computed(() => scroller())
// After a deleted or merged lot's row disappears, keep focus on the row now in its place. A row
// that only scrolled out of the window still exists and is left alone.
useFocusRecovery(
  tableEl,
  'tr[data-test="lot-row"]',
  () => props.lots,
  undefined,
  (item) => {
    const id = (item as HTMLElement).dataset.lotId
    return id !== undefined && props.lots.some((lot) => lot.id === id)
  },
)

// The scroll container's height follows the window (max-height uses dvh): re-measure on resize.
let resize: ResizeObserver | undefined
function observe(on: boolean) {
  resize?.disconnect()
  resize = undefined
  const el = scroller()
  if (!on || !el || typeof ResizeObserver === 'undefined') return
  resize = new ResizeObserver(() => measure())
  resize.observe(el)
}

onMounted(() =>
  nextTick(() => {
    measure()
    observe(virtual.value)
  }),
)
onBeforeUnmount(() => observe(false))
watch(virtual, (on) => {
  if (!on) {
    // A short table does not scroll: forget the old position, or switching back to windowing
    // would render the slice for a scroll offset the element no longer has (a blank table).
    scrollTop.value = 0
    observe(false)
    return
  }
  void nextTick(() => {
    const el = scroller()
    scrollTop.value = el?.scrollTop ?? 0
    measure()
    observe(true)
  })
})
watch(
  () => props.lots.length,
  () => {
    if (virtual.value) clampScroll()
  },
)
</script>

<template>
  <ATable
    ref="table"
    :caption="t('lots.tableCaption')"
    hide-caption
    sticky-header
    fill
    :min-width="showType ? '720px' : '604px'"
    class="lot-table"
    :class="{ 'lot-table--static': static }"
    :max-height="virtual ? 'max(480px, calc(100dvh - 200px))' : undefined"
    @scroll.passive="onScroll"
  >
    <thead>
      <tr>
        <ATh width="var(--lot-col-number)" :aria-sort="byNumber ? 'ascending' : undefined">
          <span
            class="lot-table__sorted"
            :title="byNumber ? t('lotsPanel.sortedByNumber') : undefined"
          >
            {{ t('lots.colNumber') }}
            <AIcon v-if="byNumber" name="chevron-down" :size="12" class="lot-table__up" />
          </span>
        </ATh>
        <!-- The name column takes what the others leave; their widths are in the styles below. -->
        <ATh>{{ t('lots.colLot') }}</ATh>
        <ATh v-if="showType" width="116px">{{ t('lots.colType') }}</ATh>
        <ATh
          align="end"
          width="var(--lot-col-total)"
          :aria-sort="byNumber ? undefined : 'descending'"
        >
          <span
            class="lot-table__sorted"
            :title="byNumber ? undefined : t('lotsPanel.sortedByAmount')"
          >
            <AIcon v-if="!byNumber" name="chevron-down" :size="12" />
            {{ t('lots.colTotal') }}
          </span>
        </ATh>
        <ATh v-if="showChances" width="var(--lot-col-chance)">{{ t('lots.colChance') }}</ATh>
        <ATh width="var(--lot-col-contributors)">{{ t('lots.colContributors') }}</ATh>
        <ATh align="end" width="112px" class="lot-table__actions"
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
        :show-type="showType"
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
/*
 * Column widths follow the panel, not the window: from 880 px (a 1440 px window) name,
 * chance and contributors share the extra width about 3 : 1 : 1. Below that (820 px of table in a
 * 1360 px window) the name takes what fixed columns leave, and below 800 px (740 at 1280) the
 * chance has no bar, so everything fits beside the sticky actions without scrolling sideways.
 */
.lot-table {
  container: lot-table / inline-size;
}

.lot-table :deep(table) {
  --lot-col-number: 52px;
  --lot-col-total: 104px;
  --lot-col-chance: 16%;
  --lot-col-contributors: 16%;
}

@container lot-table (max-width: 879px) {
  .lot-table :deep(table) {
    --lot-col-number: 48px;
    --lot-col-total: 96px;
    --lot-col-chance: 128px;
    --lot-col-contributors: 124px;
  }
}

@container lot-table (max-width: 799px) {
  .lot-table :deep(table) {
    --lot-col-chance: 80px;
    --lot-col-contributors: 120px;
  }
}

/* Keep keyboard-focused cells clear of what sticks: the 112 px actions column and the names of the
   columns. The scrollbar sits in the card's padding. */
.lot-table {
  scroll-padding: 34px 112px 0 0;
}

.lot-table__sorted {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  vertical-align: middle;
}

.lot-table__up {
  transform: rotate(180deg);
}

/* Sticks to the right edge like the rows' action cells (LotRow), above them while scrolling. */
.lot-table__actions {
  position: sticky;
  right: 0;
  z-index: calc(var(--z-sticky) + 1);
}

.lot-table__pad td {
  padding: 0;
  border: 0;
}

.lot-table--static :deep(*) {
  transition: none !important;
  animation: none !important;
}
</style>
