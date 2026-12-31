<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AEmptyState, AIconButton, AInput, AStatusPill, ATabs } from '@/shared/ui'
import { MaxLotNameLength, type DisplayView, type Moderating } from '@/shared/api/contract'
import { useFormat } from '@/shared/i18n/format'
import { useAuthStore } from '@/features/auth/store'
import { useShownChecks } from '@/features/ai/useShownChecks'
import { defaultSettings } from '@/features/settings/store'
import { useAuctionStore } from '@/features/auction/store'
import { useCapabilities } from '@/features/auction/useCapabilities'
import { useCommand } from '@/features/auction/useCommand'
import LotBidsDialog from '@/features/auction/components/LotBidsDialog.vue'
import SplitBidDialog from '@/features/auction/components/SplitBidDialog.vue'
import PaidBidsDialog from '@/features/auction/components/PaidBidsDialog.vue'
import EventLogPanel from '@/features/auction/log/EventLogPanel.vue'
import QueueFilterBar from '@/features/auction/components/QueueFilterBar.vue'
import { useQueueFilter } from '@/features/auction/useQueueFilter'
import BidCard from '@/features/auction/components/BidCard.vue'
import PromptSheet from '@/features/auction/components/PromptSheet.vue'
import PhoneLotCard from './PhoneLotCard.vue'
import PhoneTimer from './PhoneTimer.vue'
import TeamPanel from './TeamPanel.vue'
import ModeratedEndedBanner from './ModeratedEndedBanner.vue'

/**
 * The moderator view on a phone (M4-08, m4-design §8 "Phone layout at 360 px"): one column, no
 * drag and drop. Top: auction name, timer, connection. Tabs: Queue, Lots, Log, Team. Every
 * control follows the viewer's permissions; amounts follow the audience and the streamer's
 * display settings (PD-15).
 */
const props = defineProps<{
  moderating: Moderating
  display: DisplayView
  hideAmounts: boolean
  leaving?: boolean
}>()
const emit = defineEmits<{ leave: [] }>()

type Tab = 'queue' | 'lots' | 'log' | 'team'

const { t } = useI18n()
const fmt = useFormat()
const store = useAuctionStore()
const auth = useAuthStore()
const caps = useCapabilities()
const addLot = useCommand()

/** The streamer's timer step is not shared with moderators: the default step is used. */
const stepMs = defaultSettings().timer.stepMs
/** Rows rendered at once; more on request (a 10,000-bid queue must not freeze a phone). */
const pageSize = 50

const tab = ref<Tab>('queue')
const search = ref('')
const queueShown = ref(pageSize)
const lotsShown = ref(pageSize)
const bidsLotId = ref<string | null>(null)
const bidsOpen = ref(false)
const splitBidId = ref<string | null>(null)
const splitOpen = ref(false)
const logOpen = ref(false)
const addLotOpen = ref(false)

const readonly = computed(() => store.phase !== 'live')
const timerReadonly = computed(() => readonly.value || !caps.canCommand('timer.start'))
const canAddLot = computed(() => !readonly.value && caps.canCommand('lot.add'))

const queue = useShownChecks(() => store.sortedPending('oldest'))
const {
  filter: queueFilter,
  available: filterShown,
  counts: filterCounts,
  filtered,
} = useQueueFilter(() => queue.value)
const lots = computed(() =>
  store.visibleLots({ search: search.value, pinning: props.display.pinning, lotSort: 'amount' }),
)

const tabs = computed(() => [
  { id: 'queue' as const, label: t('moderating.tabs.queue'), count: store.pending.length },
  { id: 'lots' as const, label: t('moderating.tabs.lots'), count: store.lotCount },
  // Moderators read the log of the live auction only (PD-16).
  ...(readonly.value ? [] : [{ id: 'log' as const, label: t('moderating.tabs.log') }]),
  { id: 'team' as const, label: t('moderating.tabs.team') },
])

const connection = computed(() => {
  switch (store.connection) {
    case 'open':
      return { status: 'active' as const, text: t('connection.live') }
    case 'connecting':
    case 'idle':
      return { status: 'idle' as const, text: t('connection.connecting') }
    case 'reconnecting':
      return { status: 'reconnecting' as const, text: t('connection.reconnecting') }
    default:
      return { status: 'error' as const, text: t('connection.offline') }
  }
})

watch(readonly, (ended) => {
  if (ended && tab.value === 'log') tab.value = 'queue'
})

// A new search starts from the top of the list.
watch(search, () => {
  lotsShown.value = pageSize
})
// The viewer lost Split (an `access` message): its dialog closes.
watch(
  () => caps.canCommand('queue.split'),
  (can) => {
    if (!can) splitOpen.value = false
  },
)

function openBids(lotId: string) {
  bidsLotId.value = lotId
  bidsOpen.value = true
}

function openSplit(bidId: string) {
  splitBidId.value = bidId
  splitOpen.value = true
}

async function submitLot(name: string) {
  if (await addLot.run('lot.add', { name })) addLotOpen.value = false
}
</script>

