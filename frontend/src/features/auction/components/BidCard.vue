<script setup lang="ts">
import { computed, reactive } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  AButton,
  AButtonRow,
  AIcon,
  AMenu,
  ASourceBadge,
  useToast,
  type MenuItem,
} from '@/shared/ui'
import { MaxLotNameLength, type Bid } from '@/shared/api/contract'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { lotNames } from '../asked'
import { checkScore, isRejected } from '../check'
import { nameKey } from '../derive'
import { createLotPayload, newLotName } from '../newLot'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { usePaidRemoval } from '../usePaidRemoval'
import { useUndoOffer } from '../useUndoOffer'
import { useInlineForms } from '../useBoardLayout'
import { useCapabilities } from '../useCapabilities'
import { useActorBadges } from '../useActorBadges'
import { isPaid } from '../paidBids'
import { sourceLabel } from '../sources'
import { BidDragType } from '../amountInput'
import { draggingBid } from '../dragState'
import PlaceInLotPopover from './PlaceInLotPopover.vue'
import BidCheckPanel from './BidCheckPanel.vue'
import BidRequest from './BidRequest.vue'
import NewLotFromBidPopover from './NewLotFromBidPopover.vue'
import BidScoreSheet from './BidScoreSheet.vue'
import LotPickerSheet from './LotPickerSheet.vue'
import PromptSheet from './PromptSheet.vue'
import ActorBadge from './ActorBadge.vue'

/**
 * A queued bid, the same for the streamer and a moderator, on a desktop and a phone (UX-01, UX-17):
 * at most two named buttons, the likely next step first and the only green one, and the rest
 * behind "⋯". What cannot work now (placing without lots) or is not permitted is not offered. With
 * a mouse the card can also be dragged onto a lot.
 */
const props = defineProps<{
  bid: Bid
  readonly: boolean
  hideAmounts: boolean
  /** The rules changed after this bid's AI check. */
  olderRules?: boolean
  /** On a phone (PG-01): points, name and time share the first line. */
  compact?: boolean
}>()
const emit = defineEmits<{ split: [bid: Bid] }>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const command = useCommand()
const { run, busy } = command
const removal = usePaidRemoval(command)
const undo = useUndoOffer()
/** The check's own commands: placing and refunding keep working while they run. */
const review = useCommand()
const inline = useInlineForms()
const caps = useCapabilities()
const badges = useActorBadges()
/** Who else added or changed this bid in the last seconds (M4-07). */
const badge = computed(() => badges.bid(props.bid.id))

// What this viewer may do with the bid (M4-03); nothing on a read-only board. Placing covers the
// buttons and dragging; a channel-point bid's delete also needs refunds.
const canPlace = computed(() => !props.readonly && caps.canCommand('queue.place'))
const canCreateLot = computed(() => !props.readonly && caps.canCommand('queue.createLot'))
const canSplit = computed(() => !props.readonly && caps.canCommand('queue.split'))
const canDelete = computed(
  () => !props.readonly && caps.canCommand('queue.delete', { paid: isPaid(props.bid) }),
)
/** Rejected by AI: giving the points back is the likely next step, so it comes first (M6-07). */
const refundFirst = computed(() => canDelete.value && isRejected(props.bid.check))
const canReview = computed(
  () => !props.readonly && !!props.bid.check && caps.canCommand('ai.recheck'),
)
/** Without rules (`links`) there is nothing to score. */
const canScore = computed(
  () => canReview.value && props.bid.check?.state === 'done' && props.bid.check.route !== 'links',
)

// Masked by the streamer's Hide amounts, or because this viewer gets bids without amounts (no
// View amounts, m4-design §6.3): never shown as 0.
const hidden = computed(
  () => caps.hideBidAmounts(props.hideAmounts) || props.bid.amount === undefined,
)
const amount = computed(() => fmt.num(props.bid.amount ?? 0))
const store = useAuctionStore()
// O(1): the store keeps one name → lot map; this card re-renders only if its match changes.
const match = computed(() => {
  for (const name of lotNames(props.bid)) {
    const key = nameKey(name)
    const lot = key ? store.lotByName.get(key) : undefined
    if (lot) return lot
  }
  return undefined
})

