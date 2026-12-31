<script setup lang="ts">
import { computed, ref, watch, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AButtonRow, AModal, useToast } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { isApiError } from '@/shared/api/http'
import { CodeQueueNotEmpty } from '@/shared/api/generated/dto'
import { CodeSpinStale, type Spin } from '@/shared/api/contract'
import { useAuctionStore } from '@/features/auction/store'
import { useCommand } from '@/features/auction/useCommand'
import { useSettleStore } from '@/features/redemptions/settle'
import { percentOf } from '../model'

/**
 * Confirms an auction spin's winner (M2-05): `wheel.confirm {spinSeq}` ends the auction with
 * method `wheel` (after a game `dropout` or `battle`). Refused while bids wait in the queue (link to the queue) and when the lots
 * changed since the spin (spin again).
 */
const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{
  spin: Spin
  name: string
  /** The winner's points and the pool they were drawn from (of a game: as it started). */
  weight: number
  total: number
  hidden?: boolean
}>()
const emit = defineEmits<{ respin: []; goToQueue: [] }>()

const { t } = useI18n()
const formId = useId()
const fmt = useFormat()
const toast = useToast()
const store = useAuctionStore()
const { run, busy } = useCommand()

/** The server's count from a queue_not_empty refusal (a bid arrived while this was open). */
const refusedCount = ref(0)
const refusedStale = ref(false)
const waiting = computed(() => store.pending.length)
const waitingCount = computed(() => Math.max(waiting.value, refusedCount.value))
const blocked = computed(() => waiting.value > 0)
const stale = computed(() => !props.spin.current || refusedStale.value)

watch(open, (isOpen) => {
  if (!isOpen) return
  refusedCount.value = 0
  refusedStale.value = false
})

// The queue the refusal was about has been worked through (M3 review L21).
watch(waiting, (now, before) => {
  if (now === 0 && before > 0) refusedCount.value = 0
})

const summary = computed(() =>
  props.hidden
    ? t('confirmWinner.summaryHidden', { name: props.name })
    : t('confirmWinner.summary', {
        name: props.name,
        chance: fmt.pct(percentOf(props.weight, props.total)),
      }),
)

async function confirm() {
  if (blocked.value || stale.value || props.spin.seq === undefined) return
  // Taken now (M3 review M25): leaving the page or a new auction in another tab while the
  // command is out changes `store.current`.
  const auctionId = store.current?.id
  const result = await run(
    'wheel.confirm',
    { spinSeq: props.spin.seq },
    {
      errors: {
        [CodeQueueNotEmpty]: t('endAuction.queueNotEmptyShort'),
        [CodeSpinStale]: t('confirmWinner.stale'),
      },
      onError: (error) => {
        if (isApiError(error, CodeQueueNotEmpty)) refusedCount.value = error.count ?? 1
        if (isApiError(error, CodeSpinStale)) refusedStale.value = true
      },
    },
  )
  if (!result) return
  open.value = false
  toast.show({ message: t('confirmWinner.done', { name: props.name }), tone: 'success' })
  // Open channel-point redemptions: offer to settle them now (M3-05).
  if (auctionId) void useSettleStore().offer({ auctionId })
}

function respin() {
  open.value = false
  emit('respin')
}

function goToQueue() {
  open.value = false
  emit('goToQueue')
}
</script>

<template>
  <AModal
    v-model:open="open"
    :title="t('confirmWinner.title')"
    :description="t('confirmWinner.description', { name })"
    :close-label="t('confirmWinner.close')"
    icon="trophy"
    :persistent="busy"
  >
    <form :id="formId" class="confirm" data-test="wheel-confirm-form" @submit.prevent="confirm">
      <p class="confirm__summary a-num">{{ summary }}</p>
      <div
        v-if="blocked || refusedCount > 0"
        class="confirm__block"
        role="alert"
        data-test="wheel-confirm-queue"
      >
        <p>{{ t('endAuction.queueNotEmpty', { n: fmt.num(waitingCount) }, waitingCount) }}</p>
        <AButton variant="secondary" size="sm" @click="goToQueue">
          {{ t('endAuction.goToQueue') }}
        </AButton>
      </div>
      <div v-if="stale" class="confirm__block" role="alert" data-test="wheel-confirm-stale">
        <p>{{ t('confirmWinner.stale') }}</p>
        <AButton variant="secondary" size="sm" icon-start="refresh" @click="respin">
          {{ t('confirmWinner.respin') }}
        </AButton>
      </div>
    </form>

    <template #footer>
      <AButtonRow stack align="end">
        <AButton variant="ghost" :disabled="busy" @click="open = false">
          {{ t('confirmWinner.cancel') }}
        </AButton>
        <AButton
          type="submit"
          :form="formId"
          variant="danger-solid"
          icon-start="flag"
          :loading="busy"
          :soft-disabled="blocked || stale"
          data-test="wheel-confirm-submit"
        >
          {{ t('confirmWinner.confirm') }}
        </AButton>
      </AButtonRow>
    </template>
  </AModal>
</template>

<style scoped>
.confirm {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.confirm__summary {
  font-family: var(--font-display);
  font-size: var(--font-size-3xl);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.confirm__block {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-2) var(--space-3);
  padding: var(--space-3);
  border-radius: var(--radius-control);
  background: var(--color-warning-soft);
}

.confirm__block p {
  flex: 1 1 240px;
}
</style>
