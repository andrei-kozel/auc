<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIcon, AIconButton, ASourceBadge, useToast } from '@/shared/ui'
import type { Bid } from '@/shared/api/contract'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { isRejected } from '../check'
import { nameKey } from '../derive'
import { createLotPayload } from '../newLot'
import { useAuctionStore } from '../store'
import { useCommand } from '../useCommand'
import { usePaidRemoval } from '../usePaidRemoval'
import { useCapabilities } from '../useCapabilities'
import { useActorBadges } from '../useActorBadges'
import { isPaid } from '../paidBids'
import { sourceLabel } from '../sources'
import { BidDragType } from '../amountInput'
import { draggingBid } from '../dragState'
import PlaceInLotPopover from './PlaceInLotPopover.vue'
import BidCheckPanel from './BidCheckPanel.vue'
import NewLotFromBidPopover from './NewLotFromBidPopover.vue'
import ActorBadge from './ActorBadge.vue'

/** A queued bid (design 1): drag onto a lot, or use the buttons (keyboard). */
const props = defineProps<{
  bid: Bid
  readonly: boolean
  hideAmounts: boolean
  /** The rules changed after this bid's AI check. */
  olderRules?: boolean
}>()
const emit = defineEmits<{ split: [bid: Bid] }>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const command = useCommand()
const { run, busy } = command
const removal = usePaidRemoval(command)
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
const anyAction = computed(
  () => canPlace.value || canCreateLot.value || canSplit.value || canDelete.value,
)

// Masked by the streamer's Hide amounts, or because this viewer gets bids without amounts (no
// View amounts, m4-design §6.3): never shown as 0.
const hidden = computed(
  () => caps.hideBidAmounts(props.hideAmounts) || props.bid.amount === undefined,
)
const amount = computed(() => fmt.num(props.bid.amount ?? 0))
const store = useAuctionStore()
// O(1): the store keeps one name → lot map; this card re-renders only if its match changes.
// A message's line breaks read as spaces, as the server's auto-add does (`intakeName`).
const match = computed(() => {
  const named = (name: string | undefined) => {
    const key = nameKey(name)
    return key ? store.lotByName.get(key) : undefined
  }
  return (
    named(props.bid.message?.replace(/\r\n|\r|\n/g, ' ')) ?? named(props.bid.check?.item?.title)
  )
})
const lotCount = computed(() => store.lotCount)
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
  void run('queue.createLot', createLotPayload(props.bid, name))
}

function remove() {
  // A channel-point bid asks Refund / Remove first (M3-05); a manual one goes as before.
  const bidId = props.bid.id
  void removal.remove('queue.delete', { bidId }, { kind: 'queueBid', bidId })
}

function onDragStart(event: DragEvent) {
  if (!canPlace.value || !event.dataTransfer) return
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
    :class="{ 'bid-card--busy': busy }"
    :aria-label="label"
    :aria-busy="busy || undefined"
    :draggable="canPlace"
    data-test="bid-card"
    @dragstart="onDragStart"
    @dragend="onDragEnd"
  >
    <div class="bid-card__head">
      <span
        v-if="canPlace"
        class="bid-card__grip"
        :title="t('queue.dragHandle')"
        aria-hidden="true"
      >
        <AIcon name="grip" :size="16" />
      </span>
      <span class="bid-card__amount a-num" :class="{ 'a-hidden-amount': hidden }">{{
        hidden ? maskedAmount : amount
      }}</span>
      <span class="bid-card__unit">{{ t('queue.pts') }}</span>
      <span class="bid-card__spacer" />
      <ActorBadge v-if="badge" :badge="badge" />
      <ASourceBadge :source="bid.source" :label="sourceText" />
    </div>
    <p class="bid-card__who">
      <strong>{{ bid.nickname }}</strong>
      <span class="bid-card__time a-num">{{ fmt.time(bid.createdAt) }}</span>
    </p>
    <p v-if="bid.message" class="bid-card__message">{{ bid.message }}</p>
    <p v-else class="bid-card__message bid-card__message--empty">{{ t('queue.noMessage') }}</p>
    <BidCheckPanel :bid="bid" :readonly="readonly" :older-rules="olderRules" />
    <div v-if="anyAction" class="bid-card__actions">
      <AButton
        v-if="refundFirst"
        variant="danger"
        size="sm"
        icon-start="undo"
        :soft-disabled="busy"
        data-test="bid-refund"
        @click="remove"
      >
        {{ isPaid(bid) ? t('aiCheck.refund') : t('aiCheck.delete') }}
      </AButton>
      <AButton
        v-if="canPlace && match"
        class="bid-card__to"
        size="sm"
        icon-start="arrow-right"
        :soft-disabled="busy"
        data-test="bid-to-lot"
        @click="place(match.id)"
      >
        <span class="bid-card__to-name">{{ t('queue.toLot', { name: match.name }) }}</span>
      </AButton>
      <NewLotFromBidPopover v-if="canCreateLot" :bid="bid" :busy="busy" @create="createLot" />
      <PlaceInLotPopover
        v-if="canPlace"
        :bid="bid"
        :busy="busy"
        :hide-amounts="hidden"
        @place="place"
      />
      <AButton
        v-if="canPlace"
        variant="secondary"
        size="sm"
        icon-start="shuffle"
        :disabled="lotCount === 0"
        :soft-disabled="busy"
        data-test="bid-random"
        @click="placeRandom"
      >
        {{ t('queue.randomLot') }}
      </AButton>
      <AButton
        v-if="canSplit"
        variant="secondary"
        size="sm"
        icon-start="split"
        :disabled="lotCount < 2"
        :soft-disabled="busy"
        data-test="bid-split"
        @click="emit('split', bid)"
      >
        {{ t('queue.split') }}
      </AButton>
      <AIconButton
        v-if="canDelete && !refundFirst"
        class="bid-card__delete"
        icon="trash"
        variant="ghost"
        size="sm"
        :label="t('queue.delete', { nickname: bid.nickname })"
        :soft-disabled="busy"
        data-test="bid-delete"
        @click="remove"
      />
    </div>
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
  align-items: center;
  gap: var(--space-2);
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
}

.bid-card__message {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
  overflow-wrap: anywhere;
}

.bid-card__message--empty {
  font-style: italic;
}

.bid-card__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1-5);
}

/* A long lot name is cut with an ellipsis instead of leaving the card. */
.bid-card__to {
  max-width: 100%;
}

.bid-card__to :deep(.a-button__content) {
  min-width: 0;
  max-width: 100%;
}

.bid-card__to-name {
  overflow: hidden;
  line-height: var(--line-height-body);
  text-overflow: ellipsis;
}

.bid-card__delete {
  margin-left: auto;
}
</style>