type Action = 'toLot' | 'newLot' | 'place' | 'random' | 'split' | 'score' | 'recheck' | 'delete'

/** Everything this viewer can do with the bid now, the likely next step first. */
const actions = computed<Action[]>(() => {
  const placing = canPlace.value && store.lotCount > 0
  const list: Action[] = []
  if (placing && match.value) list.push('toLot')
  if (canCreateLot.value) list.push('newLot')
  if (placing) list.push('place', 'random')
  if (canSplit.value && store.lotCount > 1) list.push('split')
  if (canScore.value) list.push('score')
  if (canReview.value && props.bid.check?.state !== 'checking') list.push('recheck')
  if (refundFirst.value) list.unshift('delete')
  else if (canDelete.value) list.push('delete')
  return list
})
/** The named buttons: two only while a new lot and an existing one are equally likely. */
const buttons = computed<Action[]>(() => {
  const [first, second] = actions.value
  if (first === 'newLot' && second === 'place') return ['newLot', 'place']
  return first && ['toLot', 'newLot', 'place', 'delete'].includes(first) ? [first] : []
})
const menu = computed<MenuItem[]>(() =>
  actions.value.filter((id) => !buttons.value.includes(id)).map((id) => items.value[id]),
)
const deleteLabel = computed(() => (isPaid(props.bid) ? t('aiCheck.refund') : t('queue.delete')))
const items = computed<Record<Action, MenuItem>>(() => ({
  toLot: { id: 'toLot', label: t('queue.toLot', { name: match.value?.name ?? '' }) },
  newLot: { id: 'newLot', label: t('queue.newLot'), icon: 'plus', test: 'bid-new-lot' },
  place: { id: 'place', label: t('queue.placeIn'), icon: 'arrow-right', test: 'bid-place' },
  random: { id: 'random', label: t('queue.randomLot'), icon: 'shuffle', test: 'bid-random' },
  split: { id: 'split', label: t('queue.split'), icon: 'split', test: 'bid-split' },
  score: { id: 'score', label: t('aiCheck.setScore'), icon: 'pencil', test: 'check-set-score' },
  recheck: { id: 'recheck', label: t('aiCheck.recheck'), icon: 'refresh', test: 'check-again' },
  delete: {
    id: 'delete',
    label: deleteLabel.value,
    icon: isPaid(props.bid) ? 'undo' : 'trash',
    danger: true,
    test: 'bid-delete',
  },
}))

type Sheet = 'newLot' | 'place' | 'score'
/** Undefined until first asked for: a queue of 50 cards does not mount 150 closed dialogs. */
const sheets = reactive<Partial<Record<Sheet, boolean>>>({})

function act(id: string) {
  switch (id as Action) {
    case 'newLot':
    case 'place':
    case 'score':
      sheets[id as Sheet] = true
      break
    case 'random':
      placeRandom()
      break
    case 'split':
      emit('split', props.bid)
      break
    case 'recheck':
      if (!review.busy.value) void review.run('ai.recheck', { bidId: props.bid.id })
      break
    case 'delete':
      void remove()
      break
  }
}
// With amounts hidden the amount stays out of the accessible name and the drag data too.
const label = computed(() =>
  hidden.value
    ? t('queue.cardLabelHidden', { nickname: props.bid.nickname })
    : t('queue.cardLabel', { amount: amount.value, nickname: props.bid.nickname }),
)
const sourceText = computed(() => sourceLabel(props.bid.source, t))

async function place(lotId: string) {
  const lot = store.lotById(lotId)
  const result = await run('queue.place', { bidId: props.bid.id, lotId })
  if (result && lot)
    toast.show({
      message: hidden.value
        ? t('queue.placedToastHidden', { name: lot.name })
        : t('queue.placedToast', { amount: amount.value, name: lot.name }),
      tone: 'success',
    })
}

function placeRandom() {
  const lots = store.orderedLots
  if (lots.length === 0) return
  // Not fairness-critical (OP-13): a plain client-side pick.
  const lot = lots[Math.floor(Math.random() * lots.length)]
  if (lot) void place(lot.id)
}

