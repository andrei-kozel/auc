<script setup lang="ts">
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { ABanner, AButton, AButtonRow, AEmptyState, useToast } from '@/shared/ui'
import { getRealtimeClient } from '@/shared/api/ws'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { CodeAuctionNotFound } from '@/shared/api/contract'
import { CodeForbidden } from '@/shared/api/generated/dto'
import AppShell from '@/features/shell/AppShell.vue'
import { SettingsConflictError, useSettingsStore } from '@/features/settings/store'
import { useAuctionStore } from '../store'
import ConnectionBanner from '../components/ConnectionBanner.vue'
import NewAuctionDialog from '../components/NewAuctionDialog.vue'
import BoardSkeleton from '../components/BoardSkeleton.vue'
import BoardTopBar from '../components/BoardTopBar.vue'
import LotBidsDialog from '../components/LotBidsDialog.vue'
import MergeLotsDialog from '../components/MergeLotsDialog.vue'
import SplitBidDialog from '../components/SplitBidDialog.vue'
import EndedHero from '../components/EndedHero.vue'
import EndAuctionDialog from '../components/EndAuctionDialog.vue'
import LastAuction from '../components/LastAuction.vue'
import PhoneBoard from '../components/PhoneBoard.vue'
import PhoneHeader from '../components/PhoneHeader.vue'
import PaidBidsDialog from '../components/PaidBidsDialog.vue'
import WideBoard from '../components/WideBoard.vue'
import EventLogPanel from '../log/EventLogPanel.vue'
import { useShownChecks } from '@/features/ai/useShownChecks'
import { useBoardColumns } from '../useBoardLayout'
import { useCapabilities } from '../useCapabilities'
import { useFormat } from '@/shared/i18n/format'
import { commandErrorMessage } from '../commandErrors'
import { useHotkeys } from '@/features/settings/useHotkeys'
import { provideShortcuts } from '../shortcuts'

const { t } = useI18n()
const store = useAuctionStore()
const settingsStore = useSettingsStore()

const toast = useToast()
const fmt = useFormat()
const caps = useCapabilities()

const newAuctionOpen = ref(false)
const endOpen = ref(false)
const logOpen = ref(false)
const search = ref('')
const bidsLotId = ref<string | null>(null)
const bidsOpen = ref(false)
const mergeLotId = ref<string | null>(null)
const mergeOpen = ref(false)
const splitBidId = ref<string | null>(null)
const splitOpen = ref(false)
const phone = ref<InstanceType<typeof PhoneBoard>>()
const desk = ref<InstanceType<typeof WideBoard>>()
/** The layout in use. */
const board = () => phone.value ?? desk.value
const columns = useBoardColumns()

const display = computed(() => settingsStore.settings.display)
/** Amounts and chances hidden (also while the settings are unknown). */
const hideAmounts = computed(() => settingsStore.effectiveHideAmounts)
const readonly = computed(() => store.phase !== 'live')
/** The timer's controls and hotkeys: live, and the viewer has the timer permission (M4-03). */
const timerReadonly = computed(() => readonly.value || !caps.canCommand('timer.start'))
const timer = computed(() => ({
  timer: store.live!.timer,
  stepMs: settingsStore.settings.timer.stepMs,
  initialMs: settingsStore.settings.timer.initialMs,
  showTotalTime: settingsStore.settings.timer.showTotalTime,
  readonly: timerReadonly.value,
}))
/** Lots being renamed inline stay visible even if they stop matching the search. */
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
    pinning: display.value.pinning,
    lotSort: display.value.lotSort,
    keep: editingIds.value,
  }),
)
const sortedQueue = useShownChecks(() => store.sortedPending(display.value.queueSort))

// Another auction replaced this one (announced from another tab): dialogs, the search and inline
// edits belonged to the old table.
watch(
  () => store.current?.id,
  (id, previous) => {
    if (previous === undefined || id === previous) return
    endOpen.value = false
    logOpen.value = false
    bidsOpen.value = false
    mergeOpen.value = false
    splitOpen.value = false
    search.value = ''
    editingIds.value = new Set()
  },
)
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
provideShortcuts()
useHotkeys({
  timerToggle: () => board()?.toggle(),
  timerReset: () => board()?.reset(),
  timerPlus: () => board()?.add(1),
  timerMinus: () => board()?.add(-1),
  timerDouble: () => board()?.add(2),
  focusAddLot: () => void board()?.focusAddLot(),
  focusSearch: () => void board()?.focusSearch(),
  // To the bids that wait; without any, and on a phone, to the form for one.
  focusQueue: () =>
    void (columns.value && store.pending.length ? board()?.focusQueue() : board()?.focusAdd()),
})

