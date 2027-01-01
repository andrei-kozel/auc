<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AEmptyState, AInput, useToast } from '@/shared/ui'
import type { Bid, Lot } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useAuctionStore } from '../store'
import { useBoardTable } from '../useBoardLayout'
import { useShortcuts } from '../shortcuts'
import type { BoardTimerProps } from '../useBoardTimer'
import { useCapabilities } from '../useCapabilities'
import { useCommand } from '../useCommand'
import AddLotForm from './AddLotForm.vue'
import BidQueue from './BidQueue.vue'
import LotCards from './LotCards.vue'
import LotTable from './LotTable.vue'
import LotTools from './LotTools.vue'
import TimerPanel from './TimerPanel.vue'

/**
 * The board in two columns, for the streamer and for a moderator: the lots on the left, the timer
 * and the queued bids on the right. Where the window is high enough the board is exactly one
 * screen (DT-01): the lots and the bids scroll inside their cards, the timer never leaves. In a
 * lower window the page scrolls and the right column stays. The dialogs belong to the parent;
 * every control follows the viewer's permissions. A phone has PhoneBoard.
 */
defineProps<{
  timer: BoardTimerProps
  bids: Bid[]
  queueSort: string
  lots: Lot[]
  lotSort: string
  showChances: boolean
  hideAmounts: boolean
  readonly: boolean
  /** Leave the export out: it would reveal hidden amounts. */
  hideExport?: boolean
  lotsEmpty: string
}>()
const emit = defineEmits<{
  'update:queueSort': [value: string]
  split: [bid: Bid]
  bids: [lotId: string]
  merge: [lotId: string]
  editing: [lotId: string, on: boolean]
}>()
const search = defineModel<string>('search', { required: true })

const { t } = useI18n()
const { shortcutTitle } = useShortcuts()
const fmt = useFormat()
const toast = useToast()
const store = useAuctionStore()
const caps = useCapabilities()
const place = useCommand()
const table = useBoardTable()

const addLot = ref<InstanceType<typeof AddLotForm>>()
const searchInput = ref<InstanceType<typeof AInput>>()
const queue = ref<InstanceType<typeof BidQueue>>()
const clock = ref<InstanceType<typeof TimerPanel>>()

/** An ended auction has no timer to run and no bids to wait for: the lots take the width (PG-10). */
const hasSide = computed(() => store.isLive || store.pending.length > 0)

async function dropBid(lotId: string, bidId: string, hideAmounts: boolean) {
  if (!caps.canCommand('queue.place')) return
  const lot = store.live?.lots[lotId]
  const bid = store.pending.find((b) => b.id === bidId)
  const result = await place.run('queue.place', { bidId, lotId })
  if (result && lot && bid)
    toast.show({
      message:
        caps.hideBidAmounts(hideAmounts) || bid.amount === undefined
          ? t('queue.placedToastHidden', { name: lot.name })
          : t('queue.placedToast', { amount: fmt.num(bid.amount), name: lot.name }),
      tone: 'success',
    })
}

defineExpose({
  toggle: () => clock.value?.toggle(),
  reset: () => clock.value?.reset(),
  add: (steps: number) => clock.value?.add(steps),
  focusQueue: () => queue.value?.focusQueue(),
  focusAdd: () => queue.value?.focusAdd(),
  focusSearch: () => searchInput.value?.focus(),
  focusAddLot: () => addLot.value?.focus(),
})
</script>

