<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AEmptyState, AInput, useToast } from '@/shared/ui'
import type { DisplayView, Moderating } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useShownChecks } from '@/features/ai/useShownChecks'
import { defaultSettings } from '@/features/settings/store'
import { useAuctionStore } from '@/features/auction/store'
import { useCapabilities } from '@/features/auction/useCapabilities'
import { useCommand } from '@/features/auction/useCommand'
import BoardTopBar from '@/features/auction/components/BoardTopBar.vue'
import AddLotForm from '@/features/auction/components/AddLotForm.vue'
import LotTable from '@/features/auction/components/LotTable.vue'
import LotTools from '@/features/auction/components/LotTools.vue'
import BidQueue from '@/features/auction/components/BidQueue.vue'
import TimerPanel from '@/features/auction/components/TimerPanel.vue'
import LotBidsDialog from '@/features/auction/components/LotBidsDialog.vue'
import MergeLotsDialog from '@/features/auction/components/MergeLotsDialog.vue'
import SplitBidDialog from '@/features/auction/components/SplitBidDialog.vue'
import EndAuctionDialog from '@/features/auction/components/EndAuctionDialog.vue'
import PaidBidsDialog from '@/features/auction/components/PaidBidsDialog.vue'
import EventLogPanel from '@/features/auction/log/EventLogPanel.vue'
import ModeratedEndedBanner from './ModeratedEndedBanner.vue'

/**
 * The moderator view from 1024 px (M4-08, m4-design §8): the streamer's board components, each
 * control gated by the viewer's permissions (M4-03). Streamer-only parts stay out: new auction,
 * saves (LotTools hides them), the wheel page and the streamer's Twitch status. Hide amounts,
 * Show chances and pinning are the streamer's (PD-15); sorting is this tab's own.
 */
const props = defineProps<{
  moderating: Moderating
  display: DisplayView
  hideAmounts: boolean
}>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const store = useAuctionStore()
const caps = useCapabilities()
const place = useCommand()

/** The streamer's timer settings are not shared with moderators: the defaults are used. */
const timerDefaults = defaultSettings().timer

const search = ref('')
const queueSort = ref('oldest')
const endOpen = ref(false)
const logOpen = ref(false)
const bidsLotId = ref<string | null>(null)
const bidsOpen = ref(false)
const mergeLotId = ref<string | null>(null)
const mergeOpen = ref(false)
const splitBidId = ref<string | null>(null)
const splitOpen = ref(false)
const queue = ref<InstanceType<typeof BidQueue>>()

const readonly = computed(() => store.phase !== 'live')
const timerReadonly = computed(() => readonly.value || !caps.canCommand('timer.start'))
const editingIds = ref<ReadonlySet<string>>(new Set())
function setEditing(lotId: string, on: boolean) {
  const next = new Set(editingIds.value)
  if (on) next.add(lotId)
  else next.delete(lotId)
  editingIds.value = next
}

const visible = computed(() =>
  store.visibleLots({
    search: search.value,
    pinning: props.display.pinning,
    lotSort: 'amount',
    keep: editingIds.value,
  }),
)
const sortedQueue = useShownChecks(() => store.sortedPending(queueSort.value))

// The viewer lost the permission a dialog acts with (an `access` message, M4-03): close it.
watch(
  () =>
    [
      caps.canCommand('queue.split'),
      caps.canCommand('lot.merge'),
      caps.canCommand('auction.end'),
    ] as const,
  ([split, merge, end]) => {
    if (!split) splitOpen.value = false
    if (!merge) mergeOpen.value = false
    if (!end) endOpen.value = false
  },
)

function openBids(lotId: string) {
  bidsLotId.value = lotId
  bidsOpen.value = true
}

function openMerge(lotId: string) {
  mergeLotId.value = lotId
  mergeOpen.value = true
}

function openSplit(bidId: string) {
  splitBidId.value = bidId
  splitOpen.value = true
}