function openBids(lotId: string) {
  bidsLotId.value = lotId
  bidsOpen.value = true
}

function openSplit(bidId: string) {
  splitBidId.value = bidId
  splitOpen.value = true
}

function openMerge(lotId: string) {
  mergeLotId.value = lotId
  mergeOpen.value = true
}

async function setQueueSort(value: string) {
  try {
    await settingsStore.update((draft) => {
      draft.display.queueSort = value
    })
  } catch (error) {
    toast.show({
      message:
        error instanceof SettingsConflictError
          ? t('settings.conflict')
          : commandErrorMessage(error, t, undefined, fmt.num),
      tone: 'danger',
    })
  }
}

const failureText = computed(() => {
  const failure = store.failure
  if (!failure) return t('errors.unknown')
  if (failure.code === CodeAuctionNotFound) return t('board.notFound')
  if (failure.code === CodeForbidden) return t('board.forbidden')
  return apiErrorMessage(failure, t)
})

function retryConnection() {
  getRealtimeClient().reconnect()
}

function reload() {
  void store.load().catch(() => {})
}

onMounted(() => {
  if (store.phase === 'idle' || store.phase === 'none' || store.phase === 'error') reload()
  void settingsStore.ensureLoaded().catch(() => {})
})

onBeforeUnmount(() => {
  store.leave()
})

// "Go to the queue" from the wheel (/?focus=queue): focus it once the board is live.
const route = useRoute()
const router = useRouter()
/** A normal link for new tabs, routed in place. */
function openHistory(event: MouseEvent) {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.button !== 0) return
  event.preventDefault()
  void router.push(`/history/${store.live?.meta.id}`)
}
watch(
  () => [store.phase, route.query.focus] as const,
  async ([phase, focus]) => {
    if (phase !== 'live' || focus !== 'queue') return
    await nextTick()
    void board()?.focusQueue()
    void router.replace({ query: { ...route.query, focus: undefined } })
  },
  { immediate: true },
)
</script>