function createLot(name: string) {
  return run('queue.createLot', createLotPayload(props.bid, name))
}

async function createFromSheet(name: string) {
  // Refused: the sheet stays with the name in it.
  if (await createLot(name)) sheets.newLot = false
}

async function remove() {
  // A channel-point bid asks Refund / Remove first (M3-05) and cannot come back. A manual one goes
  // at once, with Undo in the message (UX-19).
  const bidId = props.bid.id
  const auctionId = store.current?.id
  const outcome = await removal.remove('queue.delete', { bidId }, { kind: 'queueBid', bidId })
  if (outcome.status !== 'done' || outcome.choice) return
  undo.offer(auctionId, outcome.result, {
    message: t('queue.deleted'),
    undone: t('queue.deletedUndone'),
    ready: t('queue.deletedUndoReady'),
    gone: t('queue.deletedUndoGone'),
  })
}

function onDragStart(event: DragEvent) {
  if (!canPlace.value || !inline.value || !event.dataTransfer) return
  event.dataTransfer.setData(BidDragType, props.bid.id)
  event.dataTransfer.setData(
    'text/plain',
    hidden.value ? props.bid.nickname : `${props.bid.nickname}: ${amount.value}`,
  )
  event.dataTransfer.effectAllowed = 'move'
  draggingBid.value = props.bid
}

function onDragEnd() {
  draggingBid.value = null
}
</script>

<template>
  <article
    class="bid-card"
    :class="{ 'bid-card--busy': busy, 'bid-card--compact': compact }"
    :aria-label="label"
    :aria-busy="busy || undefined"
    :draggable="canPlace && inline"
    data-test="bid-card"
    @dragstart="onDragStart"
    @dragend="onDragEnd"
  >
    <div v-if="compact" class="bid-card__head">
      <!-- Text, so that a long name goes to the next line and nothing is cut. -->
      <p class="bid-card__line">
        <span
          class="bid-card__amount a-num"
          :class="{ 'a-hidden-amount': hidden }"
          data-testid="truncation-check"
          >{{ hidden ? maskedAmount : amount }}</span
        >
        <span class="bid-card__unit">{{ ` ${t('queue.pts')} ` }}</span>
        <span class="bid-card__by">
          <strong>{{ bid.nickname }}</strong>{{ ' '
          }}<span class="bid-card__time a-num">{{ fmt.time(bid.createdAt) }}</span>
        </span>
      </p>
      <!-- Who changed it takes the source's place for its few seconds: the card keeps its size. -->
      <ActorBadge v-if="badge" :badge="badge" />
      <ASourceBadge v-else :source="bid.source" :label="sourceText" class="bid-card__source" />
    </div>
    <div v-else class="bid-card__head">
      <span
        v-if="canPlace && inline"
        class="bid-card__grip"
        :title="t('queue.dragHandle')"
        aria-hidden="true"
      >
        <AIcon name="grip" :size="16" />
      </span>
      <span
        class="bid-card__amount a-num"
        :class="{ 'a-hidden-amount': hidden }"
        data-testid="truncation-check"
        >{{ hidden ? maskedAmount : amount }}</span
      >
      <span class="bid-card__unit">{{ t('queue.pts') }}</span>
      <span class="bid-card__spacer" />
      <ActorBadge v-if="badge" :badge="badge" />
      <ASourceBadge :source="bid.source" :label="sourceText" />
    </div>
    <p v-if="!compact" class="bid-card__who">
      <strong>{{ bid.nickname }}</strong>
      <span class="bid-card__time a-num">{{ fmt.time(bid.createdAt) }}</span>
    </p>
    <BidRequest :bid="bid" :lot="match" />
    <BidCheckPanel
      :bid="bid"
      :readonly="readonly"
      :older-rules="olderRules"
      :busy="review.busy.value"
      :compact="compact"
    />
    <AButtonRow v-if="actions.length" fill class="bid-card__actions">
      <template v-for="id in buttons" :key="id">
        <AButton
          v-if="id === 'delete'"
          variant="danger"
          size="sm"
          :icon-start="isPaid(bid) ? 'undo' : 'trash'"
          :soft-disabled="busy"
          data-test="bid-refund"
          @click="remove"
        >
          {{ deleteLabel }}
        </AButton>
        <AButton
          v-else-if="id === 'toLot' && match"
          size="sm"
          icon-start="arrow-right"
          truncate
          :title="match.name"
          :soft-disabled="busy"
          data-test="bid-to-lot"
          @click="place(match.id)"
        >
          {{ t('queue.toLot', { name: match.name }) }}
        </AButton>
        <NewLotFromBidPopover
          v-else-if="id === 'newLot' && inline"
          :bid="bid"
          :busy="busy"
          @create="createLot"
        />
        <PlaceInLotPopover
          v-else-if="id === 'place' && inline"
          :bid="bid"
          :busy="busy"
          :hide-amounts="hidden"
          :primary="buttons[0] === 'place'"
          @place="place"
        />
        <!-- No icon: at 320 px both names and the "⋯" just fit. -->
        <AButton
          v-else
          size="sm"
          :variant="id === buttons[0] ? 'primary' : 'secondary'"
          :soft-disabled="busy"
          :data-test="items[id].test"
          @click="act(id)"
        >
          {{ items[id].label }}
        </AButton>
      </template>
      <span v-if="!buttons.length" class="bid-card__spacer" />
      <AMenu
        v-if="menu.length"
        :items="menu"
        :label="t('queue.more', { nickname: bid.nickname })"
        size="sm"
        :soft-disabled="busy"
        data-test="bid-more"
        @select="act"
      />
    </AButtonRow>

    <PromptSheet
      v-if="canCreateLot && sheets.newLot !== undefined"
      v-model:open="sheets.newLot"
      :title="t('queue.newLot')"
      :label="t('queue.newLotLabel')"
      :submit-label="t('queue.create')"
      :initial="newLotName(bid)"
      :maxlength="MaxLotNameLength"
      :busy="busy"
      @submit="createFromSheet"
    />
    <LotPickerSheet
      v-if="canPlace && sheets.place !== undefined"
      v-model:open="sheets.place"
      :title="
        hidden
          ? t('queue.placeLabelHidden', { nickname: bid.nickname })
          : t('queue.placeLabel', { amount, nickname: bid.nickname })
      "
      :lots="store.orderedLots"
      :hide-amounts="hideAmounts"
      @place="place"
    />
    <BidScoreSheet
      v-if="canScore && sheets.score !== undefined"
      v-model:open="sheets.score"
      :score="bid.check && checkScore(bid.check)"
      @score="(score) => void review.run('ai.override', { bidId: bid.id, score })"
    />
  </article>
