<script setup lang="ts">
import SettingsFailedNotice from '@/features/settings/components/SettingsFailedNotice.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink, useRoute, useRouter } from 'vue-router'
import { ABanner, AButton, AEmptyState, AInput, ASkeleton, useToast } from '@/shared/ui'
import { getRealtimeClient } from '@/shared/api/ws'
import { apiErrorMessage } from '@/shared/i18n/apiErrorMessage'
import { CodeAuctionNotFound } from '@/shared/api/contract'
import { CodeForbidden } from '@/shared/api/generated/dto'
import AppShell from '@/features/shell/AppShell.vue'
import { SettingsConflictError, useSettingsStore } from '@/features/settings/store'
import { useAuctionStore } from '../store'
import ConnectionBanner from '../components/ConnectionBanner.vue'
import NewAuctionDialog from '../components/NewAuctionDialog.vue'
import BoardTopBar from '../components/BoardTopBar.vue'
import AddLotForm from '../components/AddLotForm.vue'
import LotTable from '../components/LotTable.vue'
import BidQueue from '../components/BidQueue.vue'
import TimerPanel from '../components/TimerPanel.vue'
import LotBidsDialog from '../components/LotBidsDialog.vue'
import MergeLotsDialog from '../components/MergeLotsDialog.vue'
import SplitBidDialog from '../components/SplitBidDialog.vue'
import EndAuctionDialog from '../components/EndAuctionDialog.vue'
import LotCards from '../components/LotCards.vue'
import LotTools from '../components/LotTools.vue'
import PhoneBoard from '../components/PhoneBoard.vue'
import PaidBidsDialog from '../components/PaidBidsDialog.vue'
import EventLogPanel from '../log/EventLogPanel.vue'
import { useShownChecks } from '@/features/ai/useShownChecks'
import { useBoardColumns, useBoardTable } from '../useBoardLayout'
import { useCommand } from '../useCommand'
import { useCapabilities } from '../useCapabilities'
import { useFormat } from '@/shared/i18n/format'
import { pickedByWheel } from '@/shared/lib/winnerMethod'
import { commandErrorMessage } from '../commandErrors'
import { useHotkeys } from '@/features/settings/useHotkeys'
import { winnerChances } from '@/features/history/winnerFacts'

const { t } = useI18n()
const store = useAuctionStore()
const settingsStore = useSettingsStore()

const toast = useToast()
const fmt = useFormat()
const place = useCommand()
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
const addLotForm = ref<InstanceType<typeof AddLotForm>>()
const searchInput = ref<InstanceType<typeof AInput>>()
const queue = ref<InstanceType<typeof BidQueue>>()
const timerPanel = ref<InstanceType<typeof TimerPanel>>()
const phone = ref<InstanceType<typeof PhoneBoard>>()
const columns = useBoardColumns()
const table = useBoardTable()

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
const winner = computed(() => store.live?.meta.winner)
const winnerChance = computed(() => winnerChances(winner.value))
/** "picked by the wheel", "won in Dropout"; empty for a top bid. */
const winnerHow = computed(() => {
  const method = winner.value?.method ?? ''
  return pickedByWheel(method) ? t(`ended.how.${method}`) : ''
})

