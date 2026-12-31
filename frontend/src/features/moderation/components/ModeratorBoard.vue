<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { DisplayView, Moderating } from '@/shared/api/contract'
import { useShownChecks } from '@/features/ai/useShownChecks'
import { defaultSettings } from '@/features/settings/store'
import { useAuctionStore } from '@/features/auction/store'
import { useCapabilities } from '@/features/auction/useCapabilities'
import { useAuthStore } from '@/features/auth/store'
import BoardTopBar from '@/features/auction/components/BoardTopBar.vue'
import LotBidsDialog from '@/features/auction/components/LotBidsDialog.vue'
import MergeLotsDialog from '@/features/auction/components/MergeLotsDialog.vue'
import SplitBidDialog from '@/features/auction/components/SplitBidDialog.vue'
import EndAuctionDialog from '@/features/auction/components/EndAuctionDialog.vue'
import PaidBidsDialog from '@/features/auction/components/PaidBidsDialog.vue'
import EndedHero from '@/features/auction/components/EndedHero.vue'
import PhoneBoard from '@/features/auction/components/PhoneBoard.vue'
import PhoneHeader from '@/features/auction/components/PhoneHeader.vue'
import WideBoard from '@/features/auction/components/WideBoard.vue'
import EventLogPanel from '@/features/auction/log/EventLogPanel.vue'
import { useLogout } from '../useLogout'
import ModTabs from './ModTabs.vue'
import TeamPanel from './TeamPanel.vue'

/**
 * The auction a moderator follows (M4-08, m4-design §8): the streamer's board parts, each control
 * gated by the viewer's permissions (M4-03). `wide` (from 900 px) has two columns, below that it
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
const store = useAuctionStore()
const caps = useCapabilities()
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
const phone = ref<InstanceType<typeof PhoneBoard>>()
const desk = ref<InstanceType<typeof WideBoard>>()

/** "you are Co-host": this user's role on the team, in the header. */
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
const whose = computed(() => ({
  streamer: props.moderating.streamerName,
  role: role.value,
  dashboard: props.dashboard,
  logout: !auth.hasHandle,
}))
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
</script>

<template>
  <div
    v-if="store.live"
    class="mod-board"
    :data-test="wide ? 'moderator-desktop' : 'moderator-phone'"
  >
    <BoardTopBar
      v-if="wide"
      :moderated="whose"
      @end-auction="endOpen = true"
      @log="logOpen = true"
      @leave="emit('leave')"
      @logout="logout"
    >
      <template v-if="dashboard" #tabs>
        <ModTabs slim :handle="moderating.streamerHandle" current="board" />
      </template>
    </BoardTopBar>
    <PhoneHeader
      v-else
      :moderated="whose"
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

    <WideBoard
      v-else
      ref="desk"
      v-model:search="search"
      :timer="timer"
      :bids="sortedQueue"
      :queue-sort="queueSort"
      :lots="visible"
      lot-sort="amount"
      :show-chances="display.showChances"
      :hide-amounts="hideAmounts"
      :readonly="readonly"
      :hide-export="hideAmounts"
      :lots-empty="t('moderating.lotsEmpty')"
      @update:queue-sort="(value) => (queueSort = value)"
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
    <EndAuctionDialog v-model:open="endOpen" @go-to-queue="(phone ?? desk)?.focusQueue()" />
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
  gap: var(--space-3);
  min-width: 0;
}

.mod-board:has(> .phone) {
  gap: var(--space-2);
}

/* The rest of the screen (ModerationFrame's `screen`), as the streamer's board. */
@media (min-width: 900px) and (min-height: 600px) {
  .mod-board {
    flex: 1 1 0;
    min-height: 0;
  }
}
</style>
