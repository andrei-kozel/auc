<script setup lang="ts">
import { computed, onBeforeUnmount, useId, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AButton, AModal, useToast } from '@/shared/ui'
import { useFormat } from '@/shared/i18n/format'
import { useSettingsStore } from '@/features/settings/store'
import { affectedPaid } from '../paidBids'
import { useAuctionStore } from '../store'
import { usePaidPromptStore } from '../usePaidRemoval'
import { useCapabilities } from '../useCapabilities'

/**
 * The one dialog for every removal that takes channel-point bids out of the auction (M3-05,
 * m3-design §8): how many and how many points (one bid: whose, and all its parts), "Refund
 * points" (with the Refunds permission) or "Remove without refund", and that it can't be undone.
 * The affected set follows the live state while the dialog is open.
 */
const { t } = useI18n()
const fmt = useFormat()
const prompts = usePaidPromptStore()
const store = useAuctionStore()
const settings = useSettingsStore()
const uid = useId()

const prompt = computed(() => prompts.prompt)
// Points are per-bid amounts: masked by Hide amounts or without View amounts (m4-design §6.3).
const caps = useCapabilities()
const hideAmounts = computed(() => caps.hideBidAmounts(settings.effectiveHideAmounts))
const summary = computed(() =>
  prompt.value ? affectedPaid(store.live, prompt.value.target) : undefined,
)

const open = computed({
  get: () => prompt.value !== null,
  // Escape, the scrim or the close button: nothing is sent.
  set: (value: boolean) => {
    if (!value && prompt.value) prompts.answer(null)
  },
})

// The bids it asks about left meanwhile (cancelled on Twitch, removed in another tab): nothing
// is left to decide, so nothing is sent.
const toast = useToast()
watch(
  () => (prompt.value && prompt.value.serverCount === undefined ? summary.value?.count : undefined),
  (count, before) => {
    if (count === 0 && before !== undefined && before > 0 && prompts.prompt) {
      prompts.answer(null)
      toast.show({ message: t('paidBids.gone') })
    }
  },
)

// The auction ended meanwhile (another tab, the timer's end by wheel elsewhere): nothing can be
// removed from it any more, so the question is cancelled and nothing is sent (review L32).
watch(
  () => store.isLive,
  (live) => {
    if (!live && prompts.prompt) prompts.answer(null)
  },
)

// The board went away (another auction, leaving): an open question is cancelled.
onBeforeUnmount(() => {
  if (prompts.prompt) prompts.answer(null)
})

const title = computed(() => {
  const current = prompt.value
  if (!current) return ''
  return t(`paidBids.title.${current.target.kind}`, { name: current.lotName ?? '' })
})

const points = (value: number) => fmt.num(value)

/** The summary line: one bid by name, else count and points. */
const lines = computed(() => {
  const current = prompt.value
  const paid = summary.value
  if (!current || !paid) return []
  const out: string[] = []
  // The server saw a different set (a bid arrived or left meanwhile): say what it counted.
  if (current.serverCount !== undefined && current.serverCount !== paid.count)
    out.push(t('paidBids.changed', { n: fmt.num(current.serverCount) }, current.serverCount))
  const only = paid.count === 1 ? paid.redemptions[0] : undefined
  if (only) {
    out.push(
      hideAmounts.value || only.points === undefined
        ? t('paidBids.oneHidden', { nickname: only.nickname })
        : t('paidBids.one', { nickname: only.nickname, points: points(only.points) }),
    )
    if (only.parts > 1) out.push(t('paidBids.parts', { n: fmt.num(only.parts) }))
  } else if (paid.count > 1) {
    const count = fmt.num(paid.count)
    out.push(
      hideAmounts.value || paid.points === undefined
        ? t('paidBids.manyHidden', { count }, paid.count)
        : t('paidBids.many', { count, points: points(paid.points) }, paid.count),
    )
  }
  return out
})

/**
 * Any choice for paid bids needs the Refunds permission (m4-design §3.1, PD-5): without it only
 * Cancel is left. The board hides such removals; this is for a paid bid that arrived meanwhile.
 */
const mayChoose = computed(() => prompt.value?.canRefund ?? false)

/** Refund also needs a source that can give points back. */
const showRefund = computed(() => {
  if (!mayChoose.value) return false
  const paid = summary.value
  // Only the server's count is known (nothing paid in our state): assume channel points.
  return !paid || paid.count === 0 || paid.anyRefundable
})
</script>

<template>
  <AModal
    v-model:open="open"
    :title="title"
    :close-label="t('paidBids.close')"
    icon="coins"
    icon-tone="danger"
    initial-focus="[data-test='paid-cancel']"
  >
    <div class="paid" data-test="paid-dialog">
      <div class="paid__summary a-num" data-test="paid-summary">
        <p v-for="line in lines" :key="line">{{ line }}</p>
      </div>
      <div class="paid__warning" role="note">
        <p v-if="summary?.wholeAction" data-test="paid-whole">{{ t('paidBids.wholeAction') }}</p>
        <p data-test="paid-final">{{ t('paidBids.final') }}</p>
      </div>
      <p v-if="!mayChoose" class="paid__hint" data-test="paid-not-allowed">
        {{ t('paidBids.notAllowed') }}
      </p>
      <div v-else class="paid__options">
        <div v-if="showRefund" class="paid__option">
          <AButton
            variant="primary"
            icon-start="undo"
            block
            :aria-describedby="`${uid}-refund`"
            data-test="paid-refund"
            @click="prompts.answer('refund')"
          >
            {{ t('paidBids.refund') }}
          </AButton>
          <p :id="`${uid}-refund`" class="paid__hint">{{ t('paidBids.refundHint') }}</p>
        </div>
        <div class="paid__option">
          <AButton
            variant="danger"
            icon-start="trash"
            block
            :aria-describedby="`${uid}-accept`"
            data-test="paid-accept"
            @click="prompts.answer('accept')"
          >
            {{ t('paidBids.accept') }}
          </AButton>
          <p :id="`${uid}-accept`" class="paid__hint">{{ t('paidBids.acceptHint') }}</p>
        </div>
      </div>
      <div class="paid__cancel">
        <AButton variant="ghost" data-test="paid-cancel" @click="prompts.answer(null)">
          {{ t('paidBids.cancel') }}
        </AButton>
      </div>
    </div>
  </AModal>
</template>

<style scoped>
.paid {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.paid__summary {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-medium);
  overflow-wrap: anywhere;
}

.paid__warning {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-3) var(--space-3-5);
  border-radius: var(--radius-md);
  background: var(--color-warning-soft);
  color: var(--color-warning);
  font-weight: var(--font-weight-medium);
}

.paid__options {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(170px, 1fr));
  gap: var(--space-3);
}

.paid__option {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.paid__hint {
  color: var(--color-text-2);
  font-size: var(--font-size-sm);
  text-align: center;
}

.paid__cancel {
  display: flex;
  justify-content: flex-end;
}
</style>