<template>
  <AppShell wide :screen="columns && !!store.live">
    <div class="board" :class="{ 'board--live': store.live }">
      <ConnectionBanner :status="store.connection" @retry="retryConnection" />
      <SettingsFailedNotice />

      <BoardSkeleton
        v-if="store.phase === 'loading' || store.phase === 'idle'"
        :label="t('board.loading')"
        :compact="!columns"
        data-test="board-loading"
      />

      <AEmptyState
        v-else-if="store.phase === 'none'"
        :title="t('board.noneTitle')"
        :description="t('board.noneDescription')"
        icon="gavel"
        tone="accent"
        :heading-level="1"
        data-test="board-none"
      >
        <AButton icon-start="plus" data-test="board-new-auction" @click="newAuctionOpen = true">
          {{ t('board.newAuction') }}
        </AButton>
        <LastAuction />
        <RouterLink to="/history" class="board__link">{{ t('board.openHistory') }}</RouterLink>
      </AEmptyState>

      <!-- M4-03: this user's access to the auction was removed; retrying cannot bring it back. -->
      <div
        v-else-if="store.phase === 'forbidden'"
        class="board__error"
        data-test="board-access-removed"
      >
        <h1 class="a-text-h1">{{ t('board.accessRemovedTitle') }}</h1>
        <ABanner tone="danger">{{ t('board.accessRemoved') }}</ABanner>
      </div>

      <div v-else-if="store.phase === 'error'" class="board__error" data-test="board-error">
        <h1 class="a-text-h1">{{ t('board.errorTitle') }}</h1>
        <ABanner tone="danger">
          {{ failureText }}
          <template #actions>
            <AButton variant="secondary" size="sm" @click="reload">{{ t('common.retry') }}</AButton>
          </template>
        </ABanner>
      </div>

      <template v-else-if="store.live">
        <BoardTopBar
          v-if="columns"
          :custom-types="settingsStore.settings.auctionTypes"
          @new-auction="newAuctionOpen = true"
          @end-auction="endOpen = true"
          @log="logOpen = true"
        />
        <PhoneHeader
          v-else
          :custom-types="settingsStore.settings.auctionTypes"
          @new-auction="newAuctionOpen = true"
          @end-auction="endOpen = true"
        />

        <EndedHero
          v-if="store.phase === 'ended'"
          :winner="store.live.meta.winner"
          :hide-amounts="hideAmounts"
          show-chances
          :note="t('ended.readonly')"
          data-test="board-ended"
        >
          <AButtonRow :stack="280" fill>
            <AButton
              v-if="caps.streamer()"
              icon-start="plus"
              data-test="ended-new-auction"
              @click="newAuctionOpen = true"
            >
              {{ t('board.newAuction') }}
            </AButton>
            <AButton
              variant="secondary"
              :href="`/history/${store.live.meta.id}`"
              data-test="ended-history"
              @click="openHistory"
            >
              {{ t('ended.history') }}
            </AButton>
          </AButtonRow>
        </EndedHero>

        <template v-if="store.isLive && store.live.limits">
          <ABanner
            v-if="store.bidCount >= store.live.limits.maxBids"
            tone="warning"
            data-test="limit-bids"
          >
            {{ t('limits.bidsReached', { max: fmt.num(store.live.limits.maxBids) }) }}
          </ABanner>
          <ABanner
            v-if="store.lotCount >= store.live.limits.maxLots"
            tone="warning"
            data-test="limit-lots"
          >
            {{ t('limits.lotsReached', { max: fmt.num(store.live.limits.maxLots) }) }}
          </ABanner>
        </template>

        <PhoneBoard
          v-if="!columns"
          ref="phone"
          v-model:search="search"
          :timer="timer"
          :bids="sortedQueue"
          :queue-sort="display.queueSort"
          :lots="visible"
          :show-chances="display.showChances"
          :hide-amounts="hideAmounts"
          :readonly="readonly"
          :lots-empty="t('board.lotsEmptyPhone')"
          @update:queue-sort="setQueueSort"
          @split="(bid) => openSplit(bid.id)"
          @bids="openBids"
          @merge="openMerge"
        />

        <WideBoard
          v-else
          ref="desk"
          v-model:search="search"
          :timer="timer"
          :bids="sortedQueue"
          :queue-sort="display.queueSort"
          :lots="visible"
          :lot-sort="display.lotSort"
          :show-chances="display.showChances"
          :hide-amounts="hideAmounts"
          :readonly="readonly"
          :lots-empty="t('lots.emptyDescription')"
          @update:queue-sort="setQueueSort"
          @split="(bid) => openSplit(bid.id)"
          @bids="openBids"
          @merge="openMerge"
          @editing="setEditing"
        />

        <LotBidsDialog
          v-model:open="bidsOpen"
          :lot="bidsLotId ? store.live.lots[bidsLotId] : undefined"
          :hide-amounts="hideAmounts"
          :readonly="readonly"
        />
        <EndAuctionDialog v-model:open="endOpen" @go-to-queue="board()?.focusQueue()" />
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
        <EventLogPanel v-if="columns" v-model:open="logOpen" />
        <!-- Last, so it stacks above the dialogs it can be opened from (saves, import, bids). -->
        <PaidBidsDialog />
      </template>
    </div>

    <NewAuctionDialog
      v-model:open="newAuctionOpen"
      :custom-types="settingsStore.settings.auctionTypes"
    />
  </AppShell>
</template>

<style scoped>
.board {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
}

/* The rest of the screen, for the board to scroll inside (AppShell's `screen`). */
@media (min-width: 900px) and (min-height: 600px) {
  .board--live {
    flex: 1 1 0;
    min-height: 0;
  }
}

/* On a phone every line counts (PG-01). */
.board:has(> .phone) {
  gap: var(--space-2);
}

.board__error {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  max-width: 720px;
}

.board__link {
  display: inline-flex;
  align-items: center;
  align-self: center;
  min-height: 24px;
  color: var(--color-accent-fg);
  font-weight: var(--font-weight-medium);
}

@media (pointer: coarse) {
  .board__link {
    min-height: var(--touch-target-min);
  }
}
</style>