</template>

<style scoped>
.bid-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-inner);
  background: var(--color-surface-2);
}

.bid-card[draggable='true'] {
  cursor: grab;
}

.bid-card--busy {
  opacity: 0.6;
}

.bid-card__head {
  display: flex;
  /* A million points and a long source on the smallest phone: the source goes under them. */
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-1) var(--space-2);
}

.bid-card__grip {
  display: flex;
  color: var(--color-text-3);
}

.bid-card__amount {
  font-family: var(--font-display);
  font-size: var(--font-size-4xl);
  font-weight: var(--font-weight-medium);
  line-height: 1;
}

.bid-card__unit {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.bid-card__spacer {
  flex: 1 1 auto;
}

.bid-card__who {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1-5);
  font-size: var(--font-size-md);
  overflow-wrap: anywhere;
}

.bid-card__time {
  color: var(--color-text-2);
  white-space: nowrap;
}

.bid-card--compact {
  gap: var(--space-1-5);
  padding: var(--space-2) var(--space-2-5) var(--space-2-5);
}

.bid-card--compact .bid-card__head {
  flex-wrap: nowrap;
  align-items: flex-start;
}

.bid-card__line {
  flex: 1 1 0;
  min-width: 0;
}

.bid-card__by {
  display: inline-block;
  max-width: 100%;
  font-size: var(--font-size-md);
  overflow-wrap: anywhere;
}

.bid-card__source {
  padding-inline: 0;
  background: none;
}
</style>
