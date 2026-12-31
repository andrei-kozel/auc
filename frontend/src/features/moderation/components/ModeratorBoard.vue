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
import { useAuthStore } from '@/features/auth/store'
import { useBoardTable } from '@/features/auction/useBoardLayout'
import BoardTopBar from '@/features/auction/components/BoardTopBar.vue'
import AddLotForm from '@/features/auction/components/AddLotForm.vue'
import LotTable from '@/features/auction/components/LotTable.vue'
import LotCards from '@/features/auction/components/LotCards.vue'
import LotTools from '@/features/auction/components/LotTools.vue'
import BidQueue from '@/features/auction/components/BidQueue.vue'
import TimerPanel from '@/features/auction/components/TimerPanel.vue'
import LotBidsDialog from '@/features/auction/components/LotBidsDialog.vue'
import MergeLotsDialog from '@/features/auction/components/MergeLotsDialog.vue'
import SplitBidDialog from '@/features/auction/components/SplitBidDialog.vue'
import EndAuctionDialog from '@/features/auction/components/EndAuctionDialog.vue'
import PaidBidsDialog from '@/features/auction/components/PaidBidsDialog.vue'
import EndedHero from '@/features/auction/components/EndedHero.vue'
import PhoneBoard from '@/features/auction/components/PhoneBoard.vue'
import PhoneHeader from '@/features/auction/components/PhoneHeader.vue'
import EventLogPanel from '@/features/auction/log/EventLogPanel.vue'
import { useLogout } from '../useLogout'
import TeamPanel from './TeamPanel.vue'

/**
 * The auction a moderator follows (M4-08, m4-design §8): the streamer's board parts, each control
 * gated by the viewer's permissions (M4-03). `wide` (from 1024 px) has two columns, below that it
 * is the phone board with a Team tab. Streamer-only parts stay out: new auction, saves (LotTools
 * hides them), the wheel page and the streamer's Twitch status. Hide amounts, Show chances and
 * pinning are the streamer's (PD-15); sorting is this tab's own.
 */
const props = defineProps<{
  moderating: Moderating
  display: DisplayView
  hideAmounts: boolean
  wide: boolean
  leaving?: boolean
  /** The streamer's dashboard, for a viewer who may see amounts. */
  dashboard?: string
}>()
const emit = defineEmits<{ leave: [] }>()

const { t, te } = useI18n()
const fmt = useFormat()
const toast = useToast()
const store = useAuctionStore()
const caps = useCapabilities()
const place = useCommand()
const auth = useAuthStore()
const { logout } = useLogout()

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
const phone = ref<InstanceType<typeof PhoneBoard>>()
const table = useBoardTable()

/** "you are Co-host": this user's role on the team, in the phone's header. */
const role = computed(() => {
  const key = `moderating.you.${props.moderating.preset}`
  return te(key) ? t(key) : t('moderating.you.custom')
})

const readonly = computed(() => store.phase !== 'live')
const timerReadonly = computed(() => readonly.value || !caps.canCommand('timer.start'))
const timer = computed(() => ({
  timer: store.live!.timer,
  stepMs: timerDefaults.stepMs,
  initialMs: timerDefaults.initialMs,
  showTotalTime: false,
  readonly: timerReadonly.value,
}))
/** An ended auction has no timer to run and no bids to wait for (PG-10). */
const hasSide = computed(() => store.isLive || store.pending.length > 0)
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
  <div
    v-if="store.live"
    class="mod-board"
    :data-test="wide ? 'moderator-desktop' : 'moderator-phone'"
  >
    <BoardTopBar v-if="wide" moderated @end-auction="endOpen = true" @log="logOpen = true" />
    <PhoneHeader
      v-else
      :moderated="{
        streamer: moderating.streamerName,
        role,
        dashboard,
        logout: !auth.hasHandle,
      }"
      :clock="store.isLive && timerReadonly ? timer : undefined"
      @end-auction="endOpen = true"
      @logout="logout"
    />

    <EndedHero
      v-if="store.phase === 'ended'"
      :winner="store.live.meta.winner"
      :hide-amounts="hideAmounts"
      :show-chances="display.showChances"
      :note="t('moderating.endedReadonly', { name: moderating.streamerName })"
      data-test="moderated-ended"
    />

    <PhoneBoard
      v-if="!wide"
      ref="phone"
      v-model:search="search"
      :timer="timer"
      :bids="sortedQueue"
      :queue-sort="queueSort"
      :lots="visible"
      :show-chances="display.showChances"
      :hide-amounts="hideAmounts"
      :readonly="readonly"
      :hide-export="hideAmounts"
      :lots-empty="t('moderating.lotsEmpty')"
      @update:queue-sort="(value: string) => (queueSort = value)"
      @split="(bid) => openSplit(bid.id)"
      @bids="openBids"
      @merge="openMerge"
    >
      <template #team>
        <TeamPanel
          :team="store.team"
          :user-id="auth.me?.user.id"
          :preset="moderating.preset"
          :permissions="store.viewer?.permissions ?? moderating.permissions"
          :leaving="leaving"
          @leave="emit('leave')"
        />
      </template>
    </PhoneBoard>

    <div v-else class="mod-board__grid" :class="{ 'mod-board__grid--one': !hasSide }">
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
          <LotTools v-if="!table" compact :hide-export="hideAmounts" />
        </div>

        <LotTools v-if="table" :hide-export="hideAmounts" />
        <AddLotForm v-if="!readonly && caps.canCommand('lot.add')" />

        <LotCards
          v-if="visible.length && !table"
          :lots="visible"
          :show-chances="display.showChances"
          :hide-amounts="hideAmounts"
          :readonly="readonly"
          @drop-bid="dropBid"
          @bids="openBids"
          @merge="openMerge"
        />
        <LotTable
          v-else-if="visible.length"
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

      <aside v-if="hasSide" class="mod-board__side">
        <TimerPanel v-if="store.isLive" v-bind="timer" />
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
    <EndAuctionDialog v-model:open="endOpen" @go-to-queue="(phone ?? queue)?.focusQueue()" />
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
    <EventLogPanel v-if="wide" v-model:open="logOpen" />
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

.mod-board:has(> .phone) {
  gap: var(--space-2);
}

.mod-board__grid {
  display: grid;
  grid-template-columns: minmax(0, 1fr) clamp(320px, 28vw, 460px);
  gap: var(--space-4);
  min-height: 0;
}

.mod-board__grid--one {
  grid-template-columns: minmax(0, 1fr);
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