<template>
  <div class="desk" :class="{ 'desk--one': !hasSide }" data-test="wide-board">
    <section class="desk__lots" aria-labelledby="lots-title">
      <div class="desk__head">
        <h2 id="lots-title" class="desk__h2">{{ t('lots.title') }}</h2>
        <LotTools v-if="table" :hide-export="hideExport" />
        <div class="desk__search" :title="shortcutTitle(t('lotsPanel.search'), 'focusSearch')">
          <AInput
            ref="searchInput"
            v-model="search"
            type="search"
            variant="search"
            icon-start="search"
            size="sm"
            :label="t('lotsPanel.search')"
            hide-label
            :placeholder="t('lotsPanel.searchPlaceholder')"
            data-test="lot-search"
          />
        </div>
        <LotTools v-if="!table" compact :hide-export="hideExport" />
      </div>

      <AddLotForm v-if="!readonly && caps.canCommand('lot.add')" ref="addLot" />

      <div v-if="lots.length && !table" class="desk__cards a-scroll" data-test="lots-scroll">
        <LotCards
          line
          :lots="lots"
          :show-chances="showChances"
          :hide-amounts="hideAmounts"
          :readonly="readonly"
          @drop-bid="(lotId, bidId) => dropBid(lotId, bidId, hideAmounts)"
          @bids="(id) => emit('bids', id)"
          @merge="(id) => emit('merge', id)"
        />
      </div>
      <LotTable
        v-else-if="lots.length"
        :lots="lots"
        :lot-sort="lotSort"
        :show-chances="showChances"
        :hide-amounts="hideAmounts"
        :readonly="readonly"
        :static="store.lotCount > 100"
        @drop-bid="(lotId, bidId) => dropBid(lotId, bidId, hideAmounts)"
        @bids="(id) => emit('bids', id)"
        @merge="(id) => emit('merge', id)"
        @editing="(id, on) => emit('editing', id, on)"
      />
      <AEmptyState
        v-else-if="search.trim()"
        :title="t('lots.noMatchesTitle', { query: search.trim() })"
        :description="t('lots.noMatchesDescription')"
        icon="search"
        :heading-level="3"
      />
      <AEmptyState
        v-else
        :title="t('lots.emptyTitle')"
        :description="lotsEmpty"
        icon="gavel"
        tone="accent"
        :heading-level="3"
      />
      <p v-if="search.trim() && lots.length" class="desk__shown a-num">
        {{
          t('lotsPanel.shown', {
            shown: fmt.num(lots.length),
            total: fmt.num(store.lotCount),
          })
        }}
      </p>
    </section>

    <aside v-if="hasSide" class="desk__side">
      <TimerPanel v-if="store.isLive" ref="clock" v-bind="timer" />
      <BidQueue
        ref="queue"
        class="desk__queue"
        :bids="bids"
        :sort="queueSort"
        :readonly="readonly"
        :hide-amounts="hideAmounts"
        @update:sort="(value) => emit('update:queueSort', value)"
        @split="(bid) => emit('split', bid)"
      />
    </aside>
  </div>
</template>

<style scoped>
.desk {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(360px, 23vw, 460px);
  gap: var(--space-3);
  min-width: 0;
}

.desk.desk--one {
  grid-template-columns: minmax(0, 1fr);
}

.desk__lots {
  display: flex;
  flex-direction: column;
  gap: var(--space-2-5);
  min-width: 0;
  min-height: 0;
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.desk__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.desk__h2 {
  flex: none;
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-medium);
}

.desk__search {
  flex: 1 1 0;
  min-width: 0;
  max-width: 280px;
  margin-inline-start: auto;
}

.desk__shown {
  padding: 0 var(--space-2);
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

/* The scrollbar sits in the card's padding; the room at the sides is for focus rings. */
.desk__cards {
  min-height: 0;
  margin: 0 calc(-1 * var(--space-3)) 0 calc(-1 * var(--space-1));
  padding: 0 var(--space-2) 0 var(--space-1);
}

.desk__side {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
  min-height: 0;
}

/* The lots need the width more than the bids do: at 1100 px the table just fits. */
@media (max-width: 1159px) {
  .desk {
    grid-template-columns: minmax(0, 1fr) 320px;
  }
}

/* Half a window. */
@media (max-width: 1099px) {
  .desk__search {
    max-width: none;
  }
}

/* The board is what is left of one screen: more height goes to rows, not to empty gaps. */
@media (min-height: 600px) {
  .desk {
    flex: 1 1 0;
    /* Several notices above it: the page scrolls rather than leaving no room for the lots. */
    min-height: 420px;
  }

  .desk__side > .desk__queue {
    flex: 1 1 0;
  }
}

/* A window as low as a zoomed-in laptop's: the page scrolls, the timer and the bids stay. */
@media (max-height: 599px) {
  .desk__side {
    position: sticky;
    top: var(--space-3);
    align-self: start;
    max-height: calc(100dvh - 2 * var(--space-3));
  }

  .desk__side > .desk__queue {
    flex: 0 1 auto;
    min-height: 200px;
  }
}
</style>
