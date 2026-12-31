<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AIconButton, ASourceBadge, useToast } from '@/shared/ui'
import { MaxLotNameLength, type Bid } from '@/shared/api/contract'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { isRejected } from '@/features/auction/check'
import { nameKey } from '@/features/auction/derive'
import { createLotPayload, newLotName } from '@/features/auction/newLot'
import { useAuctionStore } from '@/features/auction/store'
import { useCommand } from '@/features/auction/useCommand'
import { usePaidRemoval } from '@/features/auction/usePaidRemoval'
import { useCapabilities } from '@/features/auction/useCapabilities'
import { isPaid } from '@/features/auction/paidBids'
import { sourceLabel } from '@/features/auction/sources'
import BidCheckPanel from '@/features/auction/components/BidCheckPanel.vue'
import LotPickerSheet from './LotPickerSheet.vue'
import PromptSheet from './PromptSheet.vue'

/**
 * A queued bid on a phone (M4-08, m4-design §8): no dragging; Place in lot… opens a picker,
 * New lot a one-field sheet, Split the board's split dialog, Delete the paid-bids dialog when
 * channel points are involved. Each button only with its permission (M4-03).
 */
const props = defineProps<{ bid: Bid; readonly: boolean; hideAmounts: boolean }>()
const emit = defineEmits<{ split: [bid: Bid] }>()

const { t } = useI18n()
const fmt = useFormat()
const toast = useToast()
const command = useCommand()
const { run, busy } = command
const removal = usePaidRemoval(command)
const caps = useCapabilities()
const store = useAuctionStore()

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

const hidden = computed(
  () => caps.hideBidAmounts(props.hideAmounts) || props.bid.amount === undefined,
)
const amount = computed(() => fmt.num(props.bid.amount ?? 0))
const label = computed(() =>
  hidden.value
    ? t('queue.cardLabelHidden', { nickname: props.bid.nickname })
    : t('queue.cardLabel', { amount: amount.value, nickname: props.bid.nickname }),
)
const match = computed(() => {
  const named = (name: string | undefined) => {
    const key = nameKey(name)
    return key ? store.lotByName.get(key) : undefined
  }
  return (
    named(props.bid.message?.replace(/\r\n|\r|\n/g, ' ')) ?? named(props.bid.check?.item?.title)
  )
})

const pickerOpen = ref(false)
const newLotOpen = ref(false)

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

async function createLot(name: string) {
  if (await run('queue.createLot', createLotPayload(props.bid, name))) newLotOpen.value = false
}

function remove() {
  const bidId = props.bid.id
  void removal.remove('queue.delete', { bidId }, { kind: 'queueBid', bidId })
}
</script>

<template>
  <article
    class="phone-bid"
    :class="{ 'phone-bid--busy': busy }"
    :aria-label="label"
    :aria-busy="busy || undefined"
    data-test="phone-bid"
  >
    <div class="phone-bid__head">
      <span
        class="phone-bid__amount a-num"
        data-testid="truncation-check"
        :class="{ 'a-hidden-amount': hidden }"
        >{{ hidden ? maskedAmount : amount }}</span
      >
      <span class="phone-bid__unit">{{ t('queue.pts') }}</span>
      <span class="phone-bid__spacer" />
      <ASourceBadge :source="bid.source" :label="sourceLabel(bid.source, t)" />
    </div>
    <p class="phone-bid__who">
      <strong data-testid="truncation-check">{{ bid.nickname }}</strong>
      <span class="phone-bid__time a-num">{{ fmt.time(bid.createdAt) }}</span>
    </p>
    <p v-if="bid.message" class="phone-bid__message">{{ bid.message }}</p>
    <BidCheckPanel :bid="bid" :readonly="readonly" />
    <div v-if="anyAction" class="phone-bid__actions">
      <AButton
        v-if="refundFirst"
        variant="danger"
        icon-start="undo"
        :soft-disabled="busy"
        data-test="phone-bid-refund"
        @click="remove"
      >
        {{ isPaid(bid) ? t('aiCheck.refund') : t('aiCheck.delete') }}
      </AButton>
      <AButton
        v-if="canPlace && match"
        class="phone-bid__to"
        icon-start="arrow-right"
        :soft-disabled="busy"
        data-test="phone-bid-to-lot"
        @click="place(match.id)"
      >
        <span class="phone-bid__to-name">{{ t('queue.toLot', { name: match.name }) }}</span>
      </AButton>
      <AButton
        v-if="canPlace"
        :variant="match ? 'secondary' : 'primary'"
        :disabled="store.lotCount === 0"
        :soft-disabled="busy"
        data-test="phone-bid-place"
        @click="pickerOpen = true"
      >
        {{ t('queue.placeIn') }}
      </AButton>
      <AButton
        v-if="canCreateLot"
        variant="secondary"
        icon-start="plus"
        :soft-disabled="busy"
        data-test="phone-bid-new-lot"
        @click="newLotOpen = true"
      >
        {{ t('queue.newLot') }}
      </AButton>
      <AButton
        v-if="canSplit"
        variant="secondary"
        icon-start="split"
        :disabled="store.lotCount < 2"
        :soft-disabled="busy"
        data-test="phone-bid-split"
        @click="emit('split', bid)"
      >
        {{ t('queue.split') }}
      </AButton>
      <AIconButton
        v-if="canDelete && !refundFirst"
        class="phone-bid__delete"
        icon="trash"
        variant="ghost"
        size="lg"
        :label="t('queue.delete', { nickname: bid.nickname })"
        :soft-disabled="busy"
        data-test="phone-bid-delete"
        @click="remove"
      />
    </div>

    <LotPickerSheet
      v-if="canPlace"
      v-model:open="pickerOpen"
      :title="
        hidden
          ? t('queue.placeLabelHidden', { nickname: bid.nickname })
          : t('queue.placeLabel', { amount, nickname: bid.nickname })
      "
      :lots="store.orderedLots"
      :hide-amounts="hideAmounts"
      @place="place"
    />
    <PromptSheet
      v-if="canCreateLot"
      v-model:open="newLotOpen"
      :title="t('queue.newLot')"
      :label="t('queue.newLotLabel')"
      :submit-label="t('queue.create')"
      :initial="newLotName(bid)"
      :maxlength="MaxLotNameLength"
      :busy="busy"
      @submit="createLot"
    />
  </article>
</template>

<style scoped>
.phone-bid {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  min-width: 0;
  padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-inner);
  background: var(--color-surface-2);
}

.phone-bid--busy {
  opacity: 0.6;
}

.phone-bid__head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.phone-bid__amount {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
  line-height: 1;
}

.phone-bid__unit {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
}

.phone-bid__spacer {
  flex: 1 1 auto;
}

.phone-bid__who {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-1-5);
  overflow-wrap: anywhere;
}

.phone-bid__time {
  color: var(--color-text-2);
}

.phone-bid__message {
  color: var(--color-text-2);
  overflow-wrap: anywhere;
}

.phone-bid__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

/* A long lot name on "To …" is cut with an ellipsis instead of widening the card. */
.phone-bid__to {
  max-width: 100%;
}

.phone-bid__to :deep(.a-button__content) {
  min-width: 0;
  max-width: 100%;
}

.phone-bid__to-name {
  overflow: hidden;
  text-overflow: ellipsis;
}

.phone-bid__delete {
  margin-inline-start: auto;
}
</style>