/** The timer of the layout in use. */
const clock = () => phone.value ?? timerPanel.value
useHotkeys({
  timerToggle: () => clock()?.toggle(),
  timerReset: () => clock()?.reset(),
  timerPlus: () => clock()?.add(1),
  timerMinus: () => clock()?.add(-1),
  timerDouble: () => clock()?.add(2),
  focusAddLot: () => void (phone.value ? phone.value.focusAddLot() : addLotForm.value?.focus()),
  focusSearch: () => void (phone.value ? phone.value.focusSearch() : searchInput.value?.focus()),
  focusQueue: () => void (phone.value ?? queue.value)?.focusAdd(),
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

async function dropBid(lotId: string, bidId: string) {
  if (!caps.canCommand('queue.place')) return
  const lot = store.live?.lots[lotId]
  const bid = store.pending.find((b) => b.id === bidId)
  const result = await place.run('queue.place', { bidId, lotId })
  if (result && lot && bid)
    toast.show({
      message:
        caps.hideBidAmounts(hideAmounts.value) || bid.amount === undefined
          ? t('queue.placedToastHidden', { name: lot.name })
          : t('queue.placedToast', { amount: fmt.num(bid.amount), name: lot.name }),
      tone: 'success',
    })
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
watch(
  () => [store.phase, route.query.focus] as const,
  async ([phase, focus]) => {
    if (phase !== 'live' || focus !== 'queue') return
    await nextTick()
    void (phone.value ?? queue.value)?.focusQueue()
    void router.replace({ query: { ...route.query, focus: undefined } })
  },
  { immediate: true },
)
</script>

<template>
  <AppShell wide>
    <div class="board" :class="{ 'board--live': store.live }">
      <ConnectionBanner :status="store.connection" @retry="retryConnection" />
      <SettingsFailedNotice />

      <section
        v-if="store.phase === 'loading' || store.phase === 'idle'"
        class="board__loading"
        :aria-label="t('board.loading')"
        aria-busy="true"
        data-test="board-loading"
      >
        <ASkeleton shape="text" width="40%" height="28px" />
        <ASkeleton v-for="n in 6" :key="n" shape="block" height="46px" />
      </section>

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
          :compact="!columns"
          :custom-types="settingsStore.settings.auctionTypes"
          @new-auction="newAuctionOpen = true"
          @end-auction="endOpen = true"
          @log="logOpen = true"
        />

        <ABanner
          v-if="store.phase === 'ended'"
          :tone="winner?.lotName ? 'success' : 'info'"
          :icon="winner?.lotName ? 'trophy' : 'flag'"
          data-test="board-ended"
        >
          <strong>{{ t('ended.title') }}</strong>
          {{
            winner?.lotName
              ? hideAmounts
                ? winnerHow
                  ? t('ended.winnerWheelHidden', { name: winner.lotName, how: winnerHow })
                  : t('ended.winnerHidden', { name: winner.lotName })
                : winnerHow && winnerChance
                  ? t('ended.winnerWheel', {
                      name: winner.lotName,
                      amount: fmt.num(winner.total),
                      chance: fmt.pct(winnerChance.chance),
                      how: winnerHow,
                    })
                  : t('ended.winner', { name: winner.lotName, amount: fmt.num(winner.total) })
              : t('ended.noWinner')
          }}
          {{ t('ended.readonly') }}
          <template #actions>
            <RouterLink :to="`/history/${store.live.meta.id}`" class="board__link">
              {{ t('ended.history') }}
            </RouterLink>
          </template>
        </ABanner>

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

        <div v-else class="board__grid">
          <section class="board__lots" aria-labelledby="lots-title">
            <div class="board__lots-head">
              <h2 id="lots-title" class="board__h2">{{ t('lots.title') }}</h2>
              <span v-if="table" class="board__muted">
                {{
                  display.lotSort === 'number'
                    ? t('lotsPanel.sortedByNumber')
                    : t('lotsPanel.sortedByAmount')
                }}
              </span>
              <span class="board__spacer" />
              <div class="board__search">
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
              <LotTools v-if="!table" compact />
            </div>

            <LotTools v-if="table" />

            <AddLotForm v-if="!readonly && caps.canCommand('lot.add')" ref="addLotForm" />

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
              :description="t('lots.emptyDescription')"
              icon="gavel"
              tone="accent"
              :heading-level="3"
            />
            <p v-if="search.trim() && visible.length" class="board__muted board__shown a-num">
              {{
                t('lotsPanel.shown', {
                  shown: fmt.num(visible.length),
                  total: fmt.num(store.lotCount),
                })
              }}
            </p>
          </section>

          <aside class="board__side">
            <TimerPanel ref="timerPanel" v-bind="timer" />
            <BidQueue
              class="board__queue"
              ref="queue"
              :bids="sortedQueue"
              :sort="display.queueSort"
              :readonly="readonly"
              :hide-amounts="hideAmounts"
              @update:sort="setQueueSort"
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
  gap: var(--space-4);
  min-width: 0;
}

.board__loading {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-5);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
}

.board__error {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  max-width: 720px;
}

.board__grid {
  display: grid;
  flex: 1 1 auto;
  grid-template-columns: minmax(0, 1fr) clamp(360px, 23vw, 460px);
  gap: var(--space-4);
  min-height: 0;
}

.board__lots {
  display: flex;
  flex-direction: column;
  min-height: 0;
  gap: var(--space-3);
  min-width: 0;
  padding: var(--space-4) var(--space-4) var(--space-3);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.board__lots-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2-5);
}

.board__h2 {
  font-family: var(--font-display);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-medium);
}

.board__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.board__spacer {
  flex: 1 1 auto;
}

.board__search {
  flex: 0 1 280px;
  min-width: 220px;
}

@media (max-width: 1099px) {
  .board__search {
    flex: 1 1 200px;
    min-width: 0;
  }
}

.board__shown {
  padding: 0 var(--space-2);
}

.board__side {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  min-width: 0;
  min-height: 0;
}

/* The queue scrolls inside its panel (QA round 2); on a large screen it takes the rest of the
   column (below). The child selector outranks the panel's own `flex`. */
.board__side > .board__queue {
  flex: none;
  max-height: 80dvh;
}

/* Two columns with cards for lots: the page scrolls with them, the timer and the bids stay. */
@media (max-width: 1099px) {
  .board__grid {
    grid-template-columns: minmax(0, 1fr) minmax(320px, 360px);
  }

  .board__side {
    position: sticky;
    top: var(--space-3);
    align-self: start;
    max-height: calc(100dvh - 2 * var(--space-3));
  }

  .board__side > .board__queue {
    flex: 0 1 auto;
    min-height: 240px;
  }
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

/* On a large screen (1100 × 900 and up) the board is exactly one screen tall: the lot table
   and the queue scroll inside their cards, so the extra space goes to rows, not empty gaps.
   Below that height timer, summary and a usable queue do not fit, so the page scrolls and the
   queue keeps its cap (above). */
@media (min-width: 1100px) and (min-height: 900px) {
  .board--live {
    height: calc(100dvh - 2 * var(--space-5));
  }

  .board__side > .board__queue {
    flex: 1 1 0;
    min-height: 240px;
    max-height: none;
  }
}
</style>