<template>
  <div v-if="store.live" class="phone" data-test="phone-board">
    <header class="phone__top">
      <div class="phone__title-row">
        <h1 class="phone__title" data-testid="truncation-check" data-test="phone-auction-name">
          {{ store.live.meta.name }}
        </h1>
        <AStatusPill
          v-if="store.isLive"
          :status="connection.status"
          :aria-label="t('topBar.connectionLabel', { status: connection.text })"
          data-test="phone-connection"
        >
          {{ connection.text }}
        </AStatusPill>
      </div>
      <p class="phone__meta a-num">
        {{
          t('topBar.meta', {
            lots: fmt.count('lots', store.lotCount),
            bids: fmt.count('bids', store.bidCount),
          })
        }}
      </p>
      <PhoneTimer :timer="store.live.timer" :step-ms="stepMs" :readonly="timerReadonly" />
    </header>

    <ModeratedEndedBanner
      v-if="store.phase === 'ended'"
      :winner="store.live.meta.winner"
      :hide-amounts="hideAmounts"
      :show-chances="display.showChances"
      :streamer="moderating.streamerName"
    />

    <ATabs v-model="tab" :tabs="tabs" :label="t('moderating.tabs.label')" class="phone__tabs">
      <template #queue>
        <div class="phone__list" data-test="phone-queue">
          <QueueFilterBar v-if="filterShown" v-model="queueFilter" :counts="filterCounts" />
          <BidCard
            v-for="bid in filtered.slice(0, queueShown)"
            :key="bid.id"
            :bid="bid"
            :readonly="readonly"
            :hide-amounts="hideAmounts"
            @split="(b) => openSplit(b.id)"
          />
          <AEmptyState
            v-if="queue.length === 0"
            :title="t('queue.emptyTitle')"
            :description="t('moderating.queueEmpty')"
            icon="message"
            compact
            :heading-level="2"
          />
          <AEmptyState
            v-else-if="filtered.length === 0"
            :title="t('aiCheck.filter.empty')"
            icon="check"
            compact
            :heading-level="2"
            data-test="queue-filter-empty"
          >
            <AButton variant="secondary" @click="queueFilter = 'all'">{{
              t('aiCheck.filter.showAll')
            }}</AButton>
          </AEmptyState>
          <AButton
            v-if="filtered.length > queueShown"
            variant="secondary"
            block
            data-test="phone-queue-more"
            @click="queueShown += pageSize"
          >
            {{
              t('queue.showMore', {
                count: fmt.num(Math.min(pageSize, filtered.length - queueShown)),
              })
            }}
          </AButton>
        </div>
      </template>

      <template #lots>
        <div class="phone__list" data-test="phone-lots">
          <div class="phone__lots-tools">
            <div class="phone__search">
              <AInput
                v-model="search"
                type="search"
                variant="search"
                icon-start="search"
                :label="t('lotsPanel.search')"
                hide-label
                :placeholder="t('lotsPanel.searchPlaceholder')"
                enterkeyhint="search"
                data-test="phone-lot-search"
              />
            </div>
            <!-- An icon button leaves the search wide enough for its placeholder at 360 px. -->
            <AIconButton
              v-if="canAddLot"
              icon="plus"
              variant="primary"
              size="lg"
              :label="t('moderating.lots.add')"
              data-test="phone-add-lot"
              @click="addLotOpen = true"
            />
          </div>
          <PhoneLotCard
            v-for="lot in lots.slice(0, lotsShown)"
            :key="lot.id"
            :lot="lot"
            :readonly="readonly"
            :hide-amounts="hideAmounts"
            :show-chances="display.showChances"
            :leader="lot.id === store.leaderId"
            @bids="openBids(lot.id)"
          />
          <AEmptyState
            v-if="lots.length === 0 && search.trim()"
            :title="t('lots.noMatchesTitle', { query: search.trim() })"
            :description="t('lots.noMatchesDescription')"
            icon="search"
            compact
            :heading-level="2"
          />
          <AEmptyState
            v-else-if="lots.length === 0"
            :title="t('lots.emptyTitle')"
            :description="t('moderating.lotsEmpty')"
            icon="gavel"
            compact
            :heading-level="2"
          />
          <AButton
            v-if="lots.length > lotsShown"
            variant="secondary"
            block
            data-test="phone-lots-more"
            @click="lotsShown += pageSize"
          >
            {{
              t('moderating.lots.showMore', {
                count: fmt.num(Math.min(pageSize, lots.length - lotsShown)),
              })
            }}
          </AButton>
        </div>
      </template>

      <template #log>
        <div class="phone__log" data-test="phone-log">
          <p class="phone__muted">{{ t('moderating.logDescription') }}</p>
          <AButton icon-start="clock" block data-test="phone-log-open" @click="logOpen = true">
            {{ t('moderating.logOpen') }}
          </AButton>
        </div>
      </template>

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
    </ATabs>

    <LotBidsDialog
      v-model:open="bidsOpen"
      :lot="bidsLotId ? store.live.lots[bidsLotId] : undefined"
      :hide-amounts="hideAmounts"
      :readonly="readonly"
    />
    <SplitBidDialog
      v-model:open="splitOpen"
      :bid="store.pending.find((b) => b.id === splitBidId)"
      :lots="store.orderedLots"
    />
    <PromptSheet
      v-if="canAddLot"
      v-model:open="addLotOpen"
      :title="t('lots.addForm')"
      :label="t('lots.nameLabel')"
      :submit-label="t('lots.submit')"
      :maxlength="MaxLotNameLength"
      :busy="addLot.busy.value"
      @submit="submitLot"
    />
    <EventLogPanel v-model:open="logOpen" />
    <PaidBidsDialog />
  </div>
</template>

<style scoped>
.phone {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
}

.phone__top {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border-radius: var(--radius-lg);
  background: var(--color-surface);
  box-shadow: var(--shadow-1);
}

.phone__title-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.phone__title {
  flex: 1 1 auto;
  min-width: 0;
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.phone__meta,
.phone__muted {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

/* Tabs share the width and are tall enough to tap (44 px). */
.phone__tabs :deep(.a-tabs__list) {
  gap: 0;
}

.phone__tabs :deep(.a-tabs__tab) {
  flex: 1 1 0;
  justify-content: center;
  min-height: var(--control-height-md);
}

.phone__list,
.phone__log {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.phone__lots-tools {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.phone__search {
  flex: 1 1 0;
  min-width: 0;
}
</style>
