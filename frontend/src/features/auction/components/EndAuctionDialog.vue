<script setup lang="ts">
import { computed, ref, watch, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AModal } from '@/shared/ui'
import { maskedAmount, useFormat } from '@/shared/i18n/format'
import { CodeConflict, CodeQueueNotEmpty } from '@/shared/api/generated/dto'
import { isApiError } from '@/shared/api/http'
import { useAuctionStore } from '../store'
import { useCapabilities } from '../useCapabilities'
import { useCommand } from '../useCommand'
import { topLots } from '../derive'
import { useSettingsStore } from '@/features/settings/store'
import { useSettleStore } from '@/features/redemptions/settle'

/**
 * Ends the auction (M1-08): by the top lot (on a tie, one of the tied lots) or without a
 * winner. The server checks the winner still has the highest effective amount.
 */
const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ goToQueue: [] }>()

const { t } = useI18n()
const formId = useId()
const fmt = useFormat()
const store = useAuctionStore()
const { run, busy } = useCommand()
const caps = useCapabilities()

const settings = useSettingsStore()
const hideAmounts = computed(() => settings.effectiveHideAmounts)

const none = '__none__'
const choice = ref<string>(none)
/** The auction seq the user was looking at when they chose; sent as expectSeq. */
const seenSeq = ref<number | undefined>()
const top = computed(() => topLots(store.orderedLots))
/** Bids still in the queue: ending is refused until they are placed or deleted (product rule). */
const waiting = computed(() => store.pending.length)
/** The server's count from a queue_not_empty refusal (a bid arrived while this was open). */
const refusedCount = ref(0)
const blocked = computed(() => waiting.value > 0)
const waitingCount = computed(() => Math.max(waiting.value, refusedCount.value))

function goToQueue() {
  open.value = false
  emit('goToQueue')
}

/** The chosen lot if it is no longer on top (the user's choice is kept; the server decides). */
const stale = computed(() => {
  if (choice.value === none || top.value.some((lot) => lot.id === choice.value)) return undefined
  return store.lotById(choice.value)
})
const options = computed(() => (stale.value ? [...top.value, stale.value] : top.value))

watch(open, (isOpen) => {
  if (!isOpen) return
  choice.value = top.value[0]?.id ?? none
  seenSeq.value = store.live?.seq
  refusedCount.value = 0
})

watch(choice, () => {
  seenSeq.value = store.live?.seq
})

// The chosen lot was deleted (or merged away) while the dialog was open: no radio would be
// checked and Confirm would send a lot that no longer exists. Fall back to the top lot.
watch(
  () => choice.value !== none && !store.lotById(choice.value),
  (gone) => {
    if (gone && open.value) choice.value = top.value[0]?.id ?? none
  },
)

function chanceText(lotId: string): string {
  // Chances reveal the standings too (QA BUG-12).
  if (hideAmounts.value) return maskedAmount
  const chance = store.chance(lotId)
  return chance === null ? '—' : fmt.pct(chance)
}

async function confirm() {
  if (blocked.value) return
  const winnerLotId = choice.value === none ? null : choice.value
  // The auction this end is for, read before awaiting: leaving the board meanwhile clears
  // `store.current`, and another tab may start a new auction (review M25).
  const auctionId = store.current?.id
  // Settling needs Refunds (PD-6): a moderator who may only end the auction is not offered it.
  const maySettle = caps.can('refunds')
  const result = await run(
    'auction.end',
    { winnerLotId },
    {
      expectSeq: seenSeq.value,
      errors: {
        [CodeConflict]: t('endAuction.conflict'),
        [CodeQueueNotEmpty]: t('endAuction.queueNotEmptyShort'),
      },
      onError: (error) => {
        if (isApiError(error, CodeQueueNotEmpty)) refusedCount.value = error.count ?? 1
      },
    },
  )
  if (result) {
    open.value = false
    // Open channel-point redemptions: offer to settle them now (M3-05).
    if (auctionId && maySettle) void useSettleStore().offer({ auctionId })
  }
  // After a conflict the user has now seen the current board: the next confirm may go through.
  else seenSeq.value = store.live?.seq
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('endAuction.title')"
    :description="t('endAuction.description')"
    :close-label="t('endAuction.close')"
    icon="flag"
    icon-tone="danger"
    :persistent="busy"
  >
    <form :id="formId" class="end" data-test="end-auction-form" @submit.prevent="confirm">
      <div v-if="blocked || refusedCount > 0" class="end__queue" role="alert" data-test="end-queue">
        <p>{{ t('endAuction.queueNotEmpty', { n: fmt.num(waitingCount) }, waitingCount) }}</p>
        <AButton variant="secondary" size="sm" data-test="end-go-queue" @click="goToQueue">
          {{ t('endAuction.goToQueue') }}
        </AButton>
      </div>
      <fieldset class="end__choices">
        <legend class="end__legend">{{ t('endAuction.winnerLegend') }}</legend>
        <p v-if="top.length > 1" class="end__note">{{ t('endAuction.tie') }}</p>
        <p v-else-if="top.length === 0" class="end__note">{{ t('endAuction.noTop') }}</p>
        <p v-if="stale" class="end__warning" role="status" data-test="end-stale">
          {{ t('endAuction.stale', { name: stale.name }) }}
        </p>
        <label v-for="lot in options" :key="lot.id" class="end__option" data-test="end-option">
          <input v-model="choice" type="radio" name="winner" :value="lot.id" />
          <span class="a-num">
            {{
              t('endAuction.topLot', {
                name: lot.name,
                amount: fmt.amount(lot.effective, hideAmounts),
                chance: chanceText(lot.id),
              })
            }}
          </span>
        </label>
        <label class="end__option" data-test="end-option-none">
          <input v-model="choice" type="radio" name="winner" :value="none" />
          <span>
            {{ t('endAuction.noWinner') }}
            <span class="end__hint">{{ t('endAuction.noWinnerHint') }}</span>
          </span>
        </label>
      </fieldset>
    </form>

    <template #footer>
      <AButtonRow stack align="end">
        <AButton variant="ghost" :disabled="busy" @click="open = false">{{
          t('endAuction.cancel')
        }}</AButton>
        <AButton
          type="submit"
          :form="formId"
          variant="danger-solid"
          icon-start="flag"
          :loading="busy"
          :disabled="blocked"
          data-test="end-confirm"
        >
          {{ t('endAuction.confirm') }}
        </AButton>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.end {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.end__choices {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  border: 0;
}

.end__legend {
  margin-bottom: var(--space-1);
  font-weight: var(--font-weight-medium);
}

.end__note,
.end__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-md);
}

.end__hint {
  display: block;
}

.end__queue {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  padding: var(--space-3);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
  font-weight: var(--font-weight-medium);
}

.end__queue p {
  flex: 1 1 220px;
}

.end__warning {
  color: var(--color-warning);
  font-size: var(--font-size-md);
}

.end__option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2-5);
  padding: var(--space-3);
  border: 1px solid var(--color-border);
  border-radius: var(--radius-md);
  cursor: pointer;
}

.end__option:has(input:checked) {
  border-color: var(--color-accent);
  background: var(--color-accent-soft);
}

.end__option input {
  margin-top: 3px;
  accent-color: var(--color-accent);
}
</style>