async function dropBid(lotId: string, bidId: string) {
  if (!caps.canCommand('queue.place')) return
  const lot = store.live?.lots[lotId]
  const bid = store.pending.find((b) => b.id === bidId)
  const result = await place.run('queue.place', { bidId, lotId })
  if (result && lot && bid)
    toast.show({
      message:
        caps.hideBidAmounts(props.hideAmounts) || bid.amount === undefined
          ? t('queue.placedToastHidden', { name: lot.name })
          : t('queue.placedToast', { amount: fmt.num(bid.amount), name: lot.name }),
      tone: 'success',
    })
}
</script>

<template>
  <div v-if="store.live" class="mod-board" data-test="moderator-desktop">
    <BoardTopBar moderated @end-auction="endOpen = true" @log="logOpen = true" />

    <ModeratedEndedBanner
      v-if="store.phase === 'ended'"
      :winner="store.live.meta.winner"
      :hide-amounts="hideAmounts"
      :show-chances="display.showChances"
      :streamer="moderating.streamerName"
    />

    <div class="mod-board__grid">
      <section class="mod-board__lots" aria-labelledby="mod-lots-title">
        <div class="mod-board__lots-head">
          <h2 id="mod-lots-title" class="mod-board__h2">{{ t('lots.title') }}</h2>
          <span class="mod-board__spacer" />
          <div class="mod-board__search">
            <AInput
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
        </div>

        <LotTools :hide-export="hideAmounts" />
        <AddLotForm v-if="!readonly && caps.canCommand('lot.add')" />

        <LotTable
          v-if="visible.length"
          :lots="visible"
          :show-chances="display.showChances"
          :hide-amounts="hideAmounts"
          :readonly="readonly"
          :static="store.lotCount > 100"
          @drop-bid="dropBid"
          @bids="openBids"
          @merge="openMerge"
          @editing="setEditing"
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
          :description="t('moderating.lotsEmpty')"
          icon="gavel"
          tone="accent"
          :heading-level="3"
        />
      </section>

      <aside class="mod-board__side">
        <TimerPanel
          :timer="store.live.timer"
          :step-ms="timerDefaults.stepMs"
          :initial-ms="timerDefaults.initialMs"
          :show-total-time="false"
          :readonly="timerReadonly"
        />
        <BidQueue
          ref="queue"
          class="mod-board__queue"
          :bids="sortedQueue"
          :sort="queueSort"
          :readonly="readonly"
          :hide-amounts="hideAmounts"
          @update:sort="(value: string) => (queueSort = value)"
          @split="(bid) => openSplit(bid.id)"
        />
      </aside>
    </div>

    <LotBidsDialog
      v-model:open="bidsOpen"
      :lot="bidsLotId ? store.live.lots[bidsLotId] : undefined"
      :hide-amounts="hideAmounts"
      :readonly="readonly"
    />
    <EndAuctionDialog v-model:open="endOpen" @go-to-queue="queue?.focusQueue()" />
    <SplitBidDialog
      v-model:open="splitOpen"
      :bid="store.pending.find((b) => b.id === splitBidId)"
      :lots="store.orderedLots"
    />
    <MergeLotsDialog
      v-model:open="mergeOpen"
      :target="mergeLotId ? store.live.lots[mergeLotId] : undefined"
      :lots="store.orderedLots"
    />
    <EventLogPanel v-model:open="logOpen" />
    <PaidBidsDialog />
  </div>
</template>

<style scoped>
.mod-board {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
}

.mod-board__grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(320px, 28vw, 460px);
  gap: var(--space-4);
  min-height: 0;
}

.mod-board__lots {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-4) var(--space-4) var(--space-3);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.mod-board__lots-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2-5);
}

.mod-board__h2 {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.mod-board__spacer {
  flex: 1 1 auto;
}

.mod-board__search {
  flex: 0 1 280px;
  min-width: 200px;
}

.mod-board__side {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
}

.mod-board__side > .mod-board__queue {
  flex: none;
  max-height: 80dvh;
}
</style>
